// Package calls owns investigations: placing calls, recording what happened
// and turning findings into a result.
package calls

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrClosed   = errors.New("investigation is not in progress")
	ErrInvalid  = errors.New("invalid input")
)

type Store struct {
	DB  *pgxpool.Pool
	key []byte
	// OnClosed runs after a call reaches a final status. It may run twice.
	OnClosed func(ctx context.Context, investigationID string)

	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func NewStore(db *pgxpool.Pool, hashKey string) *Store {
	return &Store{DB: db, key: []byte(hashKey), subs: map[string]map[chan struct{}]struct{}{}}
}

// Hash keys personal values so the database never holds a full phone or IP.
func (s *Store) Hash(v string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(v))
	return m.Sum(nil)
}

func NewToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

type Event struct {
	ID      int64           `json:"id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	At      time.Time       `json:"at"`
}

func NewEvent(kind string, payload any) Event {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err) // only called with our own plain types
	}
	return Event{Kind: kind, Payload: b}
}

// Subscribe signals whenever new events are committed for an investigation.
// ponytail: in-process only; use LISTEN/NOTIFY if the API runs on several hosts.
func (s *Store) Subscribe(id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs[id] == nil {
		s.subs[id] = map[chan struct{}]struct{}{}
	}
	s.subs[id][ch] = struct{}{}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs[id], ch)
		if len(s.subs[id]) == 0 {
			delete(s.subs, id)
		}
	}
}

func (s *Store) notify(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// change locks the investigation, runs fn and appends the events it returns.
// The lock keeps event ids in commit order, so stream readers never skip one.
func (s *Store) change(ctx context.Context, id string, fn func(tx pgx.Tx, status string) ([]Event, error)) error {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `SELECT status FROM investigations WHERE id = $1 FOR UPDATE`, id).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		evs, err := fn(tx, status)
		if err != nil {
			return err
		}
		for _, e := range evs {
			if _, err := tx.Exec(ctx, `INSERT INTO call_events (investigation_id, kind, payload) VALUES ($1,$2,$3)`, id, e.Kind, e.Payload); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.notify(id)
	}
	return err
}

func statusEvent(status string) Event {
	return NewEvent("status", map[string]string{"status": status})
}

func active(status string) bool { return status == "dialing" || status == "in_progress" }

// Append stores events from a live call.
func (s *Store) Append(ctx context.Context, id string, evs []Event) error {
	return s.change(ctx, id, func(_ pgx.Tx, status string) ([]Event, error) {
		if status != "in_progress" {
			return nil, ErrClosed
		}
		return evs, nil
	})
}

func (s *Store) Events(ctx context.Context, id string, after int64) ([]Event, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, kind, payload, created_at FROM call_events
		WHERE investigation_id = $1 AND id > $2 ORDER BY id`, id, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (e Event, err error) {
		err = r.Scan(&e.ID, &e.Kind, &e.Payload, &e.At)
		return
	})
}

type queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func transcript(ctx context.Context, q queryer, id string) ([]Line, error) {
	rows, err := q.Query(ctx, `SELECT payload->>'role', payload->>'text' FROM call_events
		WHERE investigation_id = $1 AND kind = 'transcript' ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Line])
}

func findings(ctx context.Context, q queryer, id string) ([]Finding, error) {
	rows, err := q.Query(ctx, `SELECT field, value, certainty, evidence FROM findings
		WHERE investigation_id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Finding])
}

// Session is what the voice agent learns when a call connects. Identity
// details are left out; the agent asks for them through tools when needed.
type Session struct {
	InvestigationID string `json:"investigation_id"`
	Hospital        string `json:"hospital"`
	Payer           string `json:"payer"`
	ClaimNumber     string `json:"claim_number"`
	KnownIssue      string `json:"known_issue"`
	Greeting        string `json:"greeting"`
	// Previous holds the results of earlier calls on this case, oldest first.
	Previous json.RawMessage `json:"previous"`
	History  []Line          `json:"history"`
}

