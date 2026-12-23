package recovery

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
)

// world stands in for the database and the phone network.
type world struct {
	*testsuite.TestWorkflowEnvironment
	outcomes map[string]Outcome // by investigation
	reviews  map[string]string  // decisions by investigation
	paid     bool
	dialed   []string
	dialedAt []time.Time
	written  []string
	state    string
}

func newWorld(t *testing.T, outcomes map[string]Outcome) *world {
	var suite testsuite.WorkflowTestSuite
	w := &world{TestWorkflowEnvironment: suite.NewTestWorkflowEnvironment(), outcomes: outcomes, reviews: map[string]string{}}
	w.SetTestTimeout(20 * time.Second)
	var a *Activities
	w.RegisterActivity(a)
	w.OnActivity(a.SetState, mock.Anything, mock.Anything).Return(func(_ context.Context, c StateChange) error {
		w.state = c.State
		return nil
	})
	w.OnActivity(a.Dial, mock.Anything, mock.Anything).Return(func(_ context.Context, inv string) error {
		w.dialed, w.dialedAt = append(w.dialed, inv), append(w.dialedAt, w.Now())
		return nil
	})
	w.OnActivity(a.Outcome, mock.Anything, mock.Anything).Return(func(_ context.Context, inv string) (Outcome, error) {
		return w.outcomes[inv], nil
	}).Maybe()
	w.OnActivity(a.Abandon, mock.Anything, mock.Anything).Return(func(_ context.Context, inv string) error {
		w.outcomes[inv] = Outcome{Status: "failed"}
		return nil
	}).Maybe()
	w.OnActivity(a.WriteBack, mock.Anything, mock.Anything).Return(func(_ context.Context, inv string) error {
		w.written = append(w.written, inv)
		return nil
	}).Maybe()
	w.OnActivity(a.OpenReview, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	w.OnActivity(a.ReviewStatus, mock.Anything, mock.Anything).Return(func(_ context.Context, inv string) (string, error) {
		if s := w.reviews[inv]; s != "" {
			return s, nil
		}
		return "open", nil
	}).Maybe()
	w.OnActivity(a.Payment, mock.Anything, mock.Anything).Return(func(context.Context, string) (string, error) {
		if w.paid {
			return "paid", nil
		}
		return "", nil
	}).Maybe()
	next := 1
	w.OnActivity(a.ReserveFollowUp, mock.Anything, mock.Anything).Return(func(context.Context, string) (string, error) {
		next++
		return "call-" + string(rune('0'+next)), nil
	}).Maybe()
	return w
}

func (w *world) at(d time.Duration, fn func()) { w.RegisterDelayedCallback(fn, d) }

func (w *world) run(t *testing.T, demo bool, state string, dialed int) {
	t.Helper()
	w.ExecuteWorkflow(Recover, Input{CaseID: "c", InvestigationID: "call-1", Demo: demo, MaxCall: 8 * time.Minute})
	if err := w.GetWorkflowError(); !w.IsWorkflowCompleted() || err != nil {
		t.Fatalf("not completed: %v", err)
	}
	if w.state != state || len(w.dialed) != dialed {
		t.Fatalf("state %s after calls %v, want %s after %d", w.state, w.dialed, state, dialed)
	}
}

var (
	needsDocs = Outcome{Status: "completed", NextAction: "send_documents", HumanReview: true}
	paying    = Outcome{Status: "completed", NextAction: "await_payment"}
)

func TestApprovedClaimIsFollowedUpUntilPaid(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": needsDocs, "call-2": paying})
	w.at(time.Hour, func() {
		w.reviews["call-1"] = "approved"
		w.SignalWorkflow(sigReview, nil)
	})
	w.at(15*24*time.Hour, func() { // after the second call
		w.paid = true
		w.SignalWorkflow(sigClaimChanged, nil)
	})
	w.run(t, false, "resolved", 2)
	if gap := w.dialedAt[1].Sub(w.dialedAt[0]); gap < 14*24*time.Hour || gap > 15*24*time.Hour {
		t.Errorf("followed up after %v", gap)
	}
	if len(w.written) != 2 {
		t.Errorf("wrote back %v", w.written)
	}
}

func TestRejectionStopsCalling(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": needsDocs})
	w.at(time.Hour, func() {
		w.reviews["call-1"] = "rejected"
		w.SignalWorkflow(sigReview, nil)
	})
	w.run(t, false, "escalated", 1)
}

func TestDoubleClickedApprovalDoesNotApproveTheNextStep(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": needsDocs, "call-2": needsDocs})
	w.at(time.Hour, func() {
		w.reviews["call-1"] = "approved"
		w.SignalWorkflow(sigReview, nil)
		w.SignalWorkflow(sigReview, nil)
	})
	w.at(2*time.Hour, func() { w.SignalWorkflow(sigCallNow, "call-2") })
	w.at(3*time.Hour, func() {
		if w.state != "awaiting_review" {
			t.Errorf("second step was %s", w.state)
		}
	})
	w.run(t, true, "cancelled", 2) // the demo window ends undecided
}

func TestUpdateWithoutPaymentDoesNotCloseTheCase(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": paying})
	w.at(time.Hour, func() { w.SignalWorkflow(sigClaimChanged, nil) })
	w.at(2*time.Hour, func() {
		if w.state != "follow_up_scheduled" {
			t.Errorf("state %s", w.state)
		}
	})
	w.run(t, true, "cancelled", 1)
}

func TestGivesUpAfterThreeMissedCalls(t *testing.T) {
	missed := Outcome{Status: "no_answer"}
	w := newWorld(t, map[string]Outcome{"call-1": missed, "call-2": missed, "call-3": missed})
	w.run(t, false, "failed", 3)
	if len(w.written) != 0 {
		t.Errorf("wrote back %v", w.written)
	}
}

func TestSilentCallIsAbandoned(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": {Status: "in_progress"}})
	w.run(t, true, "cancelled", 1)
}

func TestDemoNeverCallsOnItsOwn(t *testing.T) {
	w := newWorld(t, map[string]Outcome{"call-1": {Status: "no_answer"}})
	w.run(t, true, "cancelled", 1)
}
