package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type runBuilder struct {
	s *Session
	n int
}

func (b *runBuilder) call(name string, args map[string]any, result string, failed bool) {
	b.n++
	id := fmt.Sprintf("c%d", b.n)
	raw, _ := json.Marshal(args)
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, string(raw)
	b.s.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc}})
	b.s.Append(Msg{Role: "tool", ToolCallID: id, ToolName: name, Content: result, ToolFailed: failed})
}

func (b *runBuilder) user(text string)      { b.s.Append(Msg{Role: "user", Content: text}) }
func (b *runBuilder) assistant(text string) { b.s.Append(Msg{Role: "assistant", Content: text}) }

func newRunBuilder(t *testing.T) *runBuilder {
	s := newTestSession(t)
	s.Append(Msg{Role: "system", Content: "system prompt"})
	return &runBuilder{s: s}
}

// openRunTail adds a current run long enough that the tail rule does not
// protect the closed runs under test.
func (b *runBuilder) openRunTail() {
	b.user("next request")
	for i := 0; i < 4; i++ {
		b.call(toolSearch, map[string]any{"pattern": fmt.Sprintf("p%d", i)}, "no match", false)
	}
}

func viewByID(view []Msg) map[string]Msg {
	out := map[string]Msg{}
	for _, m := range view {
		if m.ID != "" {
			out[m.ID] = m
		}
	}
	return out
}

func TestStaleCacheEntriesBecomeStubsWithoutTouchingTheLog(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix a.go")
	b.call(toolRead, map[string]any{"path": "a.go"}, "package a // v1 "+strings.Repeat("x", 3000), false)
	firstRead := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(toolExec, map[string]any{"command": "go test ./..."}, "FAIL old", false)
	oldTest := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(toolWrite, map[string]any{"path": "a.go", "mode": "save", "content": strings.Repeat("new body ", 200)}, "wrote a.go", false)
	b.call(toolExec, map[string]any{"command": "go test ./..."}, "ok", false)
	b.assistant("fixed a.go")
	b.openRunTail()
	original := b.s.Messages[2].Content

	full := b.s.contextView(-1)
	view := viewByID(full)
	if got := view[firstRead].Content; !strings.Contains(got, "read a.go") || !strings.Contains(got, "edited after this") || strings.Contains(got, "package a") {
		t.Fatalf("a read of a file edited later is not one line: %s", got)
	}
	if got := view[oldTest].Content; !strings.Contains(got, "an older copy") || strings.Contains(got, "FAIL old") {
		t.Fatalf("repeated command output is not one line: %s", got)
	}

	for _, m := range b.s.contextView(-1) {
		for _, tc := range m.ToolCalls {
			if tc.Function.Name == toolWrite && strings.Contains(tc.Function.Arguments, "new body") {
				t.Fatal("write body of a closed run is still in context")
			}
		}
	}
	if b.s.Messages[2].Content != original {
		t.Fatal("the log itself was rewritten")
	}
	// Windowed (non-semantic) agents see the log unchanged.
	for _, m := range b.s.ContextMessages(0) {
		if strings.Contains(m.Content, "superseded") || strings.Contains(m.Content, "edited later") {
			t.Fatal("stubs leaked into a non-semantic view")
		}
	}
}

func TestOpenRunKeepsReadsOfFilesItIsEditing(t *testing.T) {
	b := newRunBuilder(t)
	b.user("edit b.go")
	b.call(toolRead, map[string]any{"path": "b.go"}, strings.Repeat("b", 2000), false)
	read := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(toolWrite, map[string]any{"path": "b.go", "mode": "replace_string", "old_str": "b", "content": "c"}, "ok", false)
	for i := 0; i < 4; i++ {
		b.call(toolSearch, map[string]any{"pattern": fmt.Sprint(i)}, "none", false)
	}
	if got := viewByID(b.s.contextView(-1))[read].Content; strings.Contains(got, "edited later") {
		t.Fatal("the current run lost the read it is editing from")
	}
}

