package calls

import "testing"

func TestCheck(t *testing.T) {
	talk := []Line{
		{"caller", "It was denied, we never got the operative report."},
		{"caller", "Reference is R F four four two."},
		{"agent", "Let me read that back: RF-442. Is that right?"},
		{"caller", "Yes, that's correct."},
	}
	cases := []struct {
		name string
		f    Finding
		want string
	}{
		{"quoted", Finding{"denial_reason", "Missing operative report", Confirmed, "we never got the operative report"}, Confirmed},
		{"invented quote", Finding{"deadline", "Jan 30", Confirmed, "you have until January 30"}, Uncertain},
		{"empty quote", Finding{"deadline", "Jan 30", Confirmed, ""}, Uncertain},
		{"agent words are not evidence", Finding{"next_step", "x", Confirmed, "let me read that back"}, Uncertain},
		{"read back", Finding{"reference_number", "RF442", Confirmed, "Yes, that's correct"}, Confirmed},
		{"wrong number", Finding{"reference_number", "RF999", Confirmed, "Yes, that's correct"}, Uncertain},
		{"quote across turns", Finding{"next_step", "x", Confirmed, "report reference is"}, Uncertain},
		{"stays uncertain", Finding{"denial_reason", "x", Uncertain, "we never got the operative report"}, Uncertain},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, note := Check(c.f, talk)
			if got.Certainty != c.want {
				t.Fatalf("got %s, want %s", got.Certainty, c.want)
			}
			if (note != "") != (c.f.Certainty != got.Certainty) {
				t.Fatalf("unexpected note %q", note)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	ok := func(field string) Finding { return Finding{field, "v", Confirmed, "e"} }
	cases := []struct {
		name   string
		fs     []Finding
		asked  bool
		action string
		review bool
	}{
		{"nothing learned", nil, false, "retry_call", false},
		{"documents beat appeal", []Finding{ok("denial_reason"), ok("required_document")}, false, "send_documents", true},
		{"correction first", []Finding{ok("required_document"), ok("correction_needed")}, false, "submit_corrected_claim", true},
		{"payment pending", []Finding{ok("payment_info")}, false, "await_payment", false},
		{"uncertain fact picks nothing", []Finding{{"denial_reason", "v", Uncertain, ""}}, false, "manual_review", true},
		{"uncertain fact adds review", []Finding{ok("payment_info"), {"deadline", "v", Uncertain, ""}}, false, "await_payment", true},
		{"agent asked for review", []Finding{ok("payment_info")}, true, "await_payment", true},
		{"only a status", []Finding{ok("claim_status")}, false, "manual_review", true},
	}
	for _, c := range cases {
		if a, r := Decide(c.fs, c.asked); a != c.action || r != c.review {
			t.Errorf("%s: got %s/%v", c.name, a, r)
		}
	}
}
