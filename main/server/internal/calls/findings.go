package calls

import (
	"slices"
	"strings"
	"unicode"
)

const (
	Confirmed = "confirmed"
	Uncertain = "uncertain"
)

// Fields lists every fact an investigation may record.
var Fields = []string{
	"claim_status", "denial_reason", "denial_code", "required_document",
	"submission_method", "deadline", "reference_number", "representative_name",
	"expected_processing_time", "payment_info", "correction_needed", "next_step",
}

type Finding struct {
	Field     string `json:"field"`
	Value     string `json:"value"`
	Certainty string `json:"certainty"`
	Evidence  string `json:"evidence"`
}

type Line struct {
	Role string `json:"role"` // caller or agent
	Text string `json:"text"`
}

func (f Finding) valid() bool {
	return slices.Contains(Fields, f.Field) &&
		len(strings.TrimSpace(f.Value)) > 0 && len(f.Value) <= 1000 && len(f.Evidence) <= 2000 &&
		(f.Certainty == Confirmed || f.Certainty == Uncertain)
}

// slot lets required_document hold several values while other fields hold one.
func (f Finding) slot() string {
	if f.Field == "required_document" {
		return normalize(f.Value)
	}
	return ""
}

func normalize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Check downgrades a finding the transcript does not support, so the model
// cannot mark an invented fact as confirmed. It returns advice for the agent.
func Check(f Finding, transcript []Line) (Finding, string) {
	if f.Certainty != Confirmed {
		return f, ""
	}
	var caller, agent strings.Builder
	for _, l := range transcript {
		b := &agent
		if l.Role == "caller" {
			b = &caller
		}
		b.WriteString(normalize(l.Text))
		b.WriteByte('|') // stops matches spanning two utterances
	}
	ev := normalize(f.Evidence)
	if ev == "" || !strings.Contains(caller.String(), ev) {
		f.Certainty = Uncertain
		return f, "Saved as uncertain: evidence must be an exact quote from the representative. Ask them to confirm."
	}
	if f.Field == "reference_number" || f.Field == "denial_code" {
		v := normalize(f.Value)
		if !strings.Contains(caller.String(), v) && !strings.Contains(agent.String(), v) {
			f.Certainty = Uncertain
			return f, "Saved as uncertain: read the value back character by character and ask the representative to confirm it."
		}
	}
	return f, ""
}

// Decide picks the recovery step from recorded facts. No model is involved.
// Unproven facts ask for a person but never choose the step.
func Decide(fs []Finding, reviewRequested bool) (action string, review bool) {
	has := map[string]bool{}
	review = reviewRequested
	for _, f := range fs {
		if f.Certainty == Uncertain {
			review = true
			continue
		}
		has[f.Field] = true
	}
	switch {
	case len(fs) == 0:
		return "retry_call", review
	case has["correction_needed"]:
		return "submit_corrected_claim", true
	case has["required_document"]:
		return "send_documents", true
	case has["denial_reason"]:
		return "prepare_appeal", true
	case has["payment_info"], has["expected_processing_time"]:
		return "await_payment", review
	default:
		return "manual_review", true
	}
}
