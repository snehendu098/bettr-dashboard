// Command bettr runs the recovery platform API.
package main

import (
	"context"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	"bettr-dashboard/internal/agentapi"
	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/demo"
	"bettr-dashboard/internal/platform"
	"bettr-dashboard/migrations"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	c, err := platform.LoadConfig()
	if err != nil {
		return err
	}
	sub, err := fs.Sub(migrations.Bettr, "bettr")
	if err != nil {
		return err
	}
	db, err := platform.OpenDB(ctx, c.DatabaseURL, sub)
	if err != nil {
		return err
	}
	defer db.Close()

	store, phone := calls.NewStore(db, c.HashKey), calls.NewTelephony(c)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if db.Ping(r.Context()) != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	agentapi.Routes(mux, store, c.AgentSecret)
	calls.Webhooks(mux, store, phone)
	if err := demo.Routes(mux, store, phone, c); err != nil {
		return err
	}

	go func() {
		for range time.Tick(time.Minute) {
			if err := store.Sweep(ctx, c.MaxCall, c.Retention); err != nil {
				slog.Error("sweep", "err", err)
			}
		}
	}()
	return platform.Serve(ctx, c.Addr, mux)
}
