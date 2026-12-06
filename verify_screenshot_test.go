package axon

import "testing"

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
