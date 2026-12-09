// Command jclaw runs the JClaw server.
//
//	jclaw              start the server (migrations run automatically)
//	jclaw migrate      apply database migrations and exit
//	jclaw healthcheck  exit 0 if the local server answers (for container health checks)
//	jclaw version      print the version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/assistant"
	"github.com/Jclaw-AI/jclaw/server/internal/auth"
	"github.com/Jclaw-AI/jclaw/server/internal/chat/mattermost"
	"github.com/Jclaw-AI/jclaw/server/internal/config"
	"github.com/Jclaw-AI/jclaw/server/internal/db"
	"github.com/Jclaw-AI/jclaw/server/internal/kv"
	"github.com/Jclaw-AI/jclaw/server/internal/secret"
	"github.com/Jclaw-AI/jclaw/server/internal/server"
	"github.com/Jclaw-AI/jclaw/server/internal/users"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(log)
	case "migrate":
		err = migrate(log)
	case "healthcheck":
		err = healthcheck()
	case "version":
		fmt.Println(server.Version)
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func migrate(log *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := db.Migrate(ctx, pool)
	log.Info("migrations applied", "versions", applied)
	return err
}

func healthcheck() error {
	addr := os.Getenv("JCLAW_LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/api/health/live")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func serve(log *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := db.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		log.Info("migrations applied", "versions", applied)
	}

	srv := &server.Server{
		Cfg:      cfg,
		DB:       pool,
		Users:    &users.Store{DB: pool},
		Sessions: &auth.Sessions{DB: pool, TTL: cfg.SessionTTL},
		Log:      log,
	}

	if cfg.ValkeyURL != "" {
		vk, err := kv.NewValkey(cfg.ValkeyURL)
		if err != nil {
			return fmt.Errorf("valkey: %w", err)
		}
		defer vk.Close()
		srv.Limiter = vk
		srv.Checks = append(srv.Checks, server.FuncCheck{N: "valkey", F: vk.Ping})
	} else {
		log.Warn("JCLAW_VALKEY_URL not set; using in-memory rate limiting")
		srv.Limiter = kv.NewMemory()
	}
	if cfg.MattermostURL != "" {
		box, err := secret.New(cfg.SecretKey)
		if err != nil {
			return err
		}
		mm := mattermost.New(cfg.MattermostURL, &server.ChatStateStore{DB: pool, Box: box}, cfg.DefaultLocale, log)
		srv.Chat, srv.Box = mm, box
		srv.AI = assistant.New(&assistant.Assistant{
			Chat: mm, DB: pool, Box: box, Env: cfg.AI, Locale: cfg.DefaultLocale, Log: log,
			Names: func(ctx context.Context, ids []string) map[string]string {
				m, _ := srv.Users.ByChatUserIDs(ctx, ids)
				out := make(map[string]string, len(m))
				for id, u := range m {
					out[id] = u.DisplayName
					if out[id] == "" {
						out[id] = u.Username
					}
				}
				return out
			},
		})
		srv.Checks = append(srv.Checks, server.FuncCheck{N: "chat", F: mm.Health})
		go waitForChat(ctx, log, mm, srv.AI)
	}

	go purgeSessions(ctx, log, srv.Sessions)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "public_url", cfg.PublicURL.String(), "version", server.Version)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log.Info("shutting down")
	return httpServer.Shutdown(shutdownCtx)
}

// waitForChat sets up the chat backend in the background, retrying until
// Mattermost has started (it can take minutes on first boot).
func waitForChat(ctx context.Context, log *slog.Logger, mm *mattermost.Backend, ai *assistant.Assistant) {
	for attempt := 1; ; attempt++ {
		cctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := mm.Ready(cctx)
		if err == nil {
			// Provision the assistant early so its posts are attributed
			// correctly after a restart.
			_, err = ai.Identity(cctx)
		}
		cancel()
		if err == nil {
			return
		}
		if attempt == 1 || attempt%12 == 0 {
			log.Info("waiting for chat backend", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func purgeSessions(ctx context.Context, log *slog.Logger, s *auth.Sessions) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.PurgeExpired(ctx); err != nil {
				log.Warn("purge sessions", "err", err)
			} else if n > 0 {
				log.Info("purged expired sessions", "count", n)
			}
		}
	}
}
