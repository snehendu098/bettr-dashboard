package agentapi

import (
	"context"
	"encoding/json"

	"bettr-dashboard/internal/calls"
)

type toolFunc func(ctx context.Context, s *calls.Store, id string, args map[string]string) (any, error)

var tools = map[string]toolFunc{
	"get_claim_details": lookup(`SELECT jsonb_build_object(
		'claim_number', c.claim_number, 'service_date', c.service_date, 'submitted_on', c.submitted_on,
		'procedure', c.procedure_summary, 'billed_usd', to_char(c.billed_cents / 100.0, 'FM999999990.00'),
		'paid_usd', to_char(c.paid_cents / 100.0, 'FM999999990.00'), 'status_on_our_side', c.financial_status)`),
	"get_patient_verification_details": lookup(`SELECT jsonb_build_object(
		'patient_name', c.patient_name, 'date_of_birth', c.patient_dob, 'member_id', c.member_id)`),
	"get_provider_details": lookup(`SELECT jsonb_build_object(
		'name', o.name, 'npi', o.npi, 'tax_id', o.tin, 'callback_phone', o.callback_phone)`),
	"search_supporting_documents": lookup(`SELECT jsonb_build_object('documents_on_file', c.documents)`),
	"record_finding": func(ctx context.Context, s *calls.Store, id string, a map[string]string) (any, error) {
		f, note, err := s.Record(ctx, id, calls.Finding{
			Field: a["field"], Value: a["value"], Certainty: a["certainty"], Evidence: a["evidence"],
		})
		return map[string]string{"saved_as": f.Certainty, "note": note}, err
	},
	"request_human_review": func(ctx context.Context, s *calls.Store, id string, a map[string]string) (any, error) {
		if a["reason"] == "" {
			return nil, calls.ErrInvalid
		}
		err := s.Append(ctx, id, []calls.Event{calls.NewEvent("review_requested", map[string]string{"reason": a["reason"]})})
		return map[string]string{"status": "A hospital team member will follow up."}, err
	},
}

func lookup(sel string) toolFunc {
	q := sel + ` FROM investigations i JOIN claims c ON c.id = i.claim_id JOIN orgs o ON o.id = i.org_id WHERE i.id = $1`
	return func(ctx context.Context, s *calls.Store, id string, _ map[string]string) (any, error) {
		var out json.RawMessage
		err := s.DB.QueryRow(ctx, q, id).Scan(&out)
		return out, err
	}
}
