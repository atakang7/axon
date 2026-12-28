package session

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/tools"
)

func TestActiveGoalViewComputesCriteriaFromTheLog(t *testing.T) {
	b := newRunBuilder(t)
	s := b.s
	if s.ActiveGoalView() != nil || s.activeGoal() != "" {
		t.Fatal("no user message, no goal")
	}
	b.user("make the tests pass")
	u1 := lastID(s)
	b.call(tools.Exec, map[string]any{"command": "go test ./..."}, "exit_code: 0\nok all", false)
	b.call(tools.Exec, map[string]any{"command": "make lint"}, "exit_code: 2\nbad", false)
	b.call(tools.Exec, map[string]any{"command": "make  lint"}, "crashed", true)
	b.call(tools.Write, map[string]any{"path": "a.go"}, "wrote", false)
	b.call(tools.Exec, map[string]any{"command": "go vet"}, "exit_code: 0", false)
	vet := lastID(s)
	b.user("also keep it fast")
	u2 := lastID(s)

	s.Goals = map[string]*Goal{
		u1: {Criteria: []*Criterion{
			{ID: "c1", Text: "tests pass", Oracle: "go test ./...", Expect: "ok"},
			{ID: "c2", Text: "lint is clean", Oracle: "make lint"},
			{ID: "c3", Text: "vet ran", Check: &Evidence{ID: vet}},
			{ID: "c4", Text: "seen", Check: &Evidence{ID: "nowhere"}},
			{ID: "c5", Text: "on the phone", Unverifiable: "no device"},
			{ID: "c6", Text: "expect missing", Oracle: "go vet", Expect: "nope"},
		}},
		u2: {Continues: u1},
	}
	v := s.ActiveGoalView()
	if v == nil || v.Goal != u1 || v.Intent != "make the tests pass" {
		t.Fatalf("view %+v", v)
	}
	want := map[string]string{"c1": critStale, "c2": critFailed, "c3": critMet, "c4": critOpen, "c5": critUnverifiable, "c6": critFailed}
	for _, c := range v.Criteria {
		if c.State != want[c.ID] {
			t.Errorf("%s = %s, want %s", c.ID, c.State, want[c.ID])
		}
	}
	if s.messageText("nowhere") != "" || s.messageIndex("nowhere") != -1 {
		t.Error("missing message")
	}

	// a continuation cycle stops
	s.Goals = map[string]*Goal{u1: {Continues: u2}, u2: {Continues: u1}}
	if got := s.goalOf(u2); got != u2 {
		t.Errorf("cycle = %q", got)
	}
	if ExecExitCode("no code") != -1 {
		t.Error("no exit code")
	}
}

func TestActiveGoalViewFallsBackToTheVerification(t *testing.T) {
	cases := []struct {
		check  string
		failed bool
		state  string
	}{
		{"", false, critOpen},
		{"exit_code: 0", false, critMet},
		{"exit_code: 1", false, critFailed},
	}
	for _, tc := range cases {
		b := newRunBuilder(t)
		b.user("change it")
		if b.s.ActiveGoalView() != nil {
			t.Fatal("nothing changed, nothing to show")
		}
		b.call(tools.Write, map[string]any{"path": "a.go"}, "wrote", false)
		if tc.check != "" {
			b.call(tools.Exec, map[string]any{"command": "go test ./..."}, tc.check, tc.failed)
		}
		v := b.s.ActiveGoalView()
		if v == nil || len(v.Criteria) != 1 || v.Criteria[0].State != tc.state {
			t.Errorf("%q: %+v", tc.check, v)
		}
	}
}
