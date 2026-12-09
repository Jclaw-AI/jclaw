package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	platformauthz "github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/bootstrap"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/legacyproxy"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/registry"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/server"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-core /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address or URL to check for --check-ready; defaults to JCLAW_CORE_ADDR")
	flag.Parse()

	config := ConfigFromEnv()
	if *checkReady {
		addr := config.Addr
		if *readyAddr != "" {
			addr = *readyAddr
		}
		if err := CheckReady(context.Background(), addr); err != nil {
			log.Fatalf("jclaw-core ready check failed: %v", err)
		}
		return
	}
	if err := config.ValidateRuntimeConfig(); err != nil {
		log.Fatalf("build jclaw-core service: %v", err)
	}

	ctx := context.Background()
	store, registryDB, closeStore, storeLabel, err := loadRegistryStore(ctx, config)
	if err != nil {
		log.Fatalf("load registry store: %v", err)
	}
	defer closeStore()
	reg := registry.New(store)
	appSources := bootstrapApps(reg, config)
	if len(appSources) > 0 {
		go refreshApps(ctx, reg, appSources, time.Minute)
	}

	appRegisterPorts, err := server.ParsePortAllowlist(config.AppRegisterPorts)
	if err != nil {
		log.Fatalf("invalid %s: %v", server.AppRegisterPortsEnv, err)
	}
	options := []server.Option{server.WithAppRegisterPorts(appRegisterPorts)}
	if frontendDir := config.FrontendDir; frontendDir != "" {
		options = append(options, server.WithFrontend(server.FrontendConfig{
			RootDir:  frontendDir,
			BasePath: config.FrontendBasePath,
		}))
		log.Printf("frontend static dir: %s", frontendDir)
	}
	if vueFrontendDir := strings.TrimSpace(config.VueFrontendDir); vueFrontendDir != "" {
		options = append(options, server.WithSPAFrontend(server.SPAFrontendConfig{
			RootDir:  vueFrontendDir,
			BasePath: config.VueFrontendBasePath,
		}))
		log.Printf("vue frontend static dir: %s at %s", vueFrontendDir, config.VueFrontendBasePath)
	}
	if proxy := loadLegacyProxy(config); proxy != nil {
		options = append(options, server.WithLegacyProxy(proxy))
	}
	authzDB, closeAuthzDB, err := loadAuthzDB(ctx, config)
	if err != nil {
		log.Fatalf("load authz db: %v", err)
	}
	defer closeAuthzDB()
	if authzDB != nil {
		syncCtx, syncCancel := context.WithTimeout(ctx, 8*time.Second)
		if err := platformauthz.SyncManifestPermissions(syncCtx, authzDB, manifestsFromRegistry(store.List())); err != nil {
			log.Printf("sync manifest permissions skipped: %v", err)
		}
		syncCancel()
		options = append(options, server.WithAuthz(authzDB, config.SessionSecret, config.SessionTTL))
		log.Printf("authz menu filtering: enabled")
	}
	readiness := coreReadiness{config: config, store: store, registryDB: registryDB, authzDB: authzDB}
	options = append(options, server.WithReadiness(readiness.Failures))
	srv := server.New(store, reg, options...)

	log.Printf("jclaw-core listening on %s", config.Addr)
	log.Printf("registry store: %s", storeLabel)
	if err := httpserve.ListenAndServe("jclaw-core", config.Addr, srv.Routes()); err != nil {
		log.Fatal(err)
	}
}

func loadAuthzDB(ctx context.Context, runtime RuntimeConfig) (*sql.DB, func(), error) {
	sessionSecret := runtime.SessionSecret
	config := database.ConfigFromEnv()
	if strings.TrimSpace(config.URL) == "" || strings.TrimSpace(sessionSecret) == "" {
		return nil, func() {}, nil
	}
	db, err := database.Open(ctx, config)
	if err != nil {
		return nil, func() {}, err
	}
	seedCtx, seedCancel := context.WithTimeout(ctx, 8*time.Second)
	if err := platformauthz.SeedDefaults(seedCtx, db); err != nil {
		log.Printf("seed authz defaults skipped: %v", err)
	}
	seedCancel()
	return db, func() { _ = db.Close() }, nil
}

func resolveFrontendDir() string {
	if value := strings.TrimSpace(env("JCLAW_CORE_FRONTEND_DIR", "")); value != "" {
		return value
	}
	candidates := []string{
		filepath.Join("apps", "dashboard", "public"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func loadRegistryStore(ctx context.Context, runtime RuntimeConfig) (registry.AppStore, *sql.DB, func(), string, error) {
	mode := normalizeRegistryStoreMode(runtime.RegistryStoreMode)
	switch mode {
	case "", "file", "json":
		storePath := filepath.Join(runtime.DataDir, "apps.json")
		store, err := registry.NewStore(storePath)
		return store, nil, func() {}, storePath, err
	case "postgres", "database", "sql":
		config := database.ConfigFromEnv()
		db, err := database.Open(ctx, config)
		if err != nil {
			return nil, nil, func() {}, "", err
		}
		return registry.NewSQLStore(db), db, func() { _ = db.Close() }, config.Driver + " registry", nil
	default:
		return nil, nil, func() {}, "", os.ErrInvalid
	}
}

func loadLegacyProxy(runtime RuntimeConfig) *legacyproxy.Proxy {
	configPath := runtime.LegacyRoutesConfig
	if configPath == "" {
		return nil
	}
	proxy, err := legacyproxy.Load(configPath)
	if err != nil {
		log.Fatalf("load legacy route config %s: %v", configPath, err)
	}
	log.Printf("legacy route config: %s", configPath)
	return proxy
}

func manifestsFromRegistry(records []registry.AppRecord) []manifest.Manifest {
	out := make([]manifest.Manifest, 0, len(records))
	for _, record := range records {
		if strings.TrimSpace(record.Manifest.ID) == "" {
			continue
		}
		out = append(out, record.Manifest)
	}
	return out
}

func bootstrapApps(reg *registry.Registry, runtime RuntimeConfig) []bootstrap.AppSource {
	configPath := runtime.AppsConfig
	if configPath == "" {
		return nil
	}

	sources, err := bootstrap.LoadAppSources(configPath)
	if err != nil {
		log.Fatalf("load apps config %s: %v", configPath, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	logAppRegistrationResults("bootstrap", bootstrap.RegisterApps(ctx, reg, sources))
	return sources
}

func refreshApps(ctx context.Context, registrar bootstrap.Registrar, sources []bootstrap.AppSource, interval time.Duration) {
	if len(sources) == 0 || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refreshCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			logAppRegistrationResults("refresh", bootstrap.RegisterApps(refreshCtx, registrar, sources))
			cancel()
		}
	}
}

func logAppRegistrationResults(action string, results []bootstrap.RegisterResult) {
	for _, result := range results {
		if result.Err != nil {
			log.Printf("%s app %s failed: %v", action, result.BaseURL, result.Err)
			continue
		}
		log.Printf("%s app %s registered as %s (%s)", action, result.BaseURL, result.Record.ID, result.Record.Status)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return ""
}
