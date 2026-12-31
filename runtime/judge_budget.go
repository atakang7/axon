package axon

import "github.com/atakang7/axon/v2/runtime/playbook"

// Judge budgets. Baseline 2026-12-09 (scripts/eval, 17 runs): brother and
// council took 57% of active time at 100-200s a call, and extra rounds after
// the bar was locked rarely changed the outcome. Visual work keeps the old
// room because pixels can only be judged by them.
func (a crew) visualRun() bool {
	if a.session == nil {
		return false
	}
	changed, _ := a.reviews().visualChange(a.settings.Review.Contract)
	return changed
}

func (a crew) councilBudget() int {
	if a.visualRun() {
		return playbook.VisualCouncilBudget
	}
	return playbook.CouncilBudget
}

func (a crew) brotherBudget() int {
	if a.visualRun() || a.settings.Review.Contract != "" {
		return playbook.VisualBrotherBudget
	}
	return playbook.BrotherBudget
}

// judgeCount counts answered calls to a judge tool in this run.
func (a crew) judgeCount(is func(string) bool) int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	uses := toolUses(a.session)
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role == "tool" && !m.ToolFailed && is(uses[m.ToolCallID].name) && !councilUnanswered(m) {
			n++
		}
	}
	return n
}

// councilCount counts prior successful council tool calls (visual or code) in this run.
func (a crew) councilCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	uses := toolUses(a.session)
	n := 0
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		if u := uses[m.ToolCallID]; isCouncilTool(u.name) && !councilUnanswered(m) {
			n++
		}
	}
	return n
}
