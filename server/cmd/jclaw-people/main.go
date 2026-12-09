package main

import (
	"context"
	"flag"
	"log"
	"os"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	peoplesvc "github.com/Jclaw-AI/jclaw/server/internal/services/people"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-people /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_PEOPLE_ADDR")
	flag.Parse()

	config := peoplesvc.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := peoplesvc.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-people readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}
	service, err := peoplesvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-people service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-people service: %v", err)
		}
	}()

	backgroundCtx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	go service.RunBackground(backgroundCtx)
	log.Printf("jclaw-people listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-people", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
