package axon

import (
	"fmt"
	"strings"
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
func (s *Session) ContextMessages(windowBlocks int) []Msg {
	view := answerCalls(s.contextView(windowBlocks))
	for i := range view {
		view[i].ID = ""
	}
	return view
}

// callNotRun answers a tool call the log has no result for: the user
// interrupted, or axon stopped, before it ran or finished.
const callNotRun = "interrupted: this call has no result and may not have run"

// answerCalls gives every tool call an answer. Providers refuse a request with
// one missing, which would leave an interrupted session unusable. The log stays
// as it is: it says what ran.
func answerCalls(view []Msg) []Msg {
	out := make([]Msg, 0, len(view))
	for i := 0; i < len(view); i++ {
		out = append(out, view[i])
		calls := view[i].ToolCalls
		if len(calls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for i+1 < len(view) && view[i+1].Role == "tool" {
			i++
			answered[view[i].ToolCallID] = true
			out = append(out, view[i])
		}
		for _, tc := range calls {
			if !answered[tc.ID] {
				out = append(out, Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: callNotRun})
			}
		}
	}
	return out
}

// contextView is ContextMessages with block IDs kept, for callers that must
// name blocks. windowBlocks < 0 also applies the working context layers. See
// WORKING_CONTEXT.md.
func (s *Session) contextView(windowBlocks int) []Msg {
	out, _ := s.view(windowBlocks)
	return out
}

// View kinds: what the runtime composed a message as, for ContextSnapshot.
const (
	viewRecorded = ""        // a logged message, as recorded or trimmed
	viewFolded   = "folded"  // a folded request or its final answer
	viewHistory  = "history" // the note for folded requests or steps
	viewState    = "state"   // the goal block and the index of what is out
)

// outsideBlock is a result the working view leaves out, with its index line.
type outsideBlock struct {
	msg  Msg
	why  string // "dropped" or "stale"
	line string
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
func (s *Session) view(windowBlocks int) ([]Msg, viewInfo) {
	s.ensure()
	b := viewBuilder{
		s:         s,
		working:   windowBlocks < 0,
		uses:      toolUses(s),
		foldedAt:  map[int]run{},
		hidden:    make([]bool, len(s.Messages)),
		stepEnd:   map[int]int{},
		stepNotes: map[int]string{},
		stubs:     map[int]string{},
		stubbed:   map[string]bool{},
		dropped:   map[string]bool{},
		out:       make([]Msg, 0, len(s.Messages)),
	}
	b.foldRuns()
	b.foldSteps()
	b.stubResults()
	b.dropParkedCalls()
	for i := 0; i < len(s.Messages); {
		i = b.compose(i)
	}
	if state := s.stateBlock(); state != "" {
		b.add(Msg{Role: "system", Content: state}, viewState)
	}
	return b.out, b.info
}

// viewBuilder composes one view: the first passes mark what is folded,
// cleared or dropped, then compose writes the messages in order.
type viewBuilder struct {
	s       *Session
	working bool // the working view, not the plain log
	uses    map[string]toolUse

	folded    []run
	foldedAt  map[int]run    // by the run's start
	closedEnd int            // where the open run begins
	hidden    []bool         // inside a folded run or step
	stepEnd   map[int]int    // folded step start -> end
	stepNotes map[int]string // where a request's folded steps begin -> their note

	stubs   map[int]string  // a cleared result -> its one line
	stubbed map[string]bool // calls whose result is one line: a write's body goes too
	dropped map[string]bool // calls of a parked reply

	out  []Msg
	info viewInfo
}

func (b *viewBuilder) add(m Msg, kind string) {
	b.out = append(b.out, m)
	b.info.kinds = append(b.info.kinds, kind)
}

func (b *viewBuilder) hide(from, to int) {
	for i := from; i < to; i++ {
		b.hidden[i] = true
	}
}

func (b *viewBuilder) foldRuns() {
	if !b.working && len(b.s.Runs) == 0 {
		return
	}
	for _, r := range closedRuns(b.s) {
		b.closedEnd = r.end
		if b.s.runFolded(r) {
			b.folded = append(b.folded, r)
			b.foldedAt[r.start] = r
			b.hide(r.start+1, r.end)
		}
	}
}

func (b *viewBuilder) foldSteps() {
	if len(b.s.Steps) == 0 {
		return
	}
	for _, r := range sessionRuns(b.s) {
		if b.s.runFolded(r) {
			continue
		}
		var group []step
		for _, st := range runSteps(b.s, r, b.uses) {
			if b.s.stepFolded(st) {
				group = append(group, st)
				b.stepEnd[st.start] = st.end
				b.hide(st.start, st.end)
			}
		}
		if len(group) > 0 {
			b.stepNotes[group[0].start] = stepsNote(b.s, group, b.uses)
		}
	}
}

// stubResults marks each cleared or stale result. It stays where it was, with
// its call, as one line: the model still sees what it did, in order, and what
// came of it; only the bulk is gone.
func (b *viewBuilder) stubResults() {
	if !b.working {
		return
	}
	stale := staleResults(b.s)
	for i, m := range b.s.Messages {
		if m.Role != "tool" || b.hidden[i] || m.ToolCallID == "" || (!m.Parked && stale[i] == "") {
			continue
		}
		why := "stale"
		if m.Parked {
			why = "dropped"
		}
		b.info.outside = append(b.info.outside, outsideBlock{msg: m, why: why, line: indexLine(b.s, m, b.uses, stale[i])})
		b.stubs[i] = clearedStub(m, b.uses, stale[i])
		b.stubbed[m.ToolCallID] = true
	}
}

func (b *viewBuilder) dropParkedCalls() {
	for _, m := range b.s.Messages {
		if !m.Parked || m.Role != "assistant" {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				b.dropped[tc.ID] = true
			}
		}
	}
}

// compose writes message i, or the folded stretch that begins there, and
// returns the index of the next one.
func (b *viewBuilder) compose(i int) int {
	if r, ok := b.foldedAt[i]; ok {
		b.composeFolded(r)
		return r.end
	}
	if end, ok := b.stepEnd[i]; ok {
		if note, ok := b.stepNotes[i]; ok {
			b.add(Msg{Role: "user", Content: note}, viewHistory)
		}
		return end
	}
	m := b.s.Messages[i]
	switch {
	case m.Role == "tool" && b.dropped[m.ToolCallID]:
	// A recorded reply that only copied a runtime note did nothing and
	// teaches the model to do it again. It stays in the log.
	case m.Role == "assistant" && len(m.ToolCalls) == 0 && looksLikeCardEcho(m.Content):
	default:
		b.add(b.recorded(i), viewRecorded)
	}
	return i + 1
}

// composeFolded keeps a folded request's words and final answer. The history
// note follows the last one.
func (b *viewBuilder) composeFolded(r run) {
	m := b.s.Messages[r.start]
	b.add(Msg{Role: "user", Content: m.Content, ID: m.ID}, viewFolded)
	if w := summarizeWork(b.s, r.start+1, r.end, b.uses); w.answer != "" {
		b.add(Msg{Role: "assistant", Content: truncateRunes(w.answer, 700)}, viewFolded)
	}
	if r.start == b.folded[len(b.folded)-1].start {
		b.add(Msg{Role: "user", Content: historyNote(b.s, b.folded, b.uses)}, viewHistory)
	}
}

// recorded is message i as the model sees it.
func (b *viewBuilder) recorded(i int) Msg {
	m := b.s.Messages[i]
	content, images := m.Content, m.Images
	calls := mapCalls(m.ToolCalls, func(tc ToolCall) ToolCall {
		if b.stubbed[tc.ID] {
			return stubCallArgs(tc)
		}
		return tc
	})
	switch {
	case b.stubs[i] != "":
		content = b.stubs[i]
	case m.Parked:
		content = breadcrumb(m.ID, m.ParkSummary)
		calls, images = nil, nil
	case m.Role == "tool" && b.s.Trims[m.ID] != nil:
		content = renderTrim(m, b.s.Trims[m.ID])
	case b.working && i < b.closedEnd:
		calls = mapCalls(calls, stubWriteArgs)
	}
	return Msg{
		Role:       m.Role,
		Content:    content,
		Images:     images,
		Reasoning:  m.Reasoning,
		ToolCalls:  calls,
		ToolCallID: m.ToolCallID,
		ToolName:   m.ToolName,
		ID:         m.ID,
	}
}

// mapCalls applies f to a copy of calls: the log's own are never changed.
func mapCalls(calls []ToolCall, f func(ToolCall) ToolCall) []ToolCall {
	if len(calls) == 0 {
		return calls
	}
	out := make([]ToolCall, len(calls))
	for i, tc := range calls {
		out[i] = f(tc)
	}
	return out
}

// viewInfo says what view composed: one kind per message, and the results
// it left out.
type viewInfo struct {
	kinds   []string
	outside []outsideBlock
}

// clearedStub is what a cleared or stale result shows in place of its
// content: what the call was, its size and why the content is gone.
func clearedStub(m Msg, uses map[string]toolUse, stale string) string {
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
		why = oneLine(m.ParkSummary, 300) + "; " + why
	}
	return fmt.Sprintf("[#%s %s: %s, %s]", m.ID, what, size, why)
}

