package axon

import (
	"context"
	"fmt"
)

// HardContextLimit is the main agent's default input budget in estimated
// tokens, including tool schemas. Estimates come from the calibrated meter in
// token_meter.go, not from a fixed bytes-per-token guess.
//
// It is only the default: model.context_limit sets the real one, and 0 there
// removes the ceiling entirely. See ModelConfig.Limit.
const HardContextLimit = DefaultContextLimit

// budgetTargetFraction and budgetLowWaterFraction divide the configured limit
// into the two marks one clearing pass obeys: it starts above the limit and
// stops at low water, and folding continues down to the target.
//
// The fractions are kept, not the sizes, so that a user who changes
// context_limit gets a pass that behaves like the default one: 90% and 50% of
// 1M are what axon has always used.
const (
	budgetTargetFraction   = 9 // over 10
	budgetLowWaterFraction = 1 // over 2
)

// contextTarget is where folding stops for a given limit.
func contextTarget(hard int) int { return hard * budgetTargetFraction / 10 }

// contextLowWater is where clearing stops for a given limit. Clearing far
// below the limit makes it rare: each pass rewrites the middle of the context
// and costs the prompt cache once.
func contextLowWater(hard int) int { return hard * budgetLowWaterFraction / 2 }

// minClearBytes is the smallest result worth clearing: its one-line stub is
// about 150 bytes.
const minClearBytes = 400

// PrunerInputLimit bounds a checkpoint request. It is above the default limit
// because a checkpoint is asked for precisely when the context is large: it
// must see all of it to choose.
const PrunerInputLimit = DefaultContextLimit * 6 / 5

// RequestInputBudget estimates req's input tokens with the meter's
// cross-model ratio. This is a local admission estimate, not billable usage.
func RequestInputBudget(req Request) (int, error) {
	return requestInputTokens(req, "")
}

func requestInputTokens(req Request, model string) (int, error) {
	n, err := requestPayloadBytes(req)
	if err != nil {
		return 0, err
	}
	return meter.tokens(model, n), nil
}

// requestLimit is the ceiling one request is held to: its own InputLimit when
// the caller set one — a checkpoint, which must see everything — and otherwise
// the configured model.context_limit.
func requestLimit(req Request, limit ModelLimit) ModelLimit {
	if req.InputLimit > 0 {
		return ModelLimit{Tokens: req.InputLimit}
	}
	return limit
}

// checkRequestBudget refuses a request too large to send. An unlimited limit
// still measures nothing: the estimate costs a render of the whole view and
// there is no decision to make with it.
func checkRequestBudget(req Request, model string, limit ModelLimit) error {
	limit = requestLimit(req, limit)
	if limit.Unlimited {
		return nil
	}
	n, err := requestInputTokens(req, model)
	if err != nil {
		return err
	}
	if n > limit.Resolved() {
		return fmt.Errorf("estimated input %d tokens exceeds %d; compact before sending", n, limit.Resolved())
	}
	return nil
}

// minFoldBatch folds finished runs two at a time under the keep-runs policy,
// so the provider's cached prefix changes every other run, not every run.
const minFoldBatch = 2

// ensureContextBudget keeps the next request under the configured
// model.context_limit. Below it nothing changes, so the cached prefix grows
// untouched — and with the limit off (context_limit: 0) nothing ever changes.
// Above it, old tool results are cleared in place, stale copies first and then
// the oldest, down to the low-water mark; the user's words, the model's
// replies and every call stay. Folding whole finished requests is the last
// resort. See WORKING_CONTEXT.md.
func (a *Agent) ensureContextBudget(ctx context.Context, tools []Tool) error {
	limit := a.limit()
	if limit.Unlimited {
		return nil
	}
	hard := limit.Resolved()
	model := modelName(a.model)
	estimate := func() (int, error) {
		return requestInputTokens(Request{Messages: a.session.ContextMessages(a.settings.Pruner.ContextWindow()), Tools: toolSpecs(tools)}, model)
	}
	n, err := estimate()
	if err != nil {
		return err
	}
	if n <= hard {
		return nil
	}
	a.emit(ctx, Event{Kind: KindInfo, Text: fmt.Sprintf("input budget: ~%d of %d tokens; clearing old tool results", n, hard)})
	before := n
	if a.clearOldResults(n, contextLowWater(hard)) > 0 {
		if n, err = estimate(); err != nil {
			return err
		}
	}
	// Fold as many of the oldest finished requests as the gap needs, then
	// measure once: measuring renders the whole view.
	for target := contextTarget(hard); n > target; {
		gap, folded := n-target, false
		for _, r := range closedRuns(a.session) {
			if gap <= 0 {
				break
			}
			if a.session.foldRun(r) {
				folded = true
				gap -= contextTokens(runBytes(a.session, r))
			}
		}
		if !folded && !a.foldOldestStep() {
			break
		}
		if n, err = estimate(); err != nil {
			return err
		}
	}
	a.persistContext(ctx, before, n)
	if n <= hard {
		return nil
	}
	return fmt.Errorf("the current request alone is ~%d tokens, above the %d input budget, with old results cleared and every finished request folded", n, hard)
}

