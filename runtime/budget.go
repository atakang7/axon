package axon

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

// A run may have a wall-clock budget (AXON_TIME_BUDGET, in seconds). Models
// have no sense of time: without a clock they polish until they are killed
// and never report. With a budget, every tool result ends with the time used,
// and near the end the note tells the model to stop improving and report.
var (
	runStart   = time.Now()
	budgetOnce sync.Once
	budget     time.Duration
)

func timeBudget() time.Duration {
	budgetOnce.Do(func() {
		if n, err := strconv.Atoi(os.Getenv("AXON_TIME_BUDGET")); err == nil && n > 0 {
			budget = time.Duration(n) * time.Second
		}
	})
	return budget
}

// timeNote is appended to tool results; it is empty without a budget.
func timeNote() string {
	return timeNoteAt(time.Since(runStart), timeBudget())
}

func timeNoteAt(used, b time.Duration) string {
	if b <= 0 {
		return ""
	}
	u, t := int(used.Minutes()), int(b.Minutes())
	switch {
	default:
		return fmt.Sprintf("\n[time: %dm of %dm used]", u, t)
	}
}

// clockNote gives the agent live wall-clock and step awareness from step 2
// onward (injected into the latest message only, so prompt prefix cache stays
// warm). Combined with body/tool awareness, this lets the agent pace itself
// and converge instead of polishing blindly until timeout.
func (a *Agent) clockNote() string {
	if a.turnStep < 2 || a.turnStart.IsZero() {
		return ""
	}
	return clockNoteAt(time.Since(a.turnStart), a.turnStep, timeBudget())
}

func clockNoteAt(elapsed time.Duration, step int, b time.Duration) string {
	sec := int(elapsed.Seconds())
	if b > 0 {
		bsec := int(b.Seconds())
		switch {
		case elapsed >= b*85/100:
			return fmt.Sprintf("[clock: %ds / %ds | step %d — wrap up now: run one final check and report]", sec, bsec, step)
		case elapsed >= b*70/100:
			return fmt.Sprintf("[clock: %ds / %ds | step %d — converge now: skip optional polish, finish verification]", sec, bsec, step)
		default:
			return fmt.Sprintf("[clock: %ds / %ds | step %d]", sec, bsec, step)
		}
	}
	switch {
	case elapsed >= 12*time.Minute || step >= 45:
		return fmt.Sprintf("[clock: %ds elapsed | step %d — long run: write/finalize the deliverable now, verify every explicit requirement, and report]", sec, step)
	case elapsed >= 8*time.Minute || step >= 25:
		return fmt.Sprintf("[clock: %ds elapsed | step %d — converge: move from exploration to implementation and end-to-end verification]", sec, step)
	default:
		return fmt.Sprintf("[clock: %ds elapsed | step %d]", sec, step)
	}
}