// Connect ties a call to its investigation. Twilio repeats the token when it
// reconnects a dropped socket, so it stays valid, but only for the same call.
func (s *Store) Connect(ctx context.Context, token, callSID string) (Session, error) {
	var out Session
	h := sha256.Sum256([]byte(token))
	err := s.DB.QueryRow(ctx, `SELECT id FROM investigations WHERE token_hash = $1`, h[:]).Scan(&out.InvestigationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	} else if err != nil {
		return out, err
	}
	err = s.change(ctx, out.InvestigationID, func(tx pgx.Tx, status string) ([]Event, error) {
		if !active(status) {
			return nil, ErrClosed
		}
		tag, err := tx.Exec(ctx, `UPDATE investigations SET call_sid = $2, status = 'in_progress',
			started_at = COALESCE(started_at, now()) WHERE id = $1 AND (call_sid IS NULL OR call_sid = $2)`,
			out.InvestigationID, callSID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, ErrNotFound
		}
		var attempt int
		err = tx.QueryRow(ctx, `SELECT o.name, c.payer_name, c.claim_number, c.known_issue, i.attempt,
			(SELECT COALESCE(jsonb_agg(jsonb_build_object('called_on', p.started_at::date, 'summary', p.result->'summary',
				'findings', p.result->'findings', 'next_action', p.result->'next_action',
				'approved_by_hospital', r.status = 'approved') ORDER BY p.attempt), '[]')
			 FROM investigations p LEFT JOIN review_tasks r ON r.investigation_id = p.id
			 WHERE p.case_id = i.case_id AND p.attempt < i.attempt AND p.status = 'completed')
			FROM investigations i JOIN claims c ON c.id = i.claim_id JOIN orgs o ON o.id = i.org_id
			WHERE i.id = $1`, out.InvestigationID).Scan(&out.Hospital, &out.Payer, &out.ClaimNumber, &out.KnownIssue, &attempt, &out.Previous)
		if err != nil {
			return nil, err
		}
		out.Greeting = Greeting(out.Hospital, attempt > 1)
		if out.History, err = transcript(ctx, tx, out.InvestigationID); err != nil {
			return nil, err
		}
		if status == "in_progress" {
			return []Event{NewEvent("reconnected", struct{}{})}, nil
		}
		return []Event{statusEvent("in_progress"), NewEvent("transcript", Line{"agent", out.Greeting})}, nil
	})
	return out, err
}

func Greeting(hospital string, followUp bool) string {
	if followUp {
		return "Hi, this is an automated assistant calling back on behalf of " + hospital +
			" about a claim we discussed earlier. Who am I speaking with?"
	}
	return "Hi, this is an automated assistant calling on behalf of " + hospital +
		" about an outstanding claim. Who am I speaking with?"
}

