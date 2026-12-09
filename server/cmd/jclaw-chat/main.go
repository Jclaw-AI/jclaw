package main

import (
	"context"
	"errors"
	"flag"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	chatsvc "github.com/Jclaw-AI/jclaw/server/internal/services/chat"
)

func main() {

	if len(os.Args) > 1 && os.Args[1] == "issue-push-token" {
		os.Exit(chatsvc.RunPushTokenCommand(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-chat /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_CHAT_ADDR")
	flag.Parse()

	config := chatsvc.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := chatsvc.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-chat readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}

	service, err := chatsvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-chat service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-chat service: %v", err)
		}
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := service.StartMattermostEvents(ctx); err != nil {
		log.Fatalf("start jclaw-chat Mattermost events: %v", err)
	}
	service.StartChatPush(ctx)

	server := &http.Server{Addr: config.Addr, Handler: etagjson.InvalidateSharedOnWrite(service.Routes())}
	serverError := make(chan error, 1)
	log.Printf("jclaw-chat listening on %s", config.Addr)
	go func() {
		serverError <- server.ListenAndServe()
	}()
	select {
	case <-ctx.Done():
	case err := <-serverError:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve jclaw-chat: %v", err)
		}
		return
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown jclaw-chat HTTP server: %v", err)
	}
}
