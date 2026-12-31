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

func TestSessionVerificationBackgroundedCheck(t *testing.T) {
	s := newTestSession(t)
	s.Append(Msg{Role: "user", Content: "implement feature"})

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

	// Check command auto-backgrounded after 10s -> must NOT be marked failed
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "e1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test ./..."}`},
		}},
	})
	s.Append(Msg{
		Role:       "tool",
		ToolCallID: "e1",
		ToolName:   toolExec,
		Content:    "$ go test ./...\n[moved to background after 10 s: still running as bash_7]\nnext: call bash_output(bash_7)",
	})
	if v := s.verification(); v.state != "unverified" {
		t.Fatalf("running background check should stay unverified, got %+v", v)
	}

	// Polling while still running -> stays unverified
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "o1",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolBashOutput, Arguments: `{"shell_id":"bash_7"}`},
		}},
	})
	s.Append(Msg{
		Role:       "tool",
		ToolCallID: "o1",
		ToolName:   toolBashOutput,
		Content:    "shell_id: bash_7\nstatus: running\n(no new output)",
	})
	if v := s.verification(); v.state != "unverified" {
		t.Fatalf("still-running bash_output should stay unverified, got %+v", v)
	}

	// Final bash_output with exit 0 -> verified!
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "o2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolBashOutput, Arguments: `{"shell_id":"bash_7"}`},
		}},
	})
	s.Append(Msg{
		Role:       "tool",
		ToolCallID: "o2",
		ToolName:   toolBashOutput,
		Content:    "shell_id: bash_7\nstatus: exited (exit 0)\n---\nok\twalsse/internal/broker\t4.1s",
	})
	if v := s.verification(); v.state != "verified" || v.command != "go test ./..." {
		t.Fatalf("background check exited 0 should verify, got %+v", v)
	}
	if sb := s.stateBlock(); !strings.Contains(sb, "passed") {
		t.Fatalf("stateBlock should report passed after background exit 0: %q", sb)
	}

	// Background check that exits non-zero -> failed
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "e2",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolExec, Arguments: `{"command":"go test ./pkg"}`},
		}},
	})
	s.Append(Msg{
		Role:       "tool",
		ToolCallID: "e2",
		ToolName:   toolExec,
		Content:    "$ go test ./pkg\n[moved to background after 10 s: still running as bash_8]",
	})
	s.Append(Msg{
		Role: "assistant",
		ToolCalls: []ToolCall{{
			ID: "o3",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: toolBashOutput, Arguments: `{"shell_id":"bash_8"}`},
		}},
	})
	s.Append(Msg{
		Role:       "tool",
		ToolCallID: "o3",
		ToolName:   toolBashOutput,
		Content:    "shell_id: bash_8\nstatus: exited (exit 1)\n---\nFAIL",
	})
	if v := s.verification(); v.state != "failed" {
		t.Fatalf("background check exited 1 should fail, got %+v", v)
	}
}

func mkCall(id, name, args string) ToolCall {
	var tc ToolCall
	tc.ID = id
	tc.Function.Name = name
	tc.Function.Arguments = args
	return tc
}

func TestVerificationAcceptsCleanScreenshot(t *testing.T) {
	s := &Session{
		Messages: []Msg{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "build a 3d scene"},
			{Role: "assistant", ToolCalls: []ToolCall{mkCall("w1", "write_file", `{"path":"index.html","content":"<html/>"}`)}},
			{Role: "tool", ID: "m1", ToolCallID: "w1", ToolName: "write_file", Content: "saved index.html"},
			{Role: "assistant", ToolCalls: []ToolCall{mkCall("s1", "screenshot", `{"target":"index.html"}`)}},
			{Role: "tool", ID: "m2", ToolCallID: "s1", ToolName: "screenshot", Content: `{"url":"http://127.0.0.1:1234/index.html","results":[{"viewport":"desktop 1280x800","file":"desktop.png","loaded":true,"problems":[]}]}`},
		},
	}
	v := s.verification()
	if v.state != "verified" {
		t.Fatalf("verification state = %q, want verified", v.state)
	}
}

func TestVerificationFlagsScreenshotWithProblems(t *testing.T) {
	s := &Session{
		Messages: []Msg{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "build a 3d scene"},
			{Role: "assistant", ToolCalls: []ToolCall{mkCall("w1", "write_file", `{"path":"index.html","content":"<html/>"}`)}},
			{Role: "tool", ID: "m1", ToolCallID: "w1", ToolName: "write_file", Content: "saved index.html"},
			{Role: "assistant", ToolCalls: []ToolCall{mkCall("s1", "screenshot", `{"target":"index.html"}`)}},
			{Role: "tool", ID: "m2", ToolCallID: "s1", ToolName: "screenshot", Content: `{"url":"http://127.0.0.1:1234/index.html","results":[{"viewport":"desktop 1280x800","file":"desktop.png","loaded":true,"problems":["exception: Boom"]}]}`},
		},
	}
	v := s.verification()
	if v.state != "failed" {
		t.Fatalf("verification state = %q, want failed", v.state)
	}
}
