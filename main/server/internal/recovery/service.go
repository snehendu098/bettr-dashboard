// Package recovery turns single calls into a claim's full recovery: approval,
// write-back, follow-up calls and verified payment.
package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/platform"
	"bettr-dashboard/internal/rcmapi"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

var ErrState = errors.New("the case is not waiting for this")

type Service struct {
	Activities
	Temporal  client.Client
	TaskQueue string
	Secret    string // verifies billing system webhooks
	MaxCall   time.Duration
}

// Worker runs workflows in this process.
func (s *Service) Worker() worker.Worker {
	w := worker.New(s.Temporal, s.TaskQueue, worker.Options{})
	w.RegisterWorkflow(Recover)
	w.RegisterActivity(&s.Activities)
	return w
}

func workflowID(caseID string) string { return "case-" + caseID }

func (s *Service) signal(ctx context.Context, caseID, name string, arg any) error {
	err := s.Temporal.SignalWorkflow(ctx, workflowID(caseID), "", name, arg)
	var gone *serviceerror.NotFound
	if errors.As(err, &gone) {
		return ErrState // the case already closed
	}
	return err
}

// CallClosed wakes the workflow early. If the signal is lost, the workflow's
// own timer still picks up the outcome.
func (s *Service) CallClosed(ctx context.Context, inv string) {
	var caseID string
	err := s.Calls.DB.QueryRow(ctx, `SELECT case_id::text FROM investigations WHERE id = $1`, inv).Scan(&caseID)
	if err == nil {
		err = s.signal(ctx, caseID, sigCallClosed, inv)
	}
	if err != nil && !errors.Is(err, ErrState) {
		slog.ErrorContext(ctx, "signal call closed", "investigation", inv, "err", err)
	}
}

// StartDemo opens a case on a private copy of a scenario claim and calls the judge.
func (s *Service) StartDemo(ctx context.Context, scenarioID, phone string, ipHash []byte) (inv string, err error) {
	c, err := s.RCM.OpenSandbox(ctx, scenarioID)
	if err != nil {
		return "", err
	}
	var caseID string
	hash := s.Calls.Hash(phone)
	err = s.Calls.Limited(ctx, func(tx pgx.Tx) error {
		if err := s.Calls.CheckLimits(ctx, tx, s.Limits, hash, ipHash); err != nil {
			return err
		}
		var org, claimID string
		if err := tx.QueryRow(ctx, `INSERT INTO orgs (name, npi, tin, callback_phone) VALUES ($1,$2,$3,$4)
			ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name RETURNING id`,
			c.Hospital.Name, c.Hospital.NPI, c.Hospital.TIN, c.Hospital.CallbackPhone).Scan(&org); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO claims (org_id, is_demo, external_id, external_version, claim_number, payer_name,
			patient_name, patient_dob, member_id, service_date, submitted_on, procedure_summary, billed_cents, paid_cents,
			financial_status, known_issue, documents)
			VALUES ($1,true,$2,$3,$4,$5,$6,$7::text::date,$8,$9::text::date,$10::text::date,$11,$12,$13,$14,$15,$16) RETURNING id`,
			org, c.ID, c.Version, c.ClaimNumber, c.Payer, c.Patient, c.DOB, c.MemberID, c.ServiceDate, c.SubmittedOn,
			c.Procedure, c.BilledCents, c.PaidCents, c.Status, c.KnownIssue, c.Documents).Scan(&claimID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO recovery_cases (org_id, claim_id, scenario_id, is_demo, phone_enc, phone_hash, phone_last4, consent_at)
			VALUES ($1,$2,$3,true,$4,$5,$6,now()) RETURNING id`,
			org, claimID, scenarioID, s.Calls.Seal(phone), hash, phone[len(phone)-4:]).Scan(&caseID); err != nil {
			return err
		}
		var err error
		if inv, err = s.Calls.Reserve(ctx, tx, caseID, ipHash); err != nil {
			return err
		}
		return addEvent(ctx, tx, caseID, "queued", "")
	})
	if err != nil {
		return "", err
	}
	_, err = s.Temporal.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflowID(caseID), TaskQueue: s.TaskQueue},
		Recover, Input{CaseID: caseID, InvestigationID: inv, Demo: true, MaxCall: s.MaxCall})
	if err != nil {
		return "", errors.Join(err,
			s.Calls.Close(ctx, inv, "failed", "The call could not be scheduled."),
			s.SetState(ctx, StateChange{CaseID: caseID, State: "failed", Detail: "The call could not be scheduled."}))
	}
	return inv, nil
}

