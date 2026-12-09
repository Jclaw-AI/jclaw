package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	adminsvc "github.com/Jclaw-AI/jclaw/server/internal/services/admin"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-admin /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_ADMIN_ADDR")
	flag.Parse()

	config := adminsvc.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := adminsvc.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-admin readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}
	service, err := adminsvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-admin service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-admin service: %v", err)
		}
	}()
	service.StartBackground(context.Background())
	log.Printf("jclaw-admin listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-admin", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
