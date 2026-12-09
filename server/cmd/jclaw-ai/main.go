package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	"github.com/Jclaw-AI/jclaw/server/internal/services/ai"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-ai /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_AI_ADDR")
	flag.Parse()

	ai.LoadEnvFile(
		envPath("DOTENV_CONFIG_PATH"),
		filepath.Join("env", "jclaw-ai.env"),
		filepath.Join("env", "llm-adapter.env"),
		".env",
	)
	config := ai.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := ai.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-ai readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}
	if err := config.ValidateRuntimeConfig(); err != nil {
		log.Fatalf("invalid jclaw-ai runtime config: %v", err)
	}
	adapter := ai.New(config)

	log.Printf("jclaw-ai listening on %s", config.Addr)
	log.Printf("upstream mode=%s source=%s base=%s", adapter.ResolveUpstream().Mode, adapter.ResolveUpstream().Source, adapter.ResolveUpstream().Base)
	if err := httpserve.ListenAndServe("jclaw-ai", config.Addr, adapter.Routes()); err != nil {
		log.Fatal(err)
	}
}

func envPath(key string) string {
	return os.Getenv(key)
}
