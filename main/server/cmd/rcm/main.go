// Command rcm runs the simulated hospital billing system.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"bettr-dashboard/internal/platform"
	"bettr-dashboard/internal/rcm"
	"bettr-dashboard/migrations"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	url, secret, hook := os.Getenv("RCM_DATABASE_URL"), os.Getenv("RCM_SECRET"), os.Getenv("RCM_WEBHOOK_URL")
	if url == "" || secret == "" || hook == "" {
		return errors.New("RCM_DATABASE_URL, RCM_SECRET and RCM_WEBHOOK_URL are required")
	}
	db, err := platform.OpenDB(ctx, url, migrations.For("rcm"))
	if err != nil {
		return err
	}
	defer db.Close()
	s := &rcm.Service{DB: db, Secret: secret, WebhookURL: hook, Retention: 45 * 24 * time.Hour}
	h, err := s.Handler()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go s.Run(ctx)
	return platform.Serve(ctx, platform.Getenv("RCM_ADDR", ":8081"), h)
}
