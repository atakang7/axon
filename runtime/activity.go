package axon

import "sync"

// Activity is what an agent is doing right now, for whoever shows it outside
// this process. The runtime reports it and does not know who listens.
type Activity struct {
	SessionID string
	Title     string // the session's title
	Dir       string
	Name      string // the configured agent name
	Model     string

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
	})
}

// stepActivity reports the start or the end of a Step that was asked input.
func (a *Agent) stepActivity(busy bool, input string) {
	a.reportActivity(func(now *Activity) { now.Busy, now.LastInput = busy, input })
}

// usageActivity reports new usage totals, from any goroutine.
func (a *Agent) usageActivity() { a.reportActivity(func(*Activity) {}) }

func (a *Agent) endActivity() { a.reportActivity(func(now *Activity) { now.Ended = true }) }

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