func TestFoldedRunKeepsTheRequestVerbatimAndPairsStayValid(t *testing.T) {
	b := newRunBuilder(t)
	request := "please make the build green and keep the API unchanged"
	b.user(request)
	b.call(toolRead, map[string]any{"path": "pkg/a.go"}, strings.Repeat("a", 4000), false)
	b.call(toolWrite, map[string]any{"path": "pkg/a.go", "mode": "save", "content": strings.Repeat("z", 4000)}, "ok", false)
	b.call(toolExec, map[string]any{"command": "go build ./..."}, "boom", true)
	failure := b.s.Messages[len(b.s.Messages)-1].ID
	b.assistant("build still fails in pkg/a.go")
	b.openRunTail()
	runs := closedRuns(b.s)
	if len(runs) != 1 || !b.s.foldRun(runs[0]) {
		t.Fatal("could not fold the finished run")
	}
	if b.s.foldRun(runs[0]) {
		t.Fatal("folding is not idempotent")
	}

	view := b.s.ContextMessages(-1)
	var card, answer string
	calls := map[string]bool{}
	for i, m := range view {
		// The request is the user's words alone; its answer follows; one
		// history note after them says what the work did.
		if m.Role == "user" && m.Content == request && i+2 < len(view) {
			answer = view[i+1].Content
			card = view[i+2].Content
		}
		// Cards are never the assistant's own words: a model copies those.
		if m.Role == "assistant" && looksLikeCardEcho(m.Content) {
			t.Fatalf("a card is rendered as an assistant turn: %.80s", m.Content)
		}
		for _, tc := range m.ToolCalls {
			calls[tc.ID] = true
		}
		if m.Role == "tool" && !calls[m.ToolCallID] {
			t.Fatalf("tool result %s has no call before it", m.ToolCallID)
		}
		if strings.Contains(m.Content, strings.Repeat("a", 4000)) {
			t.Fatal("folded run content is still in context")
		}
	}
	for _, want := range []string{"[runtime note: work done on the requests above", "read 1 file(s)", "wrote pkg/a.go", "still failing: go build ./... (#" + failure + ")"} {
		if !strings.Contains(card, want) {
			t.Fatalf("card lacks %q:\n%s", want, card)
		}
	}
	if answer != "build still fails in pkg/a.go" {
		t.Fatalf("the run's answer is not its own assistant turn: %q", answer)
	}
}

func bigHistory(t *testing.T, runs int) *runBuilder {
	b := newRunBuilder(t)
	for r := 0; r < runs; r++ {
		b.user(fmt.Sprintf("request %d", r))
		for i := 0; i < 6; i++ {
			b.call(toolRead, map[string]any{"path": fmt.Sprintf("f%d_%d.go", r, i)}, strings.Repeat("source line\n", 600), false)
		}
		b.call(toolWrite, map[string]any{"path": fmt.Sprintf("out%d.go", r), "mode": "save", "content": strings.Repeat("generated\n", 1500)}, "ok", false)
		b.assistant(fmt.Sprintf("done %d", r))
	}
	b.openRunTail()
	return b
}

func TestGovernorBringsAStuckSessionUnderBudgetWithoutAModelCall(t *testing.T) {
	resetMeter(t)
	b := bigHistory(t, 200)
	reviews := 0
	model := funcModel{fn: func(context.Context, Request) (*Msg, error) {
		reviews++
		return nil, fmt.Errorf("no model in the critical path")
	}}
	var events []Event
	a := &Agent{session: b.s, model: model, settings: Settings{Pruner: PrunerSettings{Mode: PruneModerate}}.WithDefaults(),
		onEvent: func(_ context.Context, e Event) { events = append(events, e) }}
	before, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if before <= HardContextLimit*3 {
		t.Fatalf("fixture too small: %d", before)
	}
	start := time.Now()
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	after, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if after > contextTarget(HardContextLimit) || reviews != 0 || time.Since(start) > 2*time.Minute {
		t.Fatalf("before %d after %d reviews %d in %s", before, after, reviews, time.Since(start))
	}
	pruned := false
	for _, e := range events {
		pruned = pruned || (e.Kind == KindPruneEnd && e.Prune.After < e.Prune.Before)
	}
	if !pruned {
		t.Fatal("no prune_end reported the reduction")
	}
	// Persisted: a reload sees the same folded view.
	reloaded := LoadOrCreateSessionAt(b.s.Path())
	if again, _ := requestInputTokens(Request{Messages: reloaded.ContextMessages(-1)}, ""); again != after {
		t.Fatalf("folding was not persisted: %d vs %d", again, after)
	}
}

