// Package demo lets a judge receive a real call without an account. It uses
// the same investigation engine as the rest of the product.
package demo

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/platform"

	"github.com/jackc/pgx/v5"
)

//go:embed claims.json
var claimsJSON []byte

type claim struct {
	ScenarioID  string          `json:"scenario_id"`
	Title       string          `json:"title"`
	ClaimNumber string          `json:"claim_number"`
	Payer       string          `json:"payer"`
	Patient     string          `json:"patient"`
	DOB         string          `json:"dob"`
	MemberID    string          `json:"member_id"`
	ServiceDate string          `json:"service_date"`
	SubmittedOn string          `json:"submitted_on"`
	Procedure   string          `json:"procedure"`
	BilledCents int64           `json:"billed_cents"`
	PaidCents   int64           `json:"paid_cents"`
	Status      string          `json:"status"`
	KnownIssue  string          `json:"known_issue"`
	Documents   json.RawMessage `json:"documents"`
}

type handler struct {
	s      *calls.Store
	t      calls.Telephony
	c      platform.Config
	claims []claim
}

func Routes(mux *http.ServeMux, s *calls.Store, t calls.Telephony, c platform.Config) error {
	h := handler{s: s, t: t, c: c}
	if err := json.Unmarshal(claimsJSON, &h.claims); err != nil {
		return fmt.Errorf("demo claims: %w", err)
	}
	mux.HandleFunc("GET /api/demo/scenarios", h.scenarios)
	mux.HandleFunc("POST /api/demo/codes", h.sendCode)
	mux.HandleFunc("POST /api/demo/calls", h.startCall)
	mux.HandleFunc("GET /api/investigations/{id}", h.show)
	mux.HandleFunc("GET /api/investigations/{id}/events", h.stream)
	return nil
}

func (h handler) scenarios(w http.ResponseWriter, _ *http.Request) {
	type item struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		ClaimNumber string `json:"claim_number"`
		Payer       string `json:"payer"`
		KnownIssue  string `json:"known_issue"`
		OpenCents   int64  `json:"outstanding_cents"`
	}
	out := make([]item, len(h.claims))
	for i, c := range h.claims {
		out[i] = item{c.ScenarioID, c.Title, c.ClaimNumber, c.Payer, c.KnownIssue, c.BilledCents - c.PaidCents}
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"live": h.c.Twilio.Live, "scenarios": out})
}

type limitError string

func (e limitError) Error() string { return string(e) }

