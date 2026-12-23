package recovery

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	sigCallClosed   = "call-closed"   // investigation id
	sigCallNow      = "call-now"      // investigation id, already reserved
	sigReview       = "review"        // a reviewer decided; the choice is in the database
	sigClaimChanged = "claim-changed" // the billing system updated the claim

	demoWindow    = 24 * time.Hour
	retryDelay    = 4 * time.Hour
	maxNoAnswer   = 3
	callAllowance = 5 * time.Minute // on top of the longest allowed call
)

type Input struct {
	CaseID          string
	InvestigationID string
	Demo            bool
	MaxCall         time.Duration
}

type Outcome struct {
	Status      string
	Reason      string
	NextAction  string
	HumanReview bool
}

func (o Outcome) live() bool { return o.Status == "dialing" || o.Status == "in_progress" }
func (o Outcome) reachedSomeone() bool {
	return o.Status == "completed" && o.NextAction != "retry_call"
}

type StateChange struct {
	CaseID     string
	State      string
	Detail     string
	FollowUpAt *time.Time
}

// followUpDelay is how long the insurer gets before bettr checks again.
func followUpDelay(action string) time.Duration {
	const day = 24 * time.Hour
	switch action {
	case "send_documents", "submit_corrected_claim":
		return 14 * day
	case "prepare_appeal":
		return 30 * day
	case "await_payment":
		return 7 * day
	default:
		return 3 * day
	}
}

// Recover drives one claim until it is paid, handed to a person or abandoned.
// It decides from stored facts only. Signals just tell it to look again.
func Recover(ctx workflow.Context, in Input) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 45 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: 5 * time.Minute},
	})
	f := flow{ctx: ctx, in: in, expires: workflow.Now(ctx).Add(demoWindow)}
	inv, missed := in.InvestigationID, 0
	for {
		out, err := f.call(inv)
		if err != nil {
			return err
		}
		var next time.Time
		detail := out.Reason
		if out.reachedSomeone() {
			missed = 0
			if err := f.do((*Activities).WriteBack, inv); err != nil {
				return err
			}
			if out.HumanReview {
				done, err := f.review(inv, out.NextAction)
				if err != nil || done {
					return err
				}
			}
			next = workflow.Now(ctx).Add(followUpDelay(out.NextAction))
			detail = "Waiting for the insurer. bettr will call back to check."
		} else {
			if missed++; missed >= maxNoAnswer {
				return f.set("failed", "Nobody could be reached after several calls.", nil)
			}
			if detail == "" {
				detail = "The call ended before anything was learned."
			}
			next = workflow.Now(ctx).Add(retryDelay)
		}
		if err := f.set("follow_up_scheduled", detail, &next); err != nil {
			return err
		}
		id, err := f.waitForNextCall(next)
		if err != nil || id == "" {
			return err
		}
		inv = id
	}
}

type flow struct {
	ctx     workflow.Context
	in      Input
	expires time.Time
}

func (f *flow) do(activity any, args ...any) error {
	return workflow.ExecuteActivity(f.ctx, activity, args...).Get(f.ctx, nil)
}

func (f *flow) set(state, detail string, followUp *time.Time) error {
	return f.do((*Activities).SetState, StateChange{f.in.CaseID, state, detail, followUp})
}

func (f *flow) call(inv string) (out Outcome, err error) {
	if err = f.set("calling", "", nil); err != nil {
		return
	}
	if err = f.do((*Activities).Dial, inv); err != nil {
		return
	}
	tctx, cancel := workflow.WithCancel(f.ctx)
	defer cancel()
	limit := workflow.NewTimer(tctx, f.in.MaxCall+callAllowance)
	for {
		if err = workflow.ExecuteActivity(f.ctx, (*Activities).Outcome, inv).Get(f.ctx, &out); err != nil || !out.live() {
			return
		}
		overdue := false
		workflow.NewSelector(f.ctx).
			AddReceive(workflow.GetSignalChannel(f.ctx, sigCallClosed), func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(f.ctx, nil)
			}).
			AddFuture(limit, func(workflow.Future) { overdue = true }).
			Select(f.ctx)
		if overdue {
			if err = f.do((*Activities).Abandon, inv); err != nil {
				return
			}
		}
	}
}

// settled closes the case if the billing system shows a posted payment.
func (f *flow) settled() (bool, error) {
	var detail string
	if err := workflow.ExecuteActivity(f.ctx, (*Activities).Payment, f.in.CaseID).Get(f.ctx, &detail); err != nil || detail == "" {
		return false, err
	}
	return true, f.set("resolved", detail, nil)
}

func (f *flow) review(inv, action string) (done bool, err error) {
	if err := f.do((*Activities).OpenReview, inv, action); err != nil {
		return false, err
	}
	if err := f.set("awaiting_review", "A hospital team member must decide on the next step.", nil); err != nil {
		return false, err
	}
	tctx, cancel := workflow.WithCancel(f.ctx)
	defer cancel()
	var expired workflow.Future
	if f.in.Demo {
		expired = workflow.NewTimer(tctx, f.expires.Sub(workflow.Now(f.ctx)))
	}
	for {
		if done, err := f.settled(); done || err != nil {
			return done, err
		}
		var status string
		if err := workflow.ExecuteActivity(f.ctx, (*Activities).ReviewStatus, inv).Get(f.ctx, &status); err != nil {
			return false, err
		}
		switch status {
		case "approved":
			return false, nil
		case "rejected":
			return true, f.set("escalated", "The suggested step was rejected. A person will take over.", nil)
		}
		timedOut := false
		s := workflow.NewSelector(f.ctx).
			AddReceive(workflow.GetSignalChannel(f.ctx, sigReview), func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(f.ctx, nil)
			}).
			AddReceive(workflow.GetSignalChannel(f.ctx, sigClaimChanged), func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(f.ctx, nil)
			})
		if expired != nil {
			s.AddFuture(expired, func(workflow.Future) { timedOut = true })
		}
		s.Select(f.ctx)
		if timedOut {
			return true, f.set("cancelled", "This demo session expired.", nil)
		}
	}
}

// waitForNextCall returns the call to place next, or "" once the case closed.
func (f *flow) waitForNextCall(due time.Time) (inv string, err error) {
	if f.in.Demo {
		due = f.expires // judges are only called again when they ask
	}
	tctx, cancel := workflow.WithCancel(f.ctx)
	defer cancel()
	timer := workflow.NewTimer(tctx, due.Sub(workflow.Now(f.ctx)))
	for {
		if done, err := f.settled(); done || err != nil {
			return "", err
		}
		timeUp := false
		workflow.NewSelector(f.ctx).
			AddReceive(workflow.GetSignalChannel(f.ctx, sigCallNow), func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(f.ctx, &inv)
			}).
			AddReceive(workflow.GetSignalChannel(f.ctx, sigClaimChanged), func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(f.ctx, nil)
			}).
			AddFuture(timer, func(workflow.Future) { timeUp = true }).
			Select(f.ctx)
		switch {
		case inv != "":
			return inv, nil
		case timeUp && f.in.Demo:
			return "", f.set("cancelled", "This demo session expired.", nil)
		case timeUp:
			err = workflow.ExecuteActivity(f.ctx, (*Activities).ReserveFollowUp, f.in.CaseID).Get(f.ctx, &inv)
			return inv, err
		}
	}
}
