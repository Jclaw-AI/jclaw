package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	authsvc "github.com/Jclaw-AI/jclaw/server/internal/services/auth"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-auth /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_AUTH_ADDR")
	flag.Parse()

	config := authsvc.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := authsvc.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-auth readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}

	service, err := authsvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-auth service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-auth service: %v", err)
		}
	}()
	log.Printf("jclaw-auth listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-auth", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
