package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
)

func TestUnresolvedToolFailures(t *testing.T) {
	s := newTestSession(t)
	s.Append(model.Msg{Role: "user", Content: "run tests"})
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{
			{ID: "c1", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test"}`}},
			{ID: "c2", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go vet"}`}},
		},
	})
	// c1 fails with leading space before exit_code
	s.Append(model.Msg{Role: "tool", ToolCallID: "c1", ToolName: tools.Exec, Content: "  exit_code: 1\nFAIL"})
	failC1 := s.Messages[len(s.Messages)-1].ID
	// c2 fails
	s.Append(model.Msg{Role: "tool", ToolCallID: "c2", ToolName: tools.Exec, Content: "exit_code: 2\nvet err"})
	failC2 := s.Messages[len(s.Messages)-1].ID

	// Now c1 succeeds with identical signature -> resolves failC1, leaves failC2 unresolved
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{
			{ID: "c3", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test"}`}},
		},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "c3", ToolName: tools.Exec, Content: "exit_code: 0\nPASS"})

	// Also append a synthetic failed tool message with empty ID — must not insert "" key
	s.Messages = append(s.Messages, model.Msg{Role: "tool", ToolName: tools.Read, Content: "err", ToolFailed: true})

	prot := UnresolvedToolFailures(s)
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
	s.Append(model.Msg{Role: "user", Content: "first"})
	s.Append(model.Msg{Role: "assistant", Content: "reply1"})
	s.Append(model.Msg{Role: "user", Content: "second"})
	s.Append(model.Msg{Role: "assistant", Content: "reply2"})

	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved session missing: %v", err)
	}
}