// callAgain places the next call now instead of on its scheduled date.
func (s *Service) callAgain(ctx context.Context, caseID string, ipHash []byte) (inv string, err error) {
	var detail string
	var followUp *time.Time
	err = s.Calls.Limited(ctx, func(tx pgx.Tx) error {
		var phone []byte
		err := tx.QueryRow(ctx, `SELECT phone_hash, detail, follow_up_at FROM recovery_cases
			WHERE id = $1 AND is_demo AND state = 'follow_up_scheduled' FOR UPDATE`, caseID).Scan(&phone, &detail, &followUp)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrState
		} else if err != nil {
			return err
		}
		if err := s.Calls.CheckLimits(ctx, tx, s.Limits, phone, ipHash); err != nil {
			return err
		}
		if inv, err = s.Calls.Reserve(ctx, tx, caseID, ipHash); err != nil {
			return err
		}
		// Leaving the state here is what stops a double click from calling twice.
		_, err = tx.Exec(ctx, `UPDATE recovery_cases SET state = 'queued', follow_up_at = NULL WHERE id = $1`, caseID)
		return err
	})
	if err != nil {
		return "", err
	}
	if err := s.signal(ctx, caseID, sigCallNow, inv); err != nil {
		return "", errors.Join(err,
			s.Calls.Close(ctx, inv, "failed", "The call could not be scheduled."),
			s.SetState(ctx, StateChange{caseID, "follow_up_scheduled", detail, followUp}))
	}
	return inv, nil
}

// decide stores a reviewer's choice. Repeating the same choice signals again,
// so a failed request can simply be retried.
func (s *Service) decide(ctx context.Context, caseID string, approve bool) error {
	status := "rejected"
	if approve {
		status = "approved"
	}
	tag, err := s.Calls.DB.Exec(ctx, `UPDATE review_tasks t SET status = $2, decided_at = COALESCE(decided_at, now())
		FROM recovery_cases c WHERE c.id = t.case_id AND c.id = $1 AND c.is_demo AND c.state = 'awaiting_review'
		AND t.status IN ('open', $2) AND t.created_at = (SELECT max(created_at) FROM review_tasks WHERE case_id = $1)`, caseID, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrState
	}
	return s.signal(ctx, caseID, sigReview, nil)
}

func (s *Service) Routes(mux *http.ServeMux, trustProxy bool) {
	// Demo cases only: the random case id is the key.
	withCase := func(fn func(http.ResponseWriter, *http.Request, string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			err := pgx.ErrNoRows
			if platform.IsUUID(id) {
				err = fn(w, r, id)
			}
			var limit calls.LimitError
			switch {
			case err == nil:
			case errors.Is(err, pgx.ErrNoRows):
				platform.Fail(w, http.StatusNotFound, "not_found", "This case does not exist or has expired.")
			case errors.Is(err, ErrState):
				platform.Fail(w, http.StatusConflict, "state", "This case has moved on. Refresh to see where it stands.")
			case errors.As(err, &limit):
				platform.Fail(w, http.StatusTooManyRequests, "limit", limit.Error())
			default:
				platform.Internal(w, r, err)
			}
		}
	}
	mux.HandleFunc("GET /api/cases/{id}", withCase(s.show))
	mux.HandleFunc("POST /api/cases/{id}/review", withCase(func(w http.ResponseWriter, r *http.Request, id string) error {
		var in struct {
			Approve bool `json:"approve"`
		}
		if !platform.ReadJSON(w, r, &in) {
			return nil
		}
		if err := s.decide(r.Context(), id, in.Approve); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}))
	mux.HandleFunc("POST /api/cases/{id}/calls", withCase(func(w http.ResponseWriter, r *http.Request, id string) error {
		inv, err := s.callAgain(r.Context(), id, s.Calls.Hash(platform.ClientIP(r, trustProxy)))
		if err != nil {
			return err
		}
		platform.WriteJSON(w, http.StatusCreated, map[string]string{"investigation_id": inv})
		return nil
	}))
	mux.HandleFunc("POST /hooks/rcm", s.webhook)
}

