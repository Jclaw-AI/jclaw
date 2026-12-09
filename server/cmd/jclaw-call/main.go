package main

import (
	"context"
	"flag"
	"log"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	callsvc "github.com/Jclaw-AI/jclaw/server/internal/services/call"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-call /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address or URL to check for --check-ready; defaults to JCLAW_CALL_ADDR")
	flag.Parse()

	config := callsvc.ConfigFromEnv()
	if *checkReady {
		addr := config.Addr
		if *readyAddr != "" {
			addr = *readyAddr
		}
		if err := callsvc.CheckReady(context.Background(), addr); err != nil {
			log.Fatalf("jclaw-call ready check failed: %v", err)
		}
		return
	}
	service, err := callsvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-call service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-call service: %v", err)
		}
	}()
	log.Printf("jclaw-call listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-call", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
