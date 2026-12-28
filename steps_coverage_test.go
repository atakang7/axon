package axon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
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
	b.call(session.ToolTask, map[string]any{"action": "register", "steps": []any{"one", " ", 3, "two"}}, "ok", false)
	b.call(toolRead, map[string]any{"path": "a.go"}, "package a", false)
	b.assistant("read a.go, moving on")
	b.round(map[string]any{"name": session.ToolTask, "args": map[string]any{"action": "advance"}},
		map[string]any{"name": toolSearch, "args": map[string]any{"pattern": "x"}})
	b.call(session.ToolTask, map[string]any{"action": "replan", "steps": []any{"three"}}, "ok", false)
	b.call("compact", map[string]any{"state": "half done"}, "ok", false)
	b.call(session.ToolTask, map[string]any{"action": "advance"}, "no", true)
	b.call(toolSearch, map[string]any{"pattern": "y"}, "none", false)
	return b
}

func TestStepsAreDerivedFoldedAndNoted(t *testing.T) {
	b := stepsSession(t)
	s := b.s
	steps := session.OpenRunSteps(s, session.ToolUses(s))
	var titles []string
	for _, st := range steps {
		titles = append(titles, st.Title)
	}
	if got := strings.Join(titles, "|"); got != "one|two|checkpoint: half done|three" {
		t.Fatalf("titles = %q", got)
	}
	if s.FoldStep(steps[len(steps)-1]) {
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
	if s.FoldStep(steps[0]) {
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
	if session.OpenRunSteps(&Session{}, nil) != nil {
		t.Error("no runs, no steps")
	}
	plain := session.StepsNote(s, []session.Step{{Start: 1, End: 2}}, session.ToolUses(s))
	if !strings.Contains(plain, "\nstep ") {
		t.Errorf("untitled step: %q", plain)
	}
}

func TestStepFoldingRelievesTheBudget(t *testing.T) {
	resetMeter(t)
	b := newRunBuilder(t)
	b.user("one long request")
	b.call(session.ToolTask, map[string]any{"action": "register", "steps": []any{"load", "use"}}, "ok", false)
	for i := 0; i < 12; i++ {
		b.assistant(strings.Repeat("thinking out loud ", 1500))
		b.call(toolSearch, map[string]any{"pattern": "q" + string(rune('a'+i))}, "none", false)
	}
	b.call(session.ToolTask, map[string]any{"action": "advance"}, "ok", false)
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

func contents(ms []Msg) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Content
	}
	return out
}
