// Command jclaw-migrate applies the embedded database migrations.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/migrations"
)

func main() {
	var dryRun, listOnly, bootstrap bool
	var driver, url string
	var timeout time.Duration
	flag.BoolVar(&dryRun, "dry-run", false, "print pending migrations without applying them")
	flag.BoolVar(&listOnly, "list", false, "list embedded migrations")
	flag.StringVar(&driver, "driver", "", "database/sql driver name; defaults to JCLAW_DATABASE_DRIVER or postgres")
	flag.StringVar(&url, "url", "", "database URL; defaults to JCLAW_DATABASE_URL or DATABASE_URL")
	flag.BoolVar(&bootstrap, "bootstrap-admin", false, "link the Mattermost admin, bot and team from the environment to JClaw, then exit")
	flag.DurationVar(&timeout, "timeout", 30*time.Minute, "overall database migration timeout")
	flag.Parse()

	items, err := migrations.List()
	if err != nil {
		log.Fatalf("load migrations: %v", err)
	}
	if listOnly {
		printMigrations(items)
		return
	}

	config := database.ConfigFromEnv()
	config.StatementTimeout, config.IdleInTransactionTimeout = 0, 0
	if driver != "" {
		config.Driver = driver
	}
	if url != "" {
		config.URL = url
	}
	if config.URL == "" {
		fmt.Fprintln(os.Stderr, "no database URL: set JCLAW_DATABASE_URL or pass -url")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	db, err := database.Open(ctx, config)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer db.Close()

	if bootstrap {
		if err := bootstrapAdmin(ctx, db); err != nil {
			log.Fatalf("bootstrap admin: %v", err)
		}
		fmt.Println("admin linked to JClaw")
		return
	}

	applied, err := migrations.VerifiedAppliedVersions(ctx, db, items)
	if err != nil {
		log.Fatalf("read applied migrations: %v", err)
	}
	pending := migrations.Plan(applied, items)
	if dryRun {
		fmt.Printf("pending migrations: %d\n", len(pending))
		printMigrations(pending)
		return
	}
	result, err := migrations.Apply(ctx, db, pending)
	if err != nil {
		log.Fatalf("apply migrations: %v", err)
	}
	fmt.Printf("applied migrations: %d\n", len(result.Applied))
	printMigrations(result.Applied)
}

func printMigrations(items []migrations.Migration) {
	for _, item := range items {
		fmt.Printf("%04d %s\n", item.Version, item.Name)
	}
}
