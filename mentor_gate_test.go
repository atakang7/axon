package axon

import (
	"strings"
	"testing"
)

func tc(id, name, args string) ToolCall {
	var c ToolCall
	c.ID = id
	c.Type = "function"
	c.Function.Name = name
	c.Function.Arguments = args
	return c
}

func TestMentorGateFastLaneVsFrontierGate(t *testing.T) {
	// 1. Fast lane: 1 file edited, 0 failed checks, check passed -> no mentor gate.
	fast := &Session{
		Messages: []Msg{
			{Role: "user", Content: "fix typo in readme"},
			{Role: "assistant", ToolCalls: []ToolCall{
				tc("c1", "edit", `{"path":"README.md"}`),
				tc("c2", "exec", `{"command":"go test ./..."}`),
			}},
			{Role: "tool", ToolCallID: "c1", Content: "edited"},
			{Role: "tool", ToolCallID: "c2", Content: "exit_code: 0\nok"},
		},
	}
	if got := fast.mentorGateNote(false); got != "" {
		t.Fatalf("fast lane should not trigger mentor gate, got: %q", got)
	}

	// 2. Strict Council mode forces 3-judge check even on 1 file edit until checked.
	if got := fast.mentorGateNote(true); !strings.Contains(got, "Strict Council mode is active") {
		t.Fatalf("strict mode should require 3-judge check, got: %q", got)
	}

	// 3. Non-trivial gate: 3 distinct files edited without post-edit council call.
	multi := &Session{
		Messages: []Msg{
			{Role: "user", Content: "refactor auth across modules"},
			{Role: "assistant", ToolCalls: []ToolCall{
				tc("w1", "edit", `{"path":"a.go"}`),
				tc("w2", "edit", `{"path":"b.go"}`),
				tc("w3", "write_file", `{"path":"c.go"}`),
				tc("t1", "exec", `{"command":"go test ./..."}`),
			}},
			{Role: "tool", ToolCallID: "w1", Content: "ok"},
			{Role: "tool", ToolCallID: "w2", Content: "ok"},
			{Role: "tool", ToolCallID: "w3", Content: "ok"},
			{Role: "tool", ToolCallID: "t1", Content: "exit_code: 0\nPASS"},
		},
	}
	if got := multi.mentorGateNote(false); !strings.Contains(got, "non-trivial change (3 file(s) edited") {
		t.Fatalf("expected complexity gate on 3 files, got: %q", got)
	}

	// Once council runs after the last write, gate clears.
	multi.Messages = append(multi.Messages,
		Msg{Role: "assistant", ToolCalls: []ToolCall{
			tc("m1", "council", `{"prompt":"check for real bugs"}`),
		}},
		Msg{Role: "tool", ToolCallID: "m1", Content: "# Frontier Council — 3/3 Brothers Responded\nLGTM"},
	)
	if got := multi.mentorGateNote(false); got != "" {
		t.Fatalf("expected gate to clear after post-edit mentor_consult, got: %q", got)
	}

	// A subsequent edit invalidates the earlier mentor approval.
	multi.Messages = append(multi.Messages,
		Msg{Role: "assistant", ToolCalls: []ToolCall{
			tc("w4", "edit", `{"path":"c.go"}`),
		}},
		Msg{Role: "tool", ToolCallID: "w4", Content: "ok"},
	)
	if got := multi.mentorGateNote(false); got == "" {
		t.Fatal("expected gate to re-arm after new edit post-verification")
	}

	// 4. Repeated failed checks (>=2) trigger Frontier gate even on 1 file.
	struggling := &Session{
		Messages: []Msg{
			{Role: "user", Content: "fix race condition"},
			{Role: "assistant", ToolCalls: []ToolCall{
				tc("w1", "edit", `{"path":"worker.go"}`),
				tc("t1", toolExec, `{"command":"go test ./..."}`),
				tc("t2", toolExec, `{"command":"go test ./..."}`),
				tc("t3", toolExec, `{"command":"go test ./..."}`),
			}},
			{Role: "tool", ToolCallID: "w1", Content: "ok"},
			{Role: "tool", ToolCallID: "t1", Content: "exit_code: 1\nFAIL"},
			{Role: "tool", ToolCallID: "t2", Content: "exit_code: 1\nFAIL"},
			{Role: "tool", ToolCallID: "t3", Content: "exit_code: 0\nPASS"},
		},
	}
	if got := struggling.mentorGateNote(false); !strings.Contains(got, "2 failed check(s)") {
		t.Fatalf("expected gate after 2 failed checks, got: %q", got)
	}
}