func TestGovernorParksTheCurrentRunWhenItAloneIsOverBudget(t *testing.T) {
	resetMeter(t)
	b := newRunBuilder(t)
	b.user("one enormous task")
	for i := 0; i < 30; i++ {
		b.call(toolRead, map[string]any{"path": fmt.Sprintf("big%d.go", i)}, strings.Repeat("payload ", 2000), false)
	}
	for i := 0; i < 3; i++ {
		b.call(toolSearch, map[string]any{"pattern": fmt.Sprint(i)}, "none", false)
	}
	a := &Agent{session: b.s, settings: Settings{}.WithDefaults()}
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, ""); n > HardContextLimit {
		t.Fatalf("still over budget: %d", n)
	}
	if b.s.Messages[len(b.s.Messages)-1].Parked {
		t.Fatal("the tail was parked")
	}
}

func tcOf(name string, args map[string]any) ToolCall {
	var tc ToolCall
	tc.Function.Name = name
	b, _ := json.Marshal(args)
	tc.Function.Arguments = string(b)
	return tc
}

func TestReadWritePathsAndRepeatKey(t *testing.T) {
	u := toolUse{name: toolRead, args: map[string]any{"files": []any{
		map[string]any{"path": "a"}, map[string]any{"x": 1}, "junk", map[string]any{"path": "b"}}}}
	if got := readPaths(u); strings.Join(got, ",") != "a,b" {
		t.Error(got)
	}
	if repeatKey(u) != "" {
		t.Error("a multi-file read has no repeat key")
	}
	w := toolUse{name: toolWrite, args: map[string]any{"path": "top", "edits": []any{
		map[string]any{"content": "x"}, map[string]any{"path": "o"}, map[string]any{"path": "o"}, "junk"}}}
	if got := writePaths(w); strings.Join(got, ",") != "top,o" {
		t.Error(got)
	}
	if got := writePaths(toolUse{args: map[string]any{"edits": []any{map[string]any{}}}}); len(got) != 0 {
		t.Error("no path anywhere", got)
	}
	if repeatKey(toolUse{name: toolExec, args: map[string]any{"run_in_background": true}}) != "" {
		t.Error("background")
	}
	if !strings.HasPrefix(repeatKey(toolUse{name: toolSearch, args: map[string]any{"q": "x"}}), "search") {
		t.Error("search")
	}
	if repeatKey(toolUse{name: "other"}) != "" {
		t.Error("other")
	}
}

func TestStubCallArgs(t *testing.T) {
	long := strings.Repeat("y", 700)
	got := stubCallArgs(tcOf(toolExec, map[string]any{"command": long}))
	if !strings.Contains(got.Function.Arguments, "[700 characters]") {
		t.Error(got.Function.Arguments)
	}
	// long, but only through another field: the command is kept as is
	got = stubCallArgs(tcOf(toolExec, map[string]any{"command": "ls", "dir": long}))
	if !strings.Contains(got.Function.Arguments, `"command":"ls"`) {
		t.Error(got.Function.Arguments)
	}
	bad := ToolCall{}
	bad.Function.Name, bad.Function.Arguments = toolExec, "{"+long
	if stubCallArgs(bad) != bad {
		t.Error("bad json exec")
	}
	bad.Function.Name = toolWrite
	if stubCallArgs(bad) != bad {
		t.Error("bad json write")
	}
	big := strings.Repeat("z", 300)
	got = stubCallArgs(tcOf(toolEdit, map[string]any{"path": "f", "old_string": big, "new_string": "s",
		"edits": []any{map[string]any{"content": big, "old_str": "short"}, "junk"}}))
	a := got.Function.Arguments
	if !strings.Contains(a, `"old_string":"[300 characters]"`) || !strings.Contains(a, `"content":"[300 characters]"`) ||
		!strings.Contains(a, `"old_str":"short"`) || !strings.Contains(a, `"new_string":"s"`) {
		t.Error(a)
	}
	got = stubCallArgs(tcOf(toolWrite, map[string]any{"path": "f", "content": strings.Repeat("c", 700)}))
	if !strings.Contains(got.Function.Arguments, "700 characters written to f") {
		t.Error(got.Function.Arguments)
	}
}

