package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// goalWorld is an agent with fake exec/write tools and the real goal tool,
// driven by a scripted model. outputs maps a command to what it prints.
type goalWorld struct {
	t        *testing.T
	a        *Agent
	s        *Session
	outputs  map[string]string
	script   []func(r Request) *Msg
	requests []Request
}

var callSeq int

func call(name string, args any) func(Request) *Msg {
	raw, _ := json.Marshal(args)
	return func(Request) *Msg {
		callSeq++
		tc := ToolCall{ID: fmt.Sprintf("call-%s-%d", name, callSeq), Type: "function"}
		tc.Function.Name, tc.Function.Arguments = name, string(raw)
		return &Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}
	}
}

func answer(text string) func(Request) *Msg {
	return func(Request) *Msg { return &Msg{Role: "assistant", Content: text} }
}

func (w *goalWorld) step(input string, script ...func(Request) *Msg) {
	w.t.Helper()
	w.script = script
	w.requests = nil
	if _, err := w.a.Step(context.Background(), input); err != nil {
		w.t.Fatal(err)
	}
	if len(w.script) != 0 {
		w.t.Fatalf("%d scripted replies unused", len(w.script))
	}
}

func (w *goalWorld) noted(i int) bool {
	msgs := w.requests[i].Messages
	last := msgs[len(msgs)-1]
	return last.Role == "user" && strings.Contains(last.Content, "goal is not proven")
}

func (w *goalWorld) status(goal, id string) critStatus {
	for _, c := range w.s.Goals[goal].Criteria {
		if c.ID == id {
			return w.s.criterionStatus(c, toolUses(w.s))
		}
	}
	w.t.Fatalf("no criterion %s on %s", id, goal)
	return critStatus{}
}

func TestNudgeSurvivesATrailingGoalBlock(t *testing.T) {
	msgs := []Msg{{Role: "user", Content: "q"}, {Role: "tool", Content: "out"}, {Role: "system", Content: "[goal]"}}
	got := withNudge(msgs, " NOTE")
	if got[1].Content != "out NOTE" || msgs[1].Content != "out" {
		t.Fatalf("nudge lost or session mutated: %q / %q", got[1].Content, msgs[1].Content)
	}
}

func TestOracleMatchesTheCommandOrTheCommandWithProse(t *testing.T) {
	for _, tc := range []struct {
		command, oracle string
		want            bool
	}{
		{"go test ./...", "go test ./...", true},
		{"go test ./... -v", "go test ./...", true},
		{"cd repo && go test ./...", "go test ./...", true},
		{"go test ./...", "go test ./... run in repo root", true},
		{"go test ./...", "go test ./... -run TestTotal", false},
		{"go test ./...", "go test ./... && go vet ./...", false},
		{"go test ./...", "go test ./... in pkg/shop", false},
		{"go vet ./...", "go test ./...", false},
		{"", "go test ./...", false},
		{"go test ./...", "", false},
	} {
		if got := oracleMatches(tc.command, tc.oracle); got != tc.want {
			t.Errorf("oracleMatches(%q, %q) = %v, want %v", tc.command, tc.oracle, got, tc.want)
		}
	}
}
