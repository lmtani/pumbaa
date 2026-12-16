package workflow

import "time"

// RunClock decides when an execution that recorded no end is taken to have
// ended. Whatever draws or measures a run over time goes through it (the
// timeline, the dependency graph), so they agree.
type RunClock struct {
	// Now anchors what is still running.
	Now time.Time
	// Live says the workflow is still going.
	Live bool
	// Finished is when the workflow ended: zero while it is live, or when the
	// server recorded no end for it.
	Finished time.Time
}

// Clock returns the clock of this run as seen at now.
func (w *Workflow) Clock(now time.Time) RunClock {
	return RunClock{Now: now, Live: w.End.IsZero() && !w.IsTerminal(), Finished: w.End}
}

// EndOf is when a call ended. One with no end is taken up to now only while
// it is running in a workflow that is still going, the rule the cost follows
// (windowHours). Any other one (aborted, failed, or left Running by a workflow
// that is over) stops where the workflow did: taken up to now, a call aborted
// in a one-hour run would have run for as long as ago the run was.
func (c RunClock) EndOf(call *Call) time.Time {
	if !call.End.IsZero() && !call.End.Before(call.Start) {
		return call.End
	}
	if c.Live && call.Status == StatusRunning {
		return c.Now
	}
	if c.Finished.After(call.Start) {
		return c.Finished
	}
	return call.Start
}