// Record saves one finding and returns it as stored, with advice if downgraded.
func (s *Store) Record(ctx context.Context, id string, f Finding) (Finding, string, error) {
	if !f.valid() {
		return f, "", ErrInvalid
	}
	var note string
	err := s.change(ctx, id, func(tx pgx.Tx, status string) ([]Event, error) {
		if status != "in_progress" {
			return nil, ErrClosed
		}
		talk, err := transcript(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		f, note = Check(f, talk)
		return []Event{NewEvent("finding", f)}, saveFinding(ctx, tx, id, f)
	})
	return f, note, err
}

func saveFinding(ctx context.Context, tx pgx.Tx, id string, f Finding) error {
	_, err := tx.Exec(ctx, `INSERT INTO findings (investigation_id, field, slot, value, certainty, evidence)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (investigation_id, field, slot) DO UPDATE
		SET value = EXCLUDED.value, certainty = EXCLUDED.certainty, evidence = EXCLUDED.evidence, updated_at = now()`,
		id, f.Field, f.slot(), f.Value, f.Certainty, f.Evidence)
	return err
}

type Wrapup struct {
	Summary    string    `json:"summary"`
	Unresolved []string  `json:"unresolved_questions"`
	Findings   []Finding `json:"findings"`
	EndReason  string    `json:"end_reason"`
}

type Result struct {
	Summary     string    `json:"summary"`
	Unresolved  []string  `json:"unresolved_questions"`
	Findings    []Finding `json:"findings"`
	NextAction  string    `json:"next_action"`
	HumanReview bool      `json:"human_review"`
	EndReason   string    `json:"end_reason"`
}

// Complete closes the investigation once. Later calls change nothing.
func (s *Store) Complete(ctx context.Context, id string, w Wrapup) error {
	return s.closing(ctx, id, s.change(ctx, id, func(tx pgx.Tx, status string) ([]Event, error) {
		if !active(status) {
			return nil, nil
		}
		talk, err := transcript(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		have, err := findings(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		live := map[string]bool{}
		for _, f := range have {
			live[f.Field] = true
		}
		var evs []Event
		// Facts recorded during the call win over the after-call pass.
		for _, f := range w.Findings {
			if live[f.Field] || !f.valid() {
				continue
			}
			f, _ = Check(f, talk)
			if err := saveFinding(ctx, tx, id, f); err != nil {
				return nil, err
			}
			evs = append(evs, NewEvent("finding", f))
		}
		if have, err = findings(ctx, tx, id); err != nil {
			return nil, err
		}

		next, heard := "completed", false
		for _, l := range talk {
			heard = heard || l.Role == "caller"
		}
		var msg *string
		if !heard {
			m := "The call ended before anyone spoke."
			next, msg = "failed", &m
		}
		var asked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM call_events
			WHERE investigation_id = $1 AND kind = 'review_requested')`, id).Scan(&asked); err != nil {
			return nil, err
		}
		res := Result{Summary: w.Summary, Unresolved: w.Unresolved, Findings: have, EndReason: w.EndReason}
		if res.Unresolved == nil {
			res.Unresolved = []string{}
		}
		res.NextAction, res.HumanReview = Decide(have, asked)
		if _, err := tx.Exec(ctx, `UPDATE investigations SET status = $2, result = $3, error = $4, ended_at = now()
			WHERE id = $1`, id, next, res, msg); err != nil {
			return nil, err
		}
		return append(evs, NewEvent("result", res), statusEvent(next)), nil
	}))
}

func (s *Store) closing(ctx context.Context, id string, err error) error {
	if err == nil && s.OnClosed != nil {
		s.OnClosed(ctx, id)
	}
	return err
}

// Close ends a call that never reached a conversation.
func (s *Store) Close(ctx context.Context, id, status, reason string) error {
	return s.closing(ctx, id, s.change(ctx, id, func(tx pgx.Tx, cur string) ([]Event, error) {
		if !active(cur) {
			return nil, nil
		}
		_, err := tx.Exec(ctx, `UPDATE investigations SET status = $2, error = $3, ended_at = now() WHERE id = $1`, id, status, reason)
		return []Event{NewEvent("status", map[string]string{"status": status, "reason": reason})}, err
	}))
}

// Sweep frees slots held by calls that went silent and drops expired demos.
func (s *Store) Sweep(ctx context.Context, maxCall, retention time.Duration) error {
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM investigations
		WHERE status IN ('dialing','in_progress') AND created_at < $1`, time.Now().Add(-maxCall-3*time.Minute))
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.Close(ctx, id, "failed", "The call stopped responding."); err != nil {
			return err
		}
	}
	// Judges are promised this, so it must not depend on the workflow.
	if _, err := s.DB.Exec(ctx, `UPDATE recovery_cases SET phone_enc = NULL
		WHERE is_demo AND phone_enc IS NOT NULL AND created_at < now() - interval '24 hours'`); err != nil {
		return err
	}
	old := time.Now().Add(-retention)
	if _, err := s.DB.Exec(ctx, `DELETE FROM claims WHERE is_demo AND created_at < $1`, old); err != nil {
		return err
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM webhook_receipts WHERE received_at < now() - interval '30 days'`); err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `DELETE FROM otp_requests WHERE created_at < now() - interval '2 days'`)
	return err
}
