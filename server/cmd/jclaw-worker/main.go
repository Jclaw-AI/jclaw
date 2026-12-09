package main

import (
	"context"
	"flag"
	"log"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	workersvc "github.com/Jclaw-AI/jclaw/server/internal/services/worker"
)

func main() {

	if len(os.Args) > 1 && os.Args[1] == workersvc.WorkbenchTokenCommandName {
		os.Exit(workersvc.RunWorkbenchTokenCommand(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-worker /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address to check; defaults to JCLAW_WORKER_ADDR")
	flag.Parse()

	config := workersvc.ConfigFromEnv()
	if *readyAddr != "" {
		config.Addr = *readyAddr
	}
	if *checkReady {
		if err := workersvc.CheckReady(context.Background(), config.Addr); err != nil {
			log.Printf("jclaw-worker readiness check failed: %v", err)
			os.Exit(1)
		}
		return
	}

	service, err := workersvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-worker service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-worker service: %v", err)
		}
	}()
	service.StartBackground(context.Background())
	log.Printf("jclaw-worker listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-worker", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