// limit is the request budget this agent's settings ask for, resolved once per
// call. An agent built by New has defaults applied already; one built by hand
// in a test may not, and ModelConfig.Limit answers for both.
func (a *Agent) limit() ModelLimit {
	return a.settings.Model.Limit()
}

// clearOldResults clears tool results until the context is about lowWater:
// copies made stale by a later read or edit of the same file first, then the
// oldest. A cleared write also loses its body in the call (the file on disk
// has it), which is most of what writing a new file costs. The newest tailKeep
// messages, small results and unresolved failures stay. It returns how many it
// cleared.
func (a *Agent) clearOldResults(tokens, lowWater int) int {
	s := a.session
	uses := toolUses(s)
	callBytes := map[string]int{} // what clearing takes out of each call
	for _, m := range s.Messages {
		for _, tc := range m.ToolCalls {
			callBytes[tc.ID] = len(tc.Function.Arguments) - len(stubCallArgs(tc).Function.Arguments)
		}
	}
	stale := staleResults(s) // already one line in the view: clearing gains nothing
	weight := func(m Msg) int { return len(m.Content) + callBytes[m.ToolCallID] }
	failures := unresolvedToolFailures(s)
	end := len(s.Messages) - tailKeep
	superseded := map[int]bool{}
	last := map[string]int{} // path -> index of the newest read of it
	for i, m := range s.Messages {
		if m.Role != "tool" {
			continue
		}
		u := uses[m.ToolCallID]
		for _, p := range writePaths(u) {
			if j, ok := last[p]; ok {
				superseded[j] = true
			}
		}
		for _, p := range readPaths(u) {
			if j, ok := last[p]; ok {
				superseded[j] = true
			}
			last[p] = i
		}
	}
	var order []int
	for pass := 0; pass < 2; pass++ {
		for i := 0; i < end; i++ {
			m := s.Messages[i]
			if m.Role != "tool" || m.ID == "" || m.Parked || stale[i] != "" || failures[m.ID] || weight(m) < minClearBytes || superseded[i] != (pass == 0) {
				continue
			}
			order = append(order, i)
		}
	}
	cleared := 0
	for _, i := range order {
		if tokens <= lowWater {
			break
		}
		m := s.Messages[i]
		if s.Park(m.ID, "", "cleared: context over the input budget") == nil {
			cleared++
			tokens -= contextTokens(weight(m))
		}
	}
	return cleared
}

// foldOldestRun folds the oldest finished run that is still shown in full.
func (a *Agent) foldOldestRun() bool {
	for _, r := range closedRuns(a.session) {
		if a.session.foldRun(r) {
			return true
		}
	}
	return false
}

func runBytes(s *Session, r run) int {
	n := 0
	for _, m := range s.Messages[r.start:r.end] {
		n += len(m.Content)
		for _, tc := range m.ToolCalls {
			n += len(tc.Function.Arguments)
		}
	}
	return n
}

func (a *Agent) persistContext(ctx context.Context, before, after int) {
	if err := saveSessionAtomic(a.session); err != nil {
		a.emit(ctx, Event{Kind: KindError, Err: err, Text: "session not persisted"})
	}
	a.emit(ctx, Event{Kind: KindPruneEnd, Prune: &PruneInfo{Before: before, After: after}})
}

// foldOldestStep folds the oldest finished step of the open run, the newest
// finished one included; used only under budget pressure.
func (a *Agent) foldOldestStep() bool {
	for _, st := range openRunSteps(a.session, toolUses(a.session)) {
		if a.session.foldStep(st) {
			return true
		}
	}
	return false
}

func stepBytes(s *Session, st step) int {
	return runBytes(s, run{start: st.start, end: st.end})
}
