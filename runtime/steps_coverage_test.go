package axon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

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
