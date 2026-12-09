package axon

import (
	"encoding/json"
	"strings"
	"testing"
)

func tcOf(name string, args map[string]any) ToolCall {
	var tc ToolCall
	tc.Function.Name = name
	b, _ := json.Marshal(args)
	tc.Function.Arguments = string(b)
	return tc
}

func TestReadWritePathsAndRepeatKey(t *testing.T) {
	u := toolUse{name: toolRead, args: map[string]any{"files": []any{
		map[string]any{"path": "a"}, map[string]any{"x": 1}, "junk", map[string]any{"path": "b"}}}}
	if got := readPaths(u); strings.Join(got, ",") != "a,b" {
		t.Error(got)
	}
	if repeatKey(u) != "" {
		t.Error("a multi-file read has no repeat key")
	}
	w := toolUse{name: toolWrite, args: map[string]any{"path": "top", "edits": []any{
		map[string]any{"content": "x"}, map[string]any{"path": "o"}, map[string]any{"path": "o"}, "junk"}}}
	if got := writePaths(w); strings.Join(got, ",") != "top,o" {
		t.Error(got)
	}
	if got := writePaths(toolUse{args: map[string]any{"edits": []any{map[string]any{}}}}); len(got) != 0 {
		t.Error("no path anywhere", got)
	}
	if repeatKey(toolUse{name: toolExec, args: map[string]any{"run_in_background": true}}) != "" {
		t.Error("background")
	}
	if !strings.HasPrefix(repeatKey(toolUse{name: toolSearch, args: map[string]any{"q": "x"}}), "search") {
		t.Error("search")
	}
	if repeatKey(toolUse{name: "other"}) != "" {
		t.Error("other")
	}
}

func TestStubCallArgs(t *testing.T) {
	long := strings.Repeat("y", 700)
	got := stubCallArgs(tcOf(toolExec, map[string]any{"command": long}))
	if !strings.Contains(got.Function.Arguments, "[700 characters]") {
		t.Error(got.Function.Arguments)
	}
	// long, but only through another field: the command is kept as is
	got = stubCallArgs(tcOf(toolExec, map[string]any{"command": "ls", "dir": long}))
	if !strings.Contains(got.Function.Arguments, `"command":"ls"`) {
		t.Error(got.Function.Arguments)
	}
	bad := ToolCall{}
	bad.Function.Name, bad.Function.Arguments = toolExec, "{"+long
	if stubCallArgs(bad) != bad {
		t.Error("bad json exec")
	}
	bad.Function.Name = toolWrite
	if stubCallArgs(bad) != bad {
		t.Error("bad json write")
	}
	big := strings.Repeat("z", 300)
	got = stubCallArgs(tcOf(toolEdit, map[string]any{"path": "f", "old_string": big, "new_string": "s",
		"edits": []any{map[string]any{"content": big, "old_str": "short"}, "junk"}}))
	a := got.Function.Arguments
	if !strings.Contains(a, `"old_string":"[300 characters]"`) || !strings.Contains(a, `"content":"[300 characters]"`) ||
		!strings.Contains(a, `"old_str":"short"`) || !strings.Contains(a, `"new_string":"s"`) {
		t.Error(a)
	}
	got = stubCallArgs(tcOf(toolWrite, map[string]any{"path": "f", "content": strings.Repeat("c", 700)}))
	if !strings.Contains(got.Function.Arguments, "700 characters written to f") {
		t.Error(got.Function.Arguments)
	}
}

func TestSummarizeWorkAndLine(t *testing.T) {
	s := &Session{Messages: []Msg{
		{ID: "u1", Role: "user", Content: "go"},
		{Role: "assistant"},
		{ID: "m1", Role: "system", Content: "[file x reverted]"},
		{ID: "m2", Role: "tool", ToolCallID: "w", ToolFailed: true},
		{ID: "m3", Role: "tool", ToolCallID: "x"},
		{ID: "m4", Role: "tool", ToolCallID: "x", ToolFailed: true},
		{ID: "m5", Role: "tool", ToolCallID: "x"},
		{ID: "m6", Role: "tool", ToolCallID: "y", ToolFailed: true},
	}, Trims: map[string]*Trim{"m3": {Note: "kept"}, "m4": {}}}
	uses := map[string]toolUse{
		"w": {name: toolWrite, args: map[string]any{"path": "f"}},
		"x": {name: toolExec, args: map[string]any{"command": "make"}},
		"y": {name: toolExec, args: map[string]any{"command": "test"}},
	}
	w := summarizeWork(s, 1, len(s.Messages), uses)
	if len(w.wrote) != 0 || len(w.failing) != 1 || !strings.Contains(w.failing[0], "test (#m6)") ||
		len(w.reverted) != 1 || len(w.notes) != 1 || w.first != "m1" || w.last != "m6" {
		t.Errorf("%+v", w)
	}
	line := w.line()
	for _, want := range []string{"ran make, test", "still failing", "reverted:", "notes: #m3 kept"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q missing %q", line, want)
		}
	}
	many := work{wrote: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}
	if !strings.Contains(many.line(), "(+1 more)") {
		t.Error(many.line())
	}
	if (work{}).line() != "no tool work" || (work{}).span() != "" {
		t.Error("empty work")
	}
	s.Runs = map[string]*RunNote{"u1": {Summary: "did it"}}
	note := historyNote(s, []run{{start: 0, end: len(s.Messages)}}, uses)
	if !strings.Contains(note, "#u1 #m1..m6") || !strings.Contains(note, "summary: did it") {
		t.Error(note)
	}
}
