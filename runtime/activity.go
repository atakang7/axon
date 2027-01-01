package axon

import (
	"sync"
	"time"
)

// Activity is what an agent is doing right now, for whoever shows it outside
// this process. The runtime reports it and does not know who listens.
type Activity struct {
	SessionID string
	Title     string // the session's title
	Dir       string
	Name      string // the configured agent name
	Model     string

	// Lifecycle state and active step (no prompt text, tool output, or secrets).
	State         string    // starting, working, needs_you, idle, done, failed
	Step          string    // active model call ("model") or tool name
	StepStartedAt time.Time // when Step began
	QuestionID    string    // set when State == "needs_you"
	Question      string    // short scrubbed question text
	Reason        string    // one-line reason when State == "failed"
	TraceID       string    // active trace id

	Busy      bool   // a Step is running
	LastInput string // what the last Step was asked

	Turn, Requests                 int
	PromptTokens, CompletionTokens int
	Cost                           float64

	// Ended marks the last report: the agent was reset or closed.
	Ended bool
}

// activityState is the last report. It is a copy with its own lock, because
// explorers and reviewers add usage from their own goroutines while the
// session belongs to the one that runs Step.
type activityState struct {
	mu   sync.Mutex
	last Activity
}

// noteActivity reports the session as it is now. It is called only where
// nothing else is changing the session: by the goroutine that runs Step, or
// between Steps.
func (a *Agent) noteActivity() {
	s := a.session
	id, title, dir, turn := s.ID, s.Title, s.Dir(), s.Turn
	model := modelName(a.model)
	a.reportActivity(func(now *Activity) {
		now.SessionID, now.Title, now.Dir, now.Turn = id, title, dir, turn
		now.Name, now.Model = a.settings.Name, model
		if now.State == "" {
			now.State = "idle"
		}
	})
}

// stepActivity reports the start or the end of a Step that was asked input.
func (a *Agent) stepActivity(busy bool, input string) {
	a.reportActivity(func(now *Activity) {
		now.Busy, now.LastInput = busy, input
		if busy {
			now.State = "working"
			now.Reason = ""
		} else if !now.Ended && now.State != "failed" {
			now.State = "idle"
			now.Step = ""
			now.StepStartedAt = time.Time{}
		}
	})
}

// beginStep reports that a specific step (model call or tool) started now.
func (a *Agent) beginStep(step string) {
	a.reportActivity(func(now *Activity) {
		now.State = "working"
		now.Step = step
		now.StepStartedAt = time.Now().UTC()
		now.Reason = ""
	})
}

// endStep clears the currently running step while keeping the turn active.
func (a *Agent) endStep() {
	a.reportActivity(func(now *Activity) {
		now.Step = ""
		now.StepStartedAt = time.Time{}
	})
}

// setTraceActivity records the active trace id on the agent's activity.
func (a *Agent) setTraceActivity(traceID string) {
	if traceID == "" {
		return
	}
	a.reportActivity(func(now *Activity) { now.TraceID = traceID })
}

// failActivity marks the agent as failed with a one-line error reason.
func (a *Agent) failActivity(err error) {
	if err == nil {
		return
	}
	a.reportActivity(func(now *Activity) {
		now.State = "failed"
		now.Step = ""
		now.StepStartedAt = time.Time{}
		now.Reason = err.Error()
	})
}

// usageActivity reports new usage totals, from any goroutine.
func (a *Agent) usageActivity() { a.reportActivity(func(*Activity) {}) }

func (a *Agent) endActivity() {
	a.reportActivity(func(now *Activity) {
		now.Ended = true
		now.Busy = false
		now.State = "done"
		now.Step = ""
		now.StepStartedAt = time.Time{}
	})
}

func (a *Agent) reportActivity(change func(*Activity)) {
	if a.onActivity == nil {
		return
	}
	a.activity.mu.Lock()
	defer a.activity.mu.Unlock()
	now := &a.activity.last
	change(now)
	a.usageMu.Lock()
	s := a.session
	now.Requests, now.PromptTokens, now.CompletionTokens, now.Cost = s.Requests, s.PromptTokens, s.CompletionTokens, s.Cost
	a.usageMu.Unlock()
	a.onActivity(*now)
}
