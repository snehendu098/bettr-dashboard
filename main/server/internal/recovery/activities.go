package recovery

import (
	"context"
	"encoding/json"
	"errors"

	"bettr-dashboard/internal/calls"
	"bettr-dashboard/internal/rcmapi"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// Activities may run more than once, so each is safe to repeat.
type Activities struct {
	Calls  *calls.Store
	Phone  calls.Telephony
	RCM    *rcmapi.Client
	Limits calls.Limits
}

var closedStates = map[string]bool{"resolved": true, "escalated": true, "failed": true, "cancelled": true}

func (a *Activities) SetState(ctx context.Context, c StateChange) error {
	return pgx.BeginFunc(ctx, a.Calls.DB, func(tx pgx.Tx) error {
		// A closed case no longer needs the phone number.
		tag, err := tx.Exec(ctx, `UPDATE recovery_cases SET state = $2, detail = $3, follow_up_at = $4,
			phone_enc = CASE WHEN $5 THEN NULL ELSE phone_enc END, closed_at = CASE WHEN $5 THEN now() END
			WHERE id = $1 AND (state, detail, follow_up_at) IS DISTINCT FROM ($2, $3, $4::timestamptz)`,
			c.CaseID, c.State, c.Detail, c.FollowUpAt, closedStates[c.State])
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return addEvent(ctx, tx, c.CaseID, c.State, c.Detail)
	})
}

func addEvent(ctx context.Context, tx pgx.Tx, caseID, state, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO case_events (case_id, state, detail) VALUES ($1,$2,$3)`, caseID, state, detail)
	return err
}

func (a *Activities) Dial(ctx context.Context, inv string) error {
	return a.Calls.Dial(ctx, a.Phone, inv)
}

func (a *Activities) Abandon(ctx context.Context, inv string) error {
	return a.Calls.Close(ctx, inv, "failed", "The call stopped responding.")
}

func (a *Activities) Outcome(ctx context.Context, inv string) (o Outcome, err error) {
	err = a.Calls.DB.QueryRow(ctx, `SELECT status, COALESCE(error, ''), COALESCE(result->>'next_action', ''),
		COALESCE((result->>'human_review')::boolean, false) FROM investigations WHERE id = $1`, inv).
		Scan(&o.Status, &o.Reason, &o.NextAction, &o.HumanReview)
	return
}

func (a *Activities) WriteBack(ctx context.Context, inv string) error {
	var external *string
	var result json.RawMessage
	var done bool
	err := a.Calls.DB.QueryRow(ctx, `SELECT c.external_id, i.result, i.written_back_at IS NOT NULL
		FROM investigations i JOIN claims c ON c.id = i.claim_id WHERE i.id = $1`, inv).Scan(&external, &result, &done)
	if err != nil || done {
		return err
	}
	if external == nil {
		return errors.New("claim has no billing system id")
	}
	if err := a.RCM.WriteBack(ctx, *external, inv, result); err != nil {
		return err
	}
	_, err = a.Calls.DB.Exec(ctx, `UPDATE investigations SET written_back_at = now() WHERE id = $1`, inv)
	return err
}

func (a *Activities) OpenReview(ctx context.Context, inv, action string) error {
	_, err := a.Calls.DB.Exec(ctx, `INSERT INTO review_tasks (case_id, investigation_id, action)
		SELECT case_id, id, $2 FROM investigations WHERE id = $1 ON CONFLICT (investigation_id) DO NOTHING`, inv, action)
	return err
}

func (a *Activities) ReviewStatus(ctx context.Context, inv string) (status string, err error) {
	err = a.Calls.DB.QueryRow(ctx, `SELECT status FROM review_tasks WHERE investigation_id = $1`, inv).Scan(&status)
	return
}

// Payment describes a verified payment, or returns "" if there is none.
func (a *Activities) Payment(ctx context.Context, caseID string) (string, error) {
	var status string
	var paid int64
	err := a.Calls.DB.QueryRow(ctx, `SELECT c.financial_status, c.paid_cents FROM recovery_cases r
		JOIN claims c ON c.id = r.claim_id WHERE r.id = $1`, caseID).Scan(&status, &paid)
	if err != nil || status != "paid" {
		return "", err
	}
	return message.NewPrinter(language.AmericanEnglish).
		Sprintf("The hospital's billing system posted the payment. Total paid: $%.2f.", float64(paid)/100), nil
}

// ReserveFollowUp books a scheduled call. When the lines are full it fails,
// and Temporal tries again later.
func (a *Activities) ReserveFollowUp(ctx context.Context, caseID string) (inv string, err error) {
	err = a.Calls.Limited(ctx, func(tx pgx.Tx) error {
		// A repeat after a lost reply must return the call already booked.
		err := tx.QueryRow(ctx, `SELECT id::text FROM investigations WHERE case_id = $1 AND status = 'dialing'`, caseID).Scan(&inv)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var phone []byte
		if err := tx.QueryRow(ctx, `SELECT phone_hash FROM recovery_cases WHERE id = $1`, caseID).Scan(&phone); err != nil {
			return err
		}
		ip := a.Calls.Hash("scheduler")
		if err := a.Calls.CheckLimits(ctx, tx, a.Limits, phone, ip); err != nil {
			return err
		}
		inv, err = a.Calls.Reserve(ctx, tx, caseID, ip)
		return err
	})
	return
}
