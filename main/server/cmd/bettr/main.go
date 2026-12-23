// Command bettr runs the recovery platform API.
package main

import (
	"context"
	"log"
	"log/slog"
	"net/http"
	"os"
	"time"

	"bettr-dashboard/internal/agentapi"
	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/demo"
	"bettr-dashboard/internal/platform"
	"bettr-dashboard/internal/rcmapi"
	"bettr-dashboard/internal/recovery"
	"bettr-dashboard/migrations"

	"go.temporal.io/sdk/client"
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
	db, err := platform.OpenDB(ctx, c.DatabaseURL, migrations.For("bettr"))
	if err != nil {
		return err
	}
	defer db.Close()
	tc, err := client.Dial(client.Options{HostPort: c.TemporalAddr, Logger: slog.Default()})
	if err != nil {
		return err
	}
	defer tc.Close()

	store := calls.NewStore(db, c.HashKey)
	cases := &recovery.Service{
		Activities: recovery.Activities{
			Calls: store,
			Phone: calls.NewTelephony(c),
			RCM:   &rcmapi.Client{BaseURL: c.RCMURL, Secret: c.RCMSecret, HTTP: &http.Client{Timeout: 10 * time.Second}},
			Limits: calls.Limits{
				Active: c.MaxActive, PerDay: c.MaxPerDay, PerPhone: c.MaxPerPhone, PerIPHour: c.MaxPerIPHour,
			},
		},
		Temporal: tc, TaskQueue: c.TaskQueue, Secret: c.RCMSecret, MaxCall: c.MaxCall,
	}
	store.OnClosed = cases.CallClosed
	w := cases.Worker()
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", platform.Health(db))
	agentapi.Routes(mux, store, c.AgentSecret)
	calls.Webhooks(mux, store, cases.Phone)
	cases.Routes(mux, c.TrustProxy)
	demo.Routes(mux, cases, c)

	go func() {
		for range time.Tick(time.Minute) {
			if err := store.Sweep(ctx, c.MaxCall, c.Retention); err != nil {
				slog.Error("sweep", "err", err)
			}
		}
	}()
	return platform.Serve(ctx, c.Addr, mux)
}