func TestSummarizeWorkAndLine(t *testing.T) {
	s := &Session{Messages: []Msg{
		{ID: "u1", Role: "user", Content: "go"},
		{Role: "assistant"},
		{ID: "m1", Role: "system", Content: "[file x reverted]"},
		{ID: "m2", Role: "tool", ToolCallID: "w", ToolFailed: true},
		{ID: "m3", Role: "tool", ToolCallID: "x"},
		{ID: "m4", Role: "tool", ToolCallID: "x", ToolFailed: true},
		{ID: "m5", Role: "tool", ToolCallID: "x"},
		{ID: "m6", Role: "tool", ToolCallID: "y", ToolFailed: true},
	}, Trims: map[string]*Trim{"m3": {Note: "kept"}, "m4": {}}}
	uses := map[string]toolUse{
		"w": {name: toolWrite, args: map[string]any{"path": "f"}},
		"x": {name: toolExec, args: map[string]any{"command": "make"}},
		"y": {name: toolExec, args: map[string]any{"command": "test"}},
	}
	w := summarizeWork(s, 1, len(s.Messages), uses)
	if len(w.wrote) != 0 || len(w.failing) != 1 || !strings.Contains(w.failing[0], "test (#m6)") ||
		len(w.reverted) != 1 || len(w.notes) != 1 || w.first != "m1" || w.last != "m6" {
		t.Errorf("%+v", w)
	}
	line := w.line()
	for _, want := range []string{"ran make, test", "still failing", "reverted:", "notes: #m3 kept"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q missing %q", line, want)
		}
	}
	many := work{wrote: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}
	if !strings.Contains(many.line(), "(+1 more)") {
		t.Error(many.line())
	}
	if (work{}).line() != "no tool work" || (work{}).span() != "" {
		t.Error("empty work")
	}
	s.Runs = map[string]*RunNote{"u1": {Summary: "did it"}}
	note := historyNote(s, []run{{start: 0, end: len(s.Messages)}}, uses)
	if !strings.Contains(note, "#u1 #m1..m6") || !strings.Contains(note, "summary: did it") {
		t.Error(note)
	}
}

// round appends one assistant turn with several calls and their results.
func (b *runBuilder) round(calls ...map[string]any) {
	var tcs []ToolCall
	for _, c := range calls {
		b.n++
		tc := ToolCall{ID: "r" + string(rune('a'+b.n)), Type: "function"}
		raw, _ := json.Marshal(c["args"])
		tc.Function.Name, tc.Function.Arguments = c["name"].(string), string(raw)
		tcs = append(tcs, tc)
	}
	b.s.Append(Msg{Role: "assistant", ToolCalls: tcs})
	for _, tc := range tcs {
		b.s.Append(Msg{Role: "tool", ToolCallID: tc.ID, ToolName: tc.Function.Name, Content: "ok"})
	}
}

func stepsSession(t *testing.T) *runBuilder {
	b := newRunBuilder(t)
	b.user("build the thing")
	b.call(toolTask, map[string]any{"action": "register", "steps": []any{"one", " ", 3, "two"}}, "ok", false)
	b.call(toolRead, map[string]any{"path": "a.go"}, "package a", false)
	b.assistant("read a.go, moving on")
	b.round(map[string]any{"name": toolTask, "args": map[string]any{"action": "advance"}},
		map[string]any{"name": toolSearch, "args": map[string]any{"pattern": "x"}})
	b.call(toolTask, map[string]any{"action": "replan", "steps": []any{"three"}}, "ok", false)
	b.call("compact", map[string]any{"state": "half done"}, "ok", false)
	b.call(toolTask, map[string]any{"action": "advance"}, "no", true)
	b.call(toolSearch, map[string]any{"pattern": "y"}, "none", false)
	return b
}

