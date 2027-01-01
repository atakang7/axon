package axon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseLessonsKeepsWellFormedLinesOnly(t *testing.T) {
	got := parseLessons("Here you go:\n- rule | contract-before-code | Write the acceptance checks before any code so the end check has a target.\nlesson | x | too short\nfoo | bar | not a valid kind at all here\nlesson | test-at-real-speed | Run the gameplay test at real frame rate, not a stepped hook, before claiming it plays.\nNONE")
	if len(got) != 2 || got[0].Key != "contract-before-code" || got[1].Kind != "lesson" {
		t.Fatalf("got %+v", got)
	}
}

func TestRequiredReviewIsNotCappedAtTwo(t *testing.T) {
	a := &Agent{}
	if a.crew().reviewLimit() != 2 {
		t.Fatal("advice review should nudge twice")
	}
	a.settings.Review.Required = true
	if a.crew().reviewLimit() <= 2 {
		t.Fatal("required review gave up after two notes")
	}
}

func TestVerdictScoresAppliedMemory(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "CONTRACT.md"), []byte("# C\n## Applied Memory\n- M1796249158288 no 3d\n## Out of scope\nM9999999 not this\n"), 0644)
	if got := appliedMemory(filepath.Join(dir, "CONTRACT.md")); len(got) != 1 || got[0] != "M1796249158288" {
		t.Fatalf("applied = %v", got)
	}
	m, _ := OpenMemory(testMemory(filepath.Join(dir, "m.jsonl")), nil)
	r, _ := m.Add(context.Background(), MemoryRecord{Kind: "lesson", Key: "k", Text: "a lesson worth keeping here", Source: "brother"})
	for i := 0; i < 4; i++ {
		m.Score(context.Background(), r.ID, -0.15)
	}
	if m.recs[r.ID].Status != "disputed" {
		t.Fatalf("failing memory not retired: %+v", m.recs[r.ID])
	}
}

func TestVerdictSkipsCouncilRepliesWithoutVerdict(t *testing.T) {
	s := &Session{}
	add := func(id, out string) {
		tc := ToolCall{ID: id}
		tc.Function.Name, tc.Function.Arguments = "mentor__council", `{"prompt":"x"}`
		s.Messages = append(s.Messages, Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}, Msg{Role: "tool", ToolCallID: id, Content: out})
	}
	add("1", "# Frontier Council — 3/3 Brothers Responded\nPASS. All good.")
	add("2", "# Frontier Council — 1/1 Brothers Responded\nI'm having a hard time fulfilling your request.")
	if v, _ := reviewsOf(s).lastVerdict(); v != 1 {
		t.Fatalf("verdict %d, want the earlier PASS", v)
	}
}

func councilSays(s *Session, id, out string) {
	tc := ToolCall{ID: id}
	tc.Function.Name, tc.Function.Arguments = "mentor__council", `{"prompt":"x"}`
	s.Messages = append(s.Messages, Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}, Msg{Role: "tool", ToolCallID: id, Content: out})
}

func TestAVerdictThatCountsNoFailuresIsAPass(t *testing.T) {
	for said, want := range map[string]int{
		"PASS. 12 passed, 0 FAILED.":      1,
		"PASS: no checks failed.":         1,
		"Check 1 PASS\nCheck 2 FAIL":      -1,
		"PASS on layout. 1 failed check.": -1,
		"No, FAIL.":                       -1,
	} {
		s := &Session{Messages: []Msg{{Role: "user", Content: "build it"}}}
		councilSays(s, "1", "# Frontier Council — 1/1 Brothers Responded\n"+said)
		if got, _ := reviewsOf(s).lastVerdict(); got != want {
			t.Errorf("%q: verdict %d, want %d", said, got, want)
		}
	}
}

func TestAVerdictBelongsToTheTurnItWasGivenIn(t *testing.T) {
	s := &Session{Messages: []Msg{{Role: "user", Content: "build it"}}}
	councilSays(s, "1", "# Frontier Council — 1/1 Brothers Responded\nFAIL")
	s.Messages = append(s.Messages, Msg{Role: "assistant", Content: "sorry"}, Msg{Role: "user", Content: "what time is it"}, Msg{Role: "assistant", Content: "noon"})
	if got, _ := reviewsOf(s).lastVerdict(); got != 0 {
		t.Fatalf("an old review judged a new turn: %d", got)
	}
}