// limited runs fn in a transaction that holds one global lock, so parallel
// requests cannot slip past the caps.
func (h handler) limited(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, h.s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7201)`); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (h handler) reject(w http.ResponseWriter, r *http.Request, err error) {
	var le limitError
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
	err := h.limited(r.Context(), func(tx pgx.Tx) error {
		var byIP, byPhone, all int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FILTER (WHERE ip_hash = $1 AND created_at > now() - interval '1 hour'),
			count(*) FILTER (WHERE phone_hash = $2), count(*)
			FROM otp_requests WHERE created_at > now() - interval '1 day'`, ip, phone).Scan(&byIP, &byPhone, &all); err != nil {
			return err
		}
		if byIP >= h.c.MaxPerIPHour*2 || byPhone >= h.c.MaxPerPhone*2 || all >= h.c.MaxPerDay*3 {
			return limitError("Too many codes requested. Please try again later.")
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
	var c *claim
	for i := range h.claims {
		if h.claims[i].ScenarioID == in.ScenarioID {
			c = &h.claims[i]
		}
	}
	switch {
	case c == nil:
		platform.Fail(w, http.StatusUnprocessableEntity, "scenario", "Choose a scenario.")
		return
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

	token := calls.NewToken()
	id, hospital, err := h.create(r, *c, in.Phone, token)
	if err != nil {
		h.reject(w, r, err)
		return
	}
	// Finish even if the browser leaves, so the call is never left untracked.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	sid, err := h.t.Dial(in.Phone, token, calls.Greeting(hospital))
	if err != nil {
		slog.ErrorContext(ctx, "dial", "investigation", id, "err", err)
		if err := h.s.Close(ctx, id, "failed", "The call could not be placed."); err != nil {
			slog.ErrorContext(ctx, "close after dial", "err", err)
		}
		platform.Fail(w, http.StatusBadGateway, "dial", "The call could not be placed. Please try again.")
		return
	}
	if sid != "" {
		if _, err := h.s.DB.Exec(ctx, `UPDATE investigations SET call_sid = $2 WHERE id = $1 AND call_sid IS NULL`, id, sid); err != nil {
			slog.ErrorContext(ctx, "save call sid", "investigation", id, "err", err)
		}
	}
	platform.WriteJSON(w, http.StatusCreated, map[string]string{"investigation_id": id})
}

// create checks every cap and gives this session its own copy of the claim.
func (h handler) create(r *http.Request, c claim, phone, token string) (id, hospital string, err error) {
	ctx := r.Context()
	ip, ph := h.s.Hash(platform.ClientIP(r, h.c.TrustProxy)), h.s.Hash(phone)
	err = h.limited(ctx, func(tx pgx.Tx) error {
		var live, all, byPhone, byIP int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status IN ('dialing','in_progress')), count(*),
			count(*) FILTER (WHERE phone_hash = $1),
			count(*) FILTER (WHERE ip_hash = $2 AND created_at > now() - interval '1 hour')
			FROM investigations WHERE created_at > now() - interval '1 day'`, ph, ip).Scan(&live, &all, &byPhone, &byIP); err != nil {
			return err
		}
		switch {
		case live >= h.c.MaxActive:
			return limitError("All demo lines are busy. Try again in a few minutes.")
		case all >= h.c.MaxPerDay:
			return limitError("Today's demo calls are used up. Please come back tomorrow.")
		case byPhone >= h.c.MaxPerPhone, byIP >= h.c.MaxPerIPHour:
			return limitError("You have reached the call limit. Please try again later.")
		}
		var org, claimID string
		if err := tx.QueryRow(ctx, `INSERT INTO orgs (name, npi, tin, callback_phone)
			VALUES ('Lakeside General Hospital', '1993999998', '00-1234567', '+1 555 010 0142')
			ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id, name`).Scan(&org, &hospital); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO claims (org_id, is_demo, claim_number, payer_name, patient_name, patient_dob,
			member_id, service_date, submitted_on, procedure_summary, billed_cents, paid_cents, financial_status, known_issue, documents)
			VALUES ($1,true,$2,$3,$4,$5::text::date,$6,$7::text::date,$8::text::date,$9,$10,$11,$12,$13,$14) RETURNING id`,
			org, c.ClaimNumber, c.Payer, c.Patient, c.DOB, c.MemberID, c.ServiceDate, c.SubmittedOn, c.Procedure,
			c.BilledCents, c.PaidCents, c.Status, c.KnownIssue, c.Documents).Scan(&claimID); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(token))
		return tx.QueryRow(ctx, `INSERT INTO investigations (org_id, claim_id, scenario_id, token_hash, phone_hash, phone_last4, ip_hash, consent_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,now()) RETURNING id`,
			org, claimID, c.ScenarioID, sum[:], ph, phone[len(phone)-4:], ip).Scan(&id)
	})
	return id, hospital, err
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// show is public: the random id is the only key, and all data is synthetic.
func (h handler) show(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var out json.RawMessage
	err := pgx.ErrNoRows
	if uuid.MatchString(id) {
		err = h.s.DB.QueryRow(r.Context(), `SELECT jsonb_build_object(
			'id', i.id, 'status', i.status, 'error', i.error, 'result', i.result, 'scenario_id', i.scenario_id,
			'phone_last4', i.phone_last4, 'started_at', i.started_at, 'ended_at', i.ended_at,
			'claim', jsonb_build_object('claim_number', c.claim_number, 'payer', c.payer_name, 'patient', c.patient_name,
				'service_date', c.service_date, 'procedure', c.procedure_summary, 'billed_cents', c.billed_cents,
				'paid_cents', c.paid_cents, 'financial_status', c.financial_status, 'known_issue', c.known_issue, 'hospital', o.name))
			FROM investigations i JOIN claims c ON c.id = i.claim_id JOIN orgs o ON o.id = i.org_id
			WHERE i.id = $1 AND c.is_demo`, id).Scan(&out)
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
	if uuid.MatchString(id) {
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
