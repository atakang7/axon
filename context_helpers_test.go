package axon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGroundQuoteAndCap(t *testing.T) {
	src := "func hello(a int,\n\tb string) error {\n\treturn nil\n}\n"

	// Exact match
	got, ok := groundQuote(src, "return nil")
	if !ok || got != "return nil" {
		t.Fatalf("exact match = (%q, %v)", got, ok)
	}

	// Whitespace-normalized match returns exact source slice
	got, ok = groundQuote(src, "func hello(a int, b string) error {")
	if !ok || !strings.Contains(got, "\n\tb string") {
		t.Fatalf("ws-normalized match = (%q, %v)", got, ok)
	}

	// Missing quote
	if _, ok := groundQuote(src, "does not exist"); ok {
		t.Fatalf("expected false for missing quote")
	}

	// Exact match exceeding 600 runes must be rejected
	longQuote := strings.Repeat("a", 601)
	if _, ok := groundQuote(longQuote, longQuote); ok {
		t.Fatalf("expected >600 rune exact quote to be rejected")
	}
}

func TestUnresolvedToolFailures(t *testing.T) {
	s := newTestSession(t)
	s.Append(Msg{Role: "user", Content: "run tests"})
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{
			{ID: "c1", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test"}`}},
			{ID: "c2", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go vet"}`}},
		},
	})
	// c1 fails with leading space before exit_code
	s.Append(Msg{Role: "tool", ToolCallID: "c1", ToolName: toolExec, Content: "  exit_code: 1\nFAIL"})
	failC1 := s.Messages[len(s.Messages)-1].ID
	// c2 fails
	s.Append(Msg{Role: "tool", ToolCallID: "c2", ToolName: toolExec, Content: "exit_code: 2\nvet err"})
	failC2 := s.Messages[len(s.Messages)-1].ID

	// Now c1 succeeds with identical signature -> resolves failC1, leaves failC2 unresolved
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{
			{ID: "c3", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test"}`}},
		},
	})
	s.Append(Msg{Role: "tool", ToolCallID: "c3", ToolName: toolExec, Content: "exit_code: 0\nPASS"})

	// Also append a synthetic failed tool message with empty ID — must not insert "" key
	s.Messages = append(s.Messages, Msg{Role: "tool", ToolName: toolRead, Content: "err", ToolFailed: true})

	prot := unresolvedToolFailures(s)
	if prot[failC1] {
		t.Errorf("resolved failure %s should not be protected", failC1)
	}
	if !prot[failC2] {
		t.Errorf("unresolved failure %s should be protected", failC2)
	}
	if prot[""] {
		t.Errorf("empty ID should never be added to protected map")
	}
}

func TestProtectedIDsAndSaveSessionAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sess.json")
	s := &Session{ID: "s1", path: path, Cwd: dir}
	s.Append(Msg{Role: "user", Content: "first"})
	s.Append(Msg{Role: "assistant", Content: "reply1"})
	s.Append(Msg{Role: "user", Content: "second"})
	u2 := s.Messages[len(s.Messages)-1].ID
	s.Append(Msg{Role: "assistant", Content: "reply2"})
	a2 := s.Messages[len(s.Messages)-1].ID

	prot := protectedIDs(s)
	if !prot[u2] || !prot[a2] {
		t.Fatalf("newest user (%s) and assistant (%s) must be protected: %+v", u2, a2, prot)
	}

	if err := saveSessionAtomic(s); err != nil {
		t.Fatalf("saveSessionAtomic: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved session missing: %v", err)
	}
}
