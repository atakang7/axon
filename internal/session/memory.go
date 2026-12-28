package session

import (
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/model"
)

// -----------------------------------------------------------------------------
// Active message stream
// -----------------------------------------------------------------------------

// ContextMessages builds the slice of Msg sent to the model on the next call.
//
// GOLDEN RULE: Session.Messages is an immutable historical log. We never
// mutate stored Msgs to reflect park/forget state. Instead, we DERIVE the
// LLM-visible context here at emission time:
//
//   - active block, inside the window  → emit Content as-is.
//   - parked block                     → emit a breadcrumb from park fields.
//   - active block, outside the window → emit a breadcrumb too, but this is
//     a live view, not a decision: nothing is mutated, so a block that ages
//     out this call is back to full content the moment it re-enters the
//     window (e.g. the curator parks enough that the window recedes).
//
// windowBlocks is the free, no-model-call first line of defense: only the
// windowBlocks most recent active blocks are ever shown in full. Everything
// older is collapsed by default. The curator (Pruner.Prune) is the second,
// paid line of defense — it only ever needs to reason about what's already
// outside the window, since the window has already handled recency for
// free. windowBlocks <= 0 disables windowing (every active block shown).
//
// Internal bookkeeping (ID, park metadata) is stripped — the provider sees
// only role + content + tool-call fields.
func (s *Session) ContextMessages(windowBlocks int) []model.Msg {
	view := s.ContextView(windowBlocks)
	for i := range view {
		view[i].ID = ""
	}
	return view
}

// contextView is ContextMessages with block IDs kept, for callers that must
// name blocks. windowBlocks < 0 also applies the working context layers. See
// WORKING_CONTEXT.md.
func (s *Session) ContextView(windowBlocks int) []model.Msg {
	out, _ := s.View(windowBlocks)
	return out
}

// View kinds: what the runtime composed a message as, for ContextSnapshot.
const (
	viewRecorded = ""        // a logged message, as recorded or trimmed
	ViewFolded   = "folded"  // a folded request or its final answer
	ViewHistory  = "history" // the note for folded requests or steps
	ViewState    = "state"   // the goal block and the index of what is out
)

// OutsideBlock is a result the working view leaves out, with its index line.
type OutsideBlock struct {
	Msg  model.Msg
	Why  string // "dropped" or "stale"
	Line string
}