// indexLine is one result's line in the index: its id, what the call was,
// and why it is out.
func indexLine(s *Session, m Msg, uses map[string]toolUse, stale string) string {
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
		line += " — " + oneLine(m.ParkSummary, 300)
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
	s.ensure()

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

// ContextSnapshot is the next request as the model will receive it, block by
// block, with why each block looks the way it does, and what is left out. It
// exists so a person can audit what the agent sees and what its checkpoints
// chose. See WORKING_CONTEXT.md.
type ContextSnapshot struct {
	// Blocks are the messages of the next request, in order.
	Blocks []ContextBlock `json:"blocks"`
	// Outside are the results the request leaves out, listed by id in its
	// index: dropped by a checkpoint or the governor, or stale.
	Outside []ContextBlock `json:"outside"`
	// Tokens estimates the whole request, tool definitions included; Tools
	// is the part the tool definitions take.
	Tokens int `json:"tokens"`
	Tools  int `json:"tools"`
	// Trigger is the size that forces the next checkpoint, Limit the request
	// budget in estimated tokens — or 0 with Unlimited set, when the user
	// configured model.context_limit: 0 and no request is ever refused.
	Trigger   int  `json:"trigger"`
	Limit     int  `json:"limit"`
	Unlimited bool `json:"unlimited,omitempty"`
	// Checkpoints are every checkpoint applied in this session, oldest first.
	Checkpoints []CheckpointRecord `json:"checkpoints"`
}

// ContextBlock is one message of the next request, or one result left out.
type ContextBlock struct {
	// ID is the block id ("m12"); empty for blocks the runtime composes.
	ID   string `json:"id,omitempty"`
	Role string `json:"role"`
	// Tool names the tool for a result, or the calls an assistant message makes.
	Tool string `json:"tool,omitempty"`
	// State says why the block reads as it does:
	//   full     - sent as recorded
	//   trimmed  - a checkpoint kept only some lines
	//   folded   - a finished request, or its final answer
	//   history  - the one note for finished requests, or for finished steps
	//   system   - the system prompt, or a runtime message in the log
	//   state    - the goal and the index of what is out
	// and, for blocks left out:
	//   dropped  - dropped by a checkpoint or the governor
	//   stale    - a newer copy or a later edit made it redundant
	State string `json:"state"`
	// Note is a left-out block's line in the index; Reason says who dropped it.
	Note   string `json:"note,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Tokens estimates this block alone; for a left-out block, what it would
	// cost if it were sent.
	Tokens int `json:"tokens"`
	// Text is exactly what is sent; for a left-out block, the original.
	Text string `json:"text"`
}

// ContextSnapshot returns the next request as the model will see it. Like
// every other Agent method it must not be called while Step is running.
func (a *Agent) ContextSnapshot() ContextSnapshot {
	s := a.session
	view, info := s.view(a.settings.Pruner.ContextWindow())
	limit := a.limit()
	snap := ContextSnapshot{
		Blocks:      []ContextBlock{},
		Outside:     []ContextBlock{},
		Trigger:     a.checkpointTrigger(),
		Limit:       limit.Resolved(),
		Unlimited:   limit.Unlimited,
		Checkpoints: append([]CheckpointRecord{}, s.Checkpoints...),
	}
	sum := 0
	for i, v := range view {
		b := ContextBlock{ID: v.ID, Role: v.Role, Tool: v.ToolName, State: "full", Text: v.Content}
		var calls []string
		for _, tc := range v.ToolCalls {
			calls = append(calls, tc.Function.Name)
			b.Text += "\n→ " + tc.Function.Name + " " + tc.Function.Arguments
		}
		if b.Tool == "" && len(calls) > 0 {
			b.Tool = strings.Join(calls, ", ")
		}
		switch kind := info.kinds[i]; {
		case kind == viewFolded:
			b.State = "folded"
		case kind == viewHistory:
			b.State = "history"
		case kind == viewState:
			b.State = "state"
		case v.Role == "system":
			b.State = "system"
		case v.ID != "" && s.Trims[v.ID] != nil:
			b.State = "trimmed"
		}
		b.Tokens = contextTokens(len(b.Text))
		sum += b.Tokens
		snap.Blocks = append(snap.Blocks, b)
	}
	for _, o := range info.outside {
		snap.Outside = append(snap.Outside, ContextBlock{
			ID: o.msg.ID, Role: o.msg.Role, Tool: o.msg.ToolName, State: o.why,
			Note: o.line, Reason: o.msg.ParkReason, Text: blockText(o.msg),
			Tokens: contextTokens(len(o.msg.Content)),
		})
	}
	snap.Tokens = a.viewTokens()
	if snap.Tools = snap.Tokens - sum; snap.Tools < 0 {
		snap.Tools = 0
	}
	return snap
}
