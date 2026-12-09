package axon

import (
	"strings"
	"testing"
)

func TestIsCheckCommand(t *testing.T) {
	checks := []string{
		"go test ./...",
		"cd app && npm test",
		"pytest -q",
		"python3 script.py",
		"ls && cargo check",
	}
	for _, cmd := range checks {
		if !isCheckCommand(cmd) {
			t.Errorf("isCheckCommand(%q) = false, want true", cmd)
		}
	}

	trivial := []string{
		"ls -la",
		"cat main.go",
		"git status && git diff",
		"echo hello | wc -l",
		"pwd; head -n 5 README.md",
	}
	for _, cmd := range trivial {
		if isCheckCommand(cmd) {
			t.Errorf("isCheckCommand(%q) = true, want false", cmd)
		}
	}
}

func TestSessionVerificationLifecycle(t *testing.T) {
	s := newTestSession(t)
	s.Append(Msg{Role: "user", Content: "fix bug"})

	// No writes -> wrote == false
	if v := s.verification(); v.wrote {
		t.Fatalf("expected wrote=false before writes, got %+v", v)
	}

	// Write file -> unverified
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "w1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolWrite, Arguments: `{"path":"a.go"}`},
		}},
	})
	s.Append(Msg{Role: "tool", ToolCallID: "w1", ToolName: toolWrite, Content: "ok"})

	if v := s.verification(); !v.wrote || v.state != "unverified" {
		t.Fatalf("after write: got %+v, want unverified", v)
	}

	// Trivial command does not verify
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "e1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"git status"}`},
		}},
	})
	s.Append(Msg{Role: "tool", ToolCallID: "e1", ToolName: toolExec, Content: "exit_code: 0\nclean"})
	if v := s.verification(); v.state != "unverified" {
		t.Fatalf("trivial command should leave unverified, got %+v", v)
	}

	// Failing check -> failed
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "e2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(Msg{Role: "tool", ToolCallID: "e2", ToolName: toolExec, Content: "exit_code: 1\nFAIL"})
	if v := s.verification(); v.state != "failed" {
		t.Fatalf("failed check: got %+v, want failed", v)
	}

	// Passing check -> verified
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "e3",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(Msg{Role: "tool", ToolCallID: "e3", ToolName: toolExec, Content: "exit_code: 0\nPASS"})
	v := s.verification()
	if v.state != "verified" || v.evidence == "" {
		t.Fatalf("passing check: got %+v, want verified with evidence", v)
	}
	if note := v.note(); note != "" {
		t.Fatalf("verified note should be empty, got %q", note)
	}
	if sb := s.stateBlock(); !strings.Contains(sb, "passed") {
		t.Fatalf("stateBlock should mention passed: %q", sb)
	}
}
