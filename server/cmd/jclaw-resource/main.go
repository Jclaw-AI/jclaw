package main

import (
	"context"
	"flag"
	"log"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/httpserve"
	resourcesvc "github.com/Jclaw-AI/jclaw/server/internal/services/resource"
)

func main() {
	checkReady := flag.Bool("check-ready", false, "check the local jclaw-resource /readyz endpoint and exit")
	readyAddr := flag.String("ready-addr", "", "address or URL to check for --check-ready; defaults to JCLAW_RESOURCE_ADDR")
	flag.Parse()

	config := resourcesvc.ConfigFromEnv()
	if *checkReady {
		addr := config.Addr
		if *readyAddr != "" {
			addr = *readyAddr
		}
		if err := resourcesvc.CheckReady(context.Background(), addr); err != nil {
			log.Fatalf("jclaw-resource ready check failed: %v", err)
		}
		return
	}
	service, err := resourcesvc.New(config)
	if err != nil {
		log.Fatalf("build jclaw-resource service: %v", err)
	}
	defer func() {
		if err := service.Close(); err != nil {
			log.Printf("close jclaw-resource service: %v", err)
		}
	}()
	log.Printf("jclaw-resource listening on %s", config.Addr)
	if err := httpserve.ListenAndServe("jclaw-resource", config.Addr, service.Routes()); err != nil {
		log.Fatal(err)
	}
}