func (s *Service) show(w http.ResponseWriter, r *http.Request, id string) error {
	var out json.RawMessage
	err := s.Calls.DB.QueryRow(r.Context(), `SELECT jsonb_build_object(
		'id', c.id, 'state', c.state, 'detail', c.detail, 'follow_up_at', c.follow_up_at, 'hospital_claim_id', cl.external_id,
		'review', (SELECT jsonb_build_object('action', action, 'status', status) FROM review_tasks
			WHERE case_id = c.id ORDER BY created_at DESC LIMIT 1),
		'calls', (SELECT COALESCE(jsonb_agg(jsonb_build_object('id', id, 'attempt', attempt, 'status', status, 'at', created_at,
			'written_back', written_back_at IS NOT NULL) ORDER BY attempt), '[]') FROM investigations WHERE case_id = c.id),
		'timeline', (SELECT COALESCE(jsonb_agg(jsonb_build_object('state', state, 'detail', detail, 'at', created_at)
			ORDER BY id), '[]') FROM case_events WHERE case_id = c.id))
		FROM recovery_cases c JOIN claims cl ON cl.id = c.claim_id WHERE c.id = $1 AND c.is_demo`, id).Scan(&out)
	if err == nil {
		platform.WriteJSON(w, http.StatusOK, out)
	}
	return err
}

func (s *Service) webhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil || !rcmapi.Verify(s.Secret, r.Header.Get(rcmapi.SignatureHeader), body, time.Now()) {
		platform.Fail(w, http.StatusForbidden, "bad_signature", "Invalid signature.")
		return
	}
	var ev rcmapi.ClaimUpdated
	if json.Unmarshal(body, &ev) != nil || ev.EventID == "" || ev.Claim.ID == "" {
		platform.Fail(w, http.StatusUnprocessableEntity, "invalid", "The event is not valid.")
		return
	}
	caseID, err := s.applyClaim(r.Context(), ev)
	// Signal even for repeats: the first delivery may have failed right here.
	if err == nil && caseID != "" {
		if err = s.signal(r.Context(), caseID, sigClaimChanged, nil); errors.Is(err, ErrState) {
			err = nil
		}
	}
	if err != nil {
		platform.Internal(w, r, err) // the billing system will send it again
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) applyClaim(ctx context.Context, ev rcmapi.ClaimUpdated) (caseID string, err error) {
	err = pgx.BeginFunc(ctx, s.Calls.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO webhook_receipts (event_id) VALUES ($1) ON CONFLICT DO NOTHING`, ev.EventID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			if _, err := tx.Exec(ctx, `UPDATE claims SET paid_cents = $3, financial_status = $4, external_version = $2
				WHERE external_id = $1 AND external_version < $2`,
				ev.Claim.ID, ev.Claim.Version, ev.Claim.PaidCents, ev.Claim.Status); err != nil {
				return err
			}
		}
		err = tx.QueryRow(ctx, `SELECT r.id::text FROM recovery_cases r JOIN claims c ON c.id = r.claim_id
			WHERE c.external_id = $1`, ev.Claim.ID).Scan(&caseID)
		if errors.Is(err, pgx.ErrNoRows) {
			slog.InfoContext(ctx, "update for a claim without a case", "claim", ev.Claim.ID)
			return nil
		}
		return err
	})
	return
}
