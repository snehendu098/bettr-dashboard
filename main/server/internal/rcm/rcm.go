// Package rcm simulates a hospital's billing system. It has its own database
// and talks to bettr only through the rcmapi contract.
package rcm

import (
	"bytes"
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"bettr-dashboard/internal/platform"
	"bettr-dashboard/internal/rcmapi"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed claims.json
var claimsJSON []byte

var hospital = rcmapi.Hospital{
	Name: "Lakeside General Hospital", NPI: "1993999998", TIN: "00-1234567", CallbackPhone: "+1 555 010 0142",
}

type Service struct {
	DB         *pgxpool.Pool
	Secret     string // shared with bettr, for its calls and for signing ours
	WebhookURL string
	Retention  time.Duration

	scenarios []rcmapi.Claim
}

func (s *Service) Handler() (http.Handler, error) {
	if err := json.Unmarshal(claimsJSON, &s.scenarios); err != nil {
		return nil, fmt.Errorf("scenarios: %w", err)
	}
	for i := range s.scenarios {
		s.scenarios[i].Hospital = hospital
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", platform.Health(s.DB))
	mux.HandleFunc("GET /integration/scenarios", s.auth(func(w http.ResponseWriter, _ *http.Request) {
		platform.WriteJSON(w, http.StatusOK, s.scenarios)
	}))
	mux.HandleFunc("POST /integration/sandbox-claims", s.auth(s.openSandbox))
	mux.HandleFunc("POST /integration/claims/{id}/results", s.auth(s.saveResult))
	// Hospital screens. A sandbox claim's random id is its only key.
	mux.HandleFunc("GET /rcm/claims/{id}", s.show)
	mux.HandleFunc("POST /rcm/claims/{id}/payment", s.postPayment)
	return mux, nil
}

func (s *Service) auth(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + s.Secret)
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			platform.Fail(w, http.StatusUnauthorized, "unauthorized", "Unauthorized.")
			return
		}
		next(w, r)
	}
}

func (s *Service) openSandbox(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ScenarioID string `json:"scenario_id"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	for _, c := range s.scenarios {
		if c.ScenarioID != in.ScenarioID {
			continue
		}
		c.Version = 1
		err := s.DB.QueryRow(r.Context(), `INSERT INTO claims (is_sandbox, data, paid_cents, status)
			VALUES (true, $1, $2, $3) RETURNING id`, c, c.PaidCents, c.Status).Scan(&c.ID)
		if err != nil {
			platform.Internal(w, r, err)
			return
		}
		platform.WriteJSON(w, http.StatusCreated, c)
		return
	}
	platform.Fail(w, http.StatusNotFound, "not_found", "No such scenario.")
}

const claimColumns = `SELECT data, id::text, version, paid_cents, status FROM claims WHERE id = $1`

func scanClaim(row pgx.Row) (c rcmapi.Claim, err error) {
	var id, status string
	var version, paid int64
	err = row.Scan(&c, &id, &version, &paid, &status)
	c.ID, c.Version, c.PaidCents, c.Status = id, version, paid, status
	return
}

func (s *Service) saveResult(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key    string          `json:"idempotency_key"`
		Result json.RawMessage `json:"result"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	if in.Key == "" || len(in.Result) == 0 || !platform.IsUUID(r.PathValue("id")) {
		platform.Fail(w, http.StatusUnprocessableEntity, "invalid", "A claim, key and result are required.")
		return
	}
	var exists bool
	err := pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM claims WHERE id = $1)`, r.PathValue("id")).Scan(&exists); err != nil || !exists {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO notes (claim_id, idempotency_key, body) VALUES ($1,$2,$3)
			ON CONFLICT (idempotency_key) DO NOTHING`, r.PathValue("id"), in.Key, in.Result)
		return err
	})
	switch {
	case err != nil:
		platform.Internal(w, r, err)
	case !exists:
		platform.Fail(w, http.StatusNotFound, "not_found", "No such claim.")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) show(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !platform.IsUUID(id) {
		platform.Fail(w, http.StatusNotFound, "not_found", "This claim does not exist or has expired.")
		return
	}
	c, err := scanClaim(s.DB.QueryRow(r.Context(), claimColumns, id))
	if errors.Is(err, pgx.ErrNoRows) {
		platform.Fail(w, http.StatusNotFound, "not_found", "This claim does not exist or has expired.")
		return
	}
	var notes json.RawMessage
	if err == nil {
		err = s.DB.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(jsonb_build_object('at', created_at, 'result', body)
			ORDER BY id), '[]') FROM notes WHERE claim_id = $1`, id).Scan(&notes)
	}
	if err != nil {
		platform.Internal(w, r, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"claim": c, "notes": notes})
}

// postPayment plays the insurer's remittance reaching the hospital. The event
// is stored with the change, so a crash cannot lose it.
func (s *Service) postPayment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := pgx.ErrNoRows
	if platform.IsUUID(id) {
		err = pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
			c, err := scanClaim(tx.QueryRow(r.Context(), claimColumns+` AND is_sandbox FOR UPDATE`, id))
			if err != nil || c.Status == "paid" {
				return err
			}
			c.Version, c.PaidCents, c.Status = c.Version+1, c.ExpectedCents, "paid"
			if _, err := tx.Exec(r.Context(), `UPDATE claims SET version = $2, paid_cents = $3, status = $4 WHERE id = $1`,
				id, c.Version, c.PaidCents, c.Status); err != nil {
				return err
			}
			_, err = tx.Exec(r.Context(), `INSERT INTO outbox (claim_id, body) VALUES ($1, $2)`, id, c)
			return err
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		platform.Fail(w, http.StatusNotFound, "not_found", "This claim does not exist or has expired.")
		return
	} else if err != nil {
		platform.Internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Run delivers webhooks and removes expired sandboxes until ctx ends.
func (s *Service) Run(ctx context.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var swept time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for {
			more, err := s.deliverOne(ctx, client)
			if err != nil {
				slog.Error("webhook delivery", "err", err)
			}
			if err != nil || !more {
				break
			}
		}
		if time.Since(swept) > time.Hour {
			swept = time.Now()
			if _, err := s.DB.Exec(ctx, `DELETE FROM claims WHERE is_sandbox AND created_at < $1`, time.Now().Add(-s.Retention)); err != nil {
				slog.Error("sweep", "err", err)
			}
		}
	}
}

// deliverOne sends the next due event. Failures are retried for about a day.
func (s *Service) deliverOne(ctx context.Context, client *http.Client) (sent bool, err error) {
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var ev rcmapi.ClaimUpdated
		err := tx.QueryRow(ctx, `SELECT id::text, body FROM outbox
			WHERE delivered_at IS NULL AND next_at <= now() AND attempts < 30
			ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&ev.EventID, &ev.Claim)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		sent = true
		if err := s.post(ctx, client, ev); err != nil {
			slog.Warn("webhook rejected, will retry", "event", ev.EventID, "err", err)
			_, err = tx.Exec(ctx, `UPDATE outbox SET attempts = attempts + 1,
				next_at = now() + least(interval '1 hour', interval '2 seconds' * power(2, least(attempts, 12))) WHERE id = $1`, ev.EventID)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE outbox SET attempts = attempts + 1, delivered_at = now() WHERE id = $1`, ev.EventID)
		return err
	})
	return
}

func (s *Service) post(ctx context.Context, client *http.Client, ev rcmapi.ClaimUpdated) error {
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", s.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(rcmapi.SignatureHeader, rcmapi.Sign(s.Secret, time.Now(), body))
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return errors.New(res.Status)
	}
	return nil
}