// view builds the next request and says what each message is.
//
// In the working view nothing repeats a shape:
//
//   - A folded request keeps the user's words and the final answer; what the
//     work did goes in one history note after the last folded request.
//   - The folded steps of the open request share one note where they began.
//   - Results dropped by a checkpoint or the governor, or made stale by a newer
//     copy or a later edit, leave with their calls; one index at the end, in
//     the state block, lists each by id. It is at the end because it changes
//     most often, so the cached prefix before it survives.
//   - Replies that only copied a runtime note are left out.
func (s *Session) View(windowBlocks int) ([]model.Msg, ViewInfo) {
	s.Ensure()
	var info ViewInfo

	working := windowBlocks < 0
	n := len(s.Messages)

	var uses map[string]ToolUse
	folded := map[int]Run{} // start index -> folded run
	var foldedRuns []Run
	closedEnd := 0
	if working || len(s.Runs) > 0 {
		uses = ToolUses(s)
		for _, r := range ClosedRuns(s) {
			closedEnd = r.End
			if s.runFolded(r) {
				folded[r.Start] = r
				foldedRuns = append(foldedRuns, r)
			}
		}
	}
	lastFolded := -1
	if len(foldedRuns) > 0 {
		lastFolded = foldedRuns[len(foldedRuns)-1].Start
	}

	hidden := make([]bool, n) // inside a folded run or step
	for _, r := range foldedRuns {
		for i := r.Start + 1; i < r.End; i++ {
			hidden[i] = true
		}
	}
	stepSkip := map[int]int{}     // folded step start -> end
	stepNotes := map[int]string{} // where a request's folded steps begin -> their note
	if len(s.Steps) > 0 {
		if uses == nil {
			uses = ToolUses(s)
		}
		for _, r := range Runs(s) {
			if s.runFolded(r) {
				continue
			}
			var group []Step
			for _, st := range runSteps(s, r, uses) {
				if s.stepFolded(st) {
					group = append(group, st)
					stepSkip[st.Start] = st.End
					for i := st.Start; i < st.End; i++ {
						hidden[i] = true
					}
				}
			}
			if len(group) > 0 {
				stepNotes[group[0].Start] = StepsNote(s, group, uses)
			}
		}
	}

	// A cleared or stale result stays where it was, with its call, as one
	// line: the model still sees what it did, in order, and what came of it;
	// only the bulk is gone.
	stubs := map[int]string{}
	stubbedCalls := map[string]bool{} // calls whose result is one line: a write's body goes too
	if working {
		stale := StaleResults(s)
		for i, m := range s.Messages {
			if m.Role != "tool" || hidden[i] || m.ToolCallID == "" || !(m.Parked || stale[i] != "") {
				continue
			}
			why := "dropped"
			if !m.Parked {
				why = "stale"
			}
			info.Outside = append(info.Outside, OutsideBlock{Msg: m, Why: why, Line: indexLine(s, m, uses, stale[i])})
			stubs[i] = clearedStub(m, uses, stale[i])
			stubbedCalls[m.ToolCallID] = true
		}
	}

	droppedToolCallIDs := map[string]bool{}
	for _, m := range s.Messages {
		if m.Parked && m.Role == "assistant" && len(m.ToolCalls) > 0 {
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					droppedToolCallIDs[tc.ID] = true
				}
			}
		}
	}

	out := make([]model.Msg, 0, n)
	add := func(m model.Msg, kind string) {
		out = append(out, m)
		info.Kinds = append(info.Kinds, kind)
	}
	for i := 0; i < n; i++ {
		m := s.Messages[i]
		if r, ok := folded[i]; ok {
			add(model.Msg{Role: "user", Content: requestText(m), ID: m.ID}, ViewFolded)
			if w := summarizeWork(s, r.Start+1, r.End, uses); w.answer != "" {
				add(model.Msg{Role: "assistant", Content: letters.Short(w.answer, 700)}, ViewFolded)
			}
			if i == lastFolded {
				add(model.Msg{Role: "user", Content: historyNote(s, foldedRuns, uses)}, ViewHistory)
			}
			i = r.End - 1
			continue
		}
		if end, ok := stepSkip[i]; ok {
			if note, ok := stepNotes[i]; ok {
				add(model.Msg{Role: "user", Content: note}, ViewHistory)
			}
			i = end - 1
			continue
		}
		if m.Role == "tool" && droppedToolCallIDs[m.ToolCallID] {
			continue
		}
		// A recorded reply that only copied a runtime note did nothing and
		// teaches the model to do it again. It stays in the log.
		if m.Role == "assistant" && len(m.ToolCalls) == 0 && LooksLikeCardEcho(m.Content) {
			continue
		}

		content := m.Content
		toolCalls := m.ToolCalls
		images := m.Images
		if len(stubbedCalls) > 0 && len(toolCalls) > 0 {
			stubbed := make([]model.ToolCall, len(toolCalls))
			for j, tc := range toolCalls {
				if stubbedCalls[tc.ID] {
					tc = StubCallArgs(tc)
				}
				stubbed[j] = tc
			}
			toolCalls = stubbed
		}
		switch {
		case stubs[i] != "":
			content = stubs[i]
		case m.Parked:
			content = breadcrumb(m.ID, m.ParkSummary)
			toolCalls, images = nil, nil
		case m.Role == "tool" && s.Trims[m.ID] != nil:
			content = renderTrim(m, s.Trims[m.ID])
		case working && i < closedEnd && len(toolCalls) > 0:
			stubbed := make([]model.ToolCall, len(toolCalls))
			for j, tc := range toolCalls {
				stubbed[j] = stubWriteArgs(tc)
			}
			toolCalls = stubbed
		}

		add(model.Msg{
			Role:       m.Role,
			Content:    content,
			Images:     images,
			ToolCalls:  toolCalls,
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			ID:         m.ID,
		}, viewRecorded)
	}

	var state []string
	if tb := s.StateBlock(); tb != "" {
		state = append(state, tb)
	}
	if len(state) > 0 {
		add(model.Msg{Role: "system", Content: strings.Join(state, "\n\n")}, ViewState)
	}
	return out, info
}

