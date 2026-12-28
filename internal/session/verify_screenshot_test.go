package session

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
)

func mkCall(id, name, args string) model.ToolCall {
	var tc model.ToolCall
	tc.ID = id
	tc.Function.Name = name
	tc.Function.Arguments = args
	return tc
}

func TestVerificationAcceptsCleanScreenshot(t *testing.T) {
	s := &Session{
		Messages: []model.Msg{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "build a 3d scene"},
			{Role: "assistant", ToolCalls: []model.ToolCall{mkCall("w1", "write_file", `{"path":"index.html","content":"<html/>"}`)}},
			{Role: "tool", ID: "m1", ToolCallID: "w1", ToolName: "write_file", Content: "saved index.html"},
			{Role: "assistant", ToolCalls: []model.ToolCall{mkCall("s1", "screenshot", `{"target":"index.html"}`)}},
			{Role: "tool", ID: "m2", ToolCallID: "s1", ToolName: "screenshot", Content: `{"url":"http://127.0.0.1:1234/index.html","results":[{"viewport":"desktop 1280x800","file":"desktop.png","loaded":true,"problems":[]}]}`},
		},
	}
	v := s.Verification()
	if v.State != "verified" {
		t.Fatalf("verification state = %q, want verified", v.State)
	}
}

func TestVerificationFlagsScreenshotWithProblems(t *testing.T) {
	s := &Session{
		Messages: []model.Msg{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "build a 3d scene"},
			{Role: "assistant", ToolCalls: []model.ToolCall{mkCall("w1", "write_file", `{"path":"index.html","content":"<html/>"}`)}},
			{Role: "tool", ID: "m1", ToolCallID: "w1", ToolName: "write_file", Content: "saved index.html"},
			{Role: "assistant", ToolCalls: []model.ToolCall{mkCall("s1", "screenshot", `{"target":"index.html"}`)}},
			{Role: "tool", ID: "m2", ToolCallID: "s1", ToolName: "screenshot", Content: `{"url":"http://127.0.0.1:1234/index.html","results":[{"viewport":"desktop 1280x800","file":"desktop.png","loaded":true,"problems":["exception: Boom"]}]}`},
		},
	}
	v := s.Verification()
	if v.State != "failed" {
		t.Fatalf("verification state = %q, want failed", v.State)
	}
}
