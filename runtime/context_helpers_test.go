package axon

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestSaveSessionAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sess.json")
	s := &Session{ID: "s1", path: path, Cwd: dir}
	s.Append(Msg{Role: "user", Content: "first"})
	s.Append(Msg{Role: "assistant", Content: "reply1"})
	s.Append(Msg{Role: "user", Content: "second"})
	s.Append(Msg{Role: "assistant", Content: "reply2"})

	if err := saveSessionAtomic(s); err != nil {
		t.Fatalf("saveSessionAtomic: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved session missing: %v", err)
	}
}
