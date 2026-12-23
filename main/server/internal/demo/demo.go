// Package demo lets a judge receive a real call without an account. It uses
// the same investigation engine as the rest of the product.
package demo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/platform"
	"bettr-dashboard/internal/rcmapi"
	"bettr-dashboard/internal/recovery"

	"github.com/jackc/pgx/v5"
)

type handler struct {
	s *calls.Store
	t calls.Telephony
	c platform.Config
	r *recovery.Service
}

func Routes(mux *http.ServeMux, r *recovery.Service, c platform.Config) {
	h := handler{s: r.Calls, t: r.Phone, c: c, r: r}
	mux.HandleFunc("GET /api/demo/scenarios", h.scenarios)
	mux.HandleFunc("POST /api/demo/codes", h.sendCode)
	mux.HandleFunc("POST /api/demo/calls", h.startCall)
	mux.HandleFunc("GET /api/investigations/{id}", h.show)
	mux.HandleFunc("GET /api/investigations/{id}/events", h.stream)
}

func (h handler) scenarios(w http.ResponseWriter, r *http.Request) {
	claims, err := h.r.RCM.Scenarios(r.Context())
	if err != nil {
		platform.Internal(w, r, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		ClaimNumber string `json:"claim_number"`
		Payer       string `json:"payer"`
		KnownIssue  string `json:"known_issue"`
		OpenCents   int64  `json:"outstanding_cents"`
	}
	out := make([]item, len(claims))
	for i, c := range claims {
		out[i] = item{c.ScenarioID, c.Title, c.ClaimNumber, c.Payer, c.KnownIssue, c.BilledCents - c.PaidCents}
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"live": h.c.Twilio.Live, "scenarios": out})
}

func (h handler) reject(w http.ResponseWriter, r *http.Request, err error) {
	var le calls.LimitError
	if errors.As(err, &le) {
		platform.Fail(w, http.StatusTooManyRequests, "limit", le.Error())
		return
	}
	platform.Internal(w, r, err)
}

const badPhone = "Enter a US, Canadian or Indian mobile number with its country code, like +14155550123."

func (h handler) sendCode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Phone string `json:"phone"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	if !allowedPhone(in.Phone) {
		platform.Fail(w, http.StatusUnprocessableEntity, "phone", badPhone)
		return
	}
	ip, phone := h.s.Hash(platform.ClientIP(r, h.c.TrustProxy)), h.s.Hash(in.Phone)
	err := h.s.Limited(r.Context(), func(tx pgx.Tx) error {
		var byIP, byPhone, all int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE ip_hash = $1 AND created_at > now() - interval '1 hour'),
			count(*) FILTER (WHERE phone_hash = $2), count(*)
			FROM otp_requests WHERE created_at > now() - interval '1 day'`, ip, phone).Scan(&byIP, &byPhone, &all); err != nil {
			return err
		}
		if byIP >= h.c.MaxPerIPHour*2 || byPhone >= h.c.MaxPerPhone*2 || all >= h.c.MaxPerDay*3 {
			return calls.LimitError("Too many codes requested. Please try again later.")
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO otp_requests (phone_hash, ip_hash) VALUES ($1,$2)`, phone, ip)
		return err
	})
	if err != nil {
		h.reject(w, r, err)
		return
	}
	if err := h.t.SendCode(in.Phone); err != nil {
		slog.ErrorContext(r.Context(), "send code", "err", err)
		platform.Fail(w, http.StatusBadGateway, "sms", "We could not text that number. Check it and try again.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h handler) startCall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ScenarioID string `json:"scenario_id"`
		Phone      string `json:"phone"`
		Code       string `json:"code"`
		Consent    bool   `json:"consent"`
	}
	if !platform.ReadJSON(w, r, &in) {
		return
	}
	switch {
	case !in.Consent:
		platform.Fail(w, http.StatusUnprocessableEntity, "consent", "Agree to receive the call first.")
		return
	case !allowedPhone(in.Phone):
		platform.Fail(w, http.StatusUnprocessableEntity, "phone", badPhone)
		return
	}
	ok, err := h.t.CheckCode(in.Phone, in.Code)
	if err != nil {
		platform.Internal(w, r, err)
		return
	}
	if !ok {
		platform.Fail(w, http.StatusUnprocessableEntity, "code", "That code is wrong or has expired.")
		return
	}

	// Finish even if the browser leaves, so the call is never left untracked.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	id, err := h.r.StartDemo(ctx, in.ScenarioID, in.Phone, h.s.Hash(platform.ClientIP(r, h.c.TrustProxy)))
	if errors.Is(err, rcmapi.ErrNotFound) {
		platform.Fail(w, http.StatusUnprocessableEntity, "scenario", "Choose a scenario.")
		return
	} else if err != nil {
		h.reject(w, r, err)
		return
	}
	platform.WriteJSON(w, http.StatusCreated, map[string]string{"investigation_id": id})
}

// show is public: the random id is the only key, and all data is synthetic.
func (h handler) show(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var out json.RawMessage
	err := pgx.ErrNoRows
	if platform.IsUUID(id) {
		err = h.s.DB.QueryRow(r.Context(), `SELECT jsonb_build_object(
			'id', i.id, 'status', i.status, 'error', i.error, 'result', i.result, 'scenario_id', r.scenario_id,
			'case_id', r.id, 'attempt', i.attempt, 'phone_last4', r.phone_last4, 'started_at', i.started_at, 'ended_at', i.ended_at,
			'claim', jsonb_build_object('claim_number', c.claim_number, 'payer', c.payer_name, 'patient', c.patient_name,
				'service_date', c.service_date, 'procedure', c.procedure_summary, 'billed_cents', c.billed_cents,
				'paid_cents', c.paid_cents, 'financial_status', c.financial_status, 'known_issue', c.known_issue, 'hospital', o.name))
			FROM investigations i JOIN claims c ON c.id = i.claim_id JOIN orgs o ON o.id = i.org_id
			JOIN recovery_cases r ON r.id = i.case_id WHERE i.id = $1 AND c.is_demo`, id).Scan(&out)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		platform.Fail(w, http.StatusNotFound, "not_found", "This investigation does not exist or has expired.")
		return
	} else if err != nil {
		platform.Internal(w, r, err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, out)
}

// stream replays stored events, then follows new ones. Browsers resume from
// the last id they saw, so a reload or dropped connection loses nothing.
func (h handler) stream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var status string
	err := pgx.ErrNoRows
	if platform.IsUUID(id) {
		err = h.s.DB.QueryRow(r.Context(), `SELECT i.status FROM investigations i JOIN claims c ON c.id = i.claim_id
			WHERE i.id = $1 AND c.is_demo`, id).Scan(&status)
	}
	if err != nil {
		// 204 tells EventSource to stop retrying.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var last int64
	fmt.Sscan(r.Header.Get("Last-Event-ID"), &last)

	wake, stop := h.s.Subscribe(id)
	defer stop()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		evs, err := h.s.Events(r.Context(), id, last)
		if err != nil {
			return
		}
		for _, e := range evs {
			b, _ := json.Marshal(e)
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.ID, b)
			last = e.ID
		}
		if len(evs) == 0 {
			fmt.Fprint(w, ": ping\n\n")
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-wake:
		case <-beat.C:
		}
	}
}