// ViewInfo says what view composed: one kind per message, and the results
// it left out.
type ViewInfo struct {
	Kinds   []string
	Outside []OutsideBlock
}

// clearedStub is what a cleared or stale result shows in place of its
// content: what the call was, its size and why the content is gone.
func clearedStub(m model.Msg, uses map[string]ToolUse, stale string) string {
	what := m.ToolName
	if u, ok := uses[m.ToolCallID]; ok {
		if g := callGist(u, m); g != "" {
			what = g
		}
	}
	body := strings.TrimSpace(strings.TrimPrefix(m.Content, "[#"+m.ID+"]\n"))
	size := fmt.Sprintf("%d lines", strings.Count(body, "\n")+1)
	why := "cleared to save context; read the file or run the command again if you need it"
	switch {
	case !m.Parked && strings.Contains(stale, "superseded"):
		why = "an older copy; a newer one follows"
	case !m.Parked:
		why = "the file was edited after this; read it again for its current content"
	}
	if m.Parked && m.ParkSummary != "" && m.ParkSummary != what {
		why = letters.Line(m.ParkSummary, 300) + "; " + why
	}
	return fmt.Sprintf("[#%s %s: %s, %s]", m.ID, what, size, why)
}

// indexLine is one result's line in the index: its id, what the call was,
// and why it is out.
func indexLine(s *Session, m model.Msg, uses map[string]ToolUse, stale string) string {
	what := ""
	if u, ok := uses[m.ToolCallID]; ok {
		what = callGist(u, m)
	}
	if what == "" {
		what = m.ToolName
	}
	line := "#" + m.ID + " " + what
	switch {
	case m.Parked && m.ParkSummary != "" && m.ParkSummary != what:
		line += " — " + letters.Line(m.ParkSummary, 300)
	case !m.Parked && strings.Contains(stale, "superseded by #"):
		newer := stale[strings.Index(stale, "superseded by #")+len("superseded by "):]
		if j := strings.IndexAny(newer, ", ]"); j > 0 {
			newer = newer[:j]
		}
		line += " — older copy of " + newer
	case !m.Parked:
		line += " — the file was edited after this read"
	}
	return line
}

// breadcrumb is the one-line in-context replacement for a parked block. Park
// reasons remain in session metadata for auditability; the provider only needs
// the block id and gist.
func breadcrumb(id, summary string) string {
	return fmt.Sprintf("[#%s parked | gist: %s]", id, summary)
}

// -----------------------------------------------------------------------------
// Park — move from active to parked (called by the pruner)
// -----------------------------------------------------------------------------

func (s *Session) Park(id, summary, reason string) error {
	s.Ensure()

	summary = strings.TrimSpace(summary)
	reason = strings.TrimSpace(reason)

	if reason == "" {
		return fmt.Errorf("reason is required to park a block")
	}

	for i := range s.Messages {
		m := &s.Messages[i]
		if m.ID != id {
			continue
		}

		if m.Role == "system" {
			return fmt.Errorf("cannot park system message %s", id)
		}

		if !m.Parked && m.Content == "" {
			return fmt.Errorf("block %s has no content to park", id)
		}

		m.Parked = true
		m.ParkSummary = summary
		m.ParkReason = reason

		return nil
	}

	return fmt.Errorf("block %s not found", id)
}

// requestText is what the user asked in a folded run. Its pictures are not sent
// again, but named, so that they can be looked at again.
func requestText(m model.Msg) string {
	if len(m.Images) == 0 {
		return m.Content
	}
	return strings.TrimSpace(m.Content + "\n[pictures sent with this, not shown now: " + strings.Join(m.Images, ", ") + "]")
}