func TestStepsAreDerivedFoldedAndNoted(t *testing.T) {
	b := stepsSession(t)
	s := b.s
	steps := openRunSteps(s, toolUses(s))
	var titles []string
	for _, st := range steps {
		titles = append(titles, st.title)
	}
	if got := strings.Join(titles, "|"); got != "one|two|checkpoint: half done|three" {
		t.Fatalf("titles = %q", got)
	}
	if s.foldStep(steps[len(steps)-1]) {
		t.Error("the open step has no closer and cannot fold")
	}
	a := &Agent{session: s, settings: Settings{}.WithDefaults()}
	for range steps[:len(steps)-1] {
		if !a.foldOldestStep() {
			t.Fatal("a finished step should fold")
		}
	}
	if a.foldOldestStep() {
		t.Error("nothing left to fold")
	}
	if s.foldStep(steps[0]) {
		t.Error("folding is monotonic")
	}
	view := strings.Join(contents(s.ContextMessages(-1)), "\n")
	for _, want := range []string{"earlier steps of this request, folded", `step "one"`, "you said: read a.go", `step "checkpoint: half done"`} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "package a") {
		t.Error("a folded step's results must leave the view")
	}
	if openRunSteps(&Session{}, nil) != nil {
		t.Error("no runs, no steps")
	}
	plain := stepsNote(s, []step{{start: 1, end: 2}}, toolUses(s))
	if !strings.Contains(plain, "\nstep ") {
		t.Errorf("untitled step: %q", plain)
	}
}

func TestStepFoldingRelievesTheBudget(t *testing.T) {
	resetMeter(t)
	b := newRunBuilder(t)
	b.user("one long request")
	b.call(toolTask, map[string]any{"action": "register", "steps": []any{"load", "use"}}, "ok", false)
	for i := 0; i < 12; i++ {
		b.assistant(strings.Repeat("thinking out loud ", 1500))
		b.call(toolSearch, map[string]any{"pattern": "q" + string(rune('a'+i))}, "none", false)
	}
	b.call(toolTask, map[string]any{"action": "advance"}, "ok", false)
	for i := 0; i < 4; i++ {
		b.call(toolSearch, map[string]any{"pattern": string(rune('a' + i))}, "none", false)
	}
	a := &Agent{session: b.s, settings: Settings{}.WithDefaults()}
	lim := 20000
	a.settings.Model.ContextLimit = &lim
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(b.s.Steps) == 0 {
		t.Error("the finished step should have been folded")
	}
}

func TestRenderTrim(t *testing.T) {
	m := Msg{ID: "m3", Content: "[#m3]\nl1\nl2\nl3\nl4"}
	if renderTrim(m, nil) != m.Content || renderTrim(m, &Trim{Kept: true}) != m.Content {
		t.Error("nil or kept trims keep the block")
	}
	if got := renderTrim(m, &Trim{Note: "gone"}); got != "[#m3 note: gone]" {
		t.Errorf("note = %q", got)
	}
	got := renderTrim(m, &Trim{Spans: [][2]int{{0, 1}, {3, 2}, {4, 9}, {1, 1}, {3, 4}}})
	if want := "[#m3 trimmed: 3 of 4 lines kept; read the file again for the rest]\nl1\n…\nl3\nl4"; got != want {
		t.Errorf("spans = %q", got)
	}
	s := newTestSession(t)
	s.Append(Msg{Role: "system", Content: "sys"})
	s.Append(Msg{Role: "user", Content: "go"})
	tc := ToolCall{ID: "c1", Type: "function"}
	tc.Function.Name, tc.Function.Arguments = toolRead, `{"path":"x"}`
	s.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc}})
	s.Append(Msg{Role: "tool", ToolCallID: "c1", ToolName: toolRead, Content: "one\ntwo"})
	id := s.Messages[len(s.Messages)-1].ID
	s.Trims = map[string]*Trim{id: {Spans: [][2]int{{2, 2}}}}
	if view := strings.Join(contents(s.ContextMessages(-1)), "\n"); !strings.Contains(view, "trimmed: 1 of 2") {
		t.Errorf("trim not rendered:\n%s", view)
	}
}

func contents(ms []Msg) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Content
	}
	return out
}

// A delegate landing or a late brother answer is a harness note, not the
// user's request: it must not start a new run (which resets budgets and
// folds the work) or stand in for the request reviewers are shown.
func TestHarnessNotesDoNotStartRuns(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the Orbit turntable page")
	b.s.Append(Msg{Role: "user", Content: delegateLandedNote + "\nbrother wrote orbit-model.js"})
	b.s.Append(Msg{Role: "user", Content: brotherArrivedNote + "; proceed"})
	if n := len(sessionRuns(b.s)); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
	a := &Agent{session: b.s}
	if ctx := a.crew().frontierContext(true, false, false); !strings.Contains(ctx, "build the Orbit turntable page") {
		t.Fatalf("reviewers got the wrong request: %q", ctx)
	}
}
