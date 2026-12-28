package session

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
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
		if !IsCheckCommand(cmd) {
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
		if IsCheckCommand(cmd) {
			t.Errorf("isCheckCommand(%q) = true, want false", cmd)
		}
	}
}

func TestSessionVerificationLifecycle(t *testing.T) {
	s := newTestSession(t)
	s.Append(model.Msg{Role: "user", Content: "fix bug"})

	// No writes -> wrote == false
	if v := s.Verification(); v.Wrote {
		t.Fatalf("expected wrote=false before writes, got %+v", v)
	}

	// Write file -> unverified
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "w1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Write, Arguments: `{"path":"a.go"}`},
		}},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "w1", ToolName: tools.Write, Content: "ok"})

	if v := s.Verification(); !v.Wrote || v.State != "unverified" {
		t.Fatalf("after write: got %+v, want unverified", v)
	}

	// Trivial command does not verify
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "e1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"git status"}`},
		}},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "e1", ToolName: tools.Exec, Content: "exit_code: 0\nclean"})
	if v := s.Verification(); v.State != "unverified" {
		t.Fatalf("trivial command should leave unverified, got %+v", v)
	}

	// Failing check -> failed
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "e2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "e2", ToolName: tools.Exec, Content: "exit_code: 1\nFAIL"})
	if v := s.Verification(); v.State != "failed" {
		t.Fatalf("failed check: got %+v, want failed", v)
	}

	// Passing check -> verified
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "e3",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "e3", ToolName: tools.Exec, Content: "exit_code: 0\nPASS"})
	v := s.Verification()
	if v.State != "verified" || v.evidence == "" {
		t.Fatalf("passing check: got %+v, want verified with evidence", v)
	}
	if note := v.Note(); note != "" {
		t.Fatalf("verified note should be empty, got %q", note)
	}
	if sb := s.StateBlock(); !strings.Contains(sb, "passed") {
		t.Fatalf("stateBlock should mention passed: %q", sb)
	}
}

func TestSessionVerificationBackgroundedCheck(t *testing.T) {
	s := newTestSession(t)
	s.Append(model.Msg{Role: "user", Content: "implement feature"})

	// Write file -> unverified
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "w1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Write, Arguments: `{"path":"a.go"}`},
		}},
	})
	s.Append(model.Msg{Role: "tool", ToolCallID: "w1", ToolName: tools.Write, Content: "ok"})

	// Check command auto-backgrounded after 10s -> must NOT be marked failed
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "e1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(model.Msg{
		Role:       "tool",
		ToolCallID: "e1",
		ToolName:   tools.Exec,
		Content:    "$ go test ./...\n[moved to background after 10 s: still running as bash_7]\nnext: call bash_output(bash_7)",
	})
	if v := s.Verification(); v.State != "unverified" {
		t.Fatalf("running background check should stay unverified, got %+v", v)
	}

	// Polling while still running -> stays unverified
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "o1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.BashOutput, Arguments: `{"shell_id":"bash_7"}`},
		}},
	})
	s.Append(model.Msg{
		Role:       "tool",
		ToolCallID: "o1",
		ToolName:   tools.BashOutput,
		Content:    "shell_id: bash_7\nstatus: running\n(no new output)",
	})
	if v := s.Verification(); v.State != "unverified" {
		t.Fatalf("still-running bash_output should stay unverified, got %+v", v)
	}

	// Final bash_output with exit 0 -> verified!
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "o2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.BashOutput, Arguments: `{"shell_id":"bash_7"}`},
		}},
	})
	s.Append(model.Msg{
		Role:       "tool",
		ToolCallID: "o2",
		ToolName:   tools.BashOutput,
		Content:    "shell_id: bash_7\nstatus: exited (exit 0)\n---\nok\twalsse/internal/broker\t4.1s",
	})
	if v := s.Verification(); v.State != "verified" || v.command != "go test ./..." {
		t.Fatalf("background check exited 0 should verify, got %+v", v)
	}
	if sb := s.StateBlock(); !strings.Contains(sb, "passed") {
		t.Fatalf("stateBlock should report passed after background exit 0: %q", sb)
	}

	// Background check that exits non-zero -> failed
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "e2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.Exec, Arguments: `{"command":"go test ./pkg"}`},
		}},
	})
	s.Append(model.Msg{
		Role:       "tool",
		ToolCallID: "e2",
		ToolName:   tools.Exec,
		Content:    "$ go test ./pkg\n[moved to background after 10 s: still running as bash_8]",
	})
	s.Append(model.Msg{
		Role: "assistant",
		ToolCalls: []model.ToolCall{{
			ID: "o3",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: tools.BashOutput, Arguments: `{"shell_id":"bash_8"}`},
		}},
	})
	s.Append(model.Msg{
		Role:       "tool",
		ToolCallID: "o3",
		ToolName:   tools.BashOutput,
		Content:    "shell_id: bash_8\nstatus: exited (exit 1)\n---\nFAIL",
	})
	if v := s.Verification(); v.State != "failed" {
		t.Fatalf("background check exited 1 should fail, got %+v", v)
	}
}
