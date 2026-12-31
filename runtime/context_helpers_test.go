package axon

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestSessionSave(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sess.json")
	s := &Session{ID: "s1", store: testFiles{}, name: path, Cwd: dir}
	s.Append(Msg{Role: "user", Content: "first"})
	s.Append(Msg{Role: "assistant", Content: "reply1"})
	s.Append(Msg{Role: "user", Content: "second"})
	s.Append(Msg{Role: "assistant", Content: "reply2"})

	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("saved session missing: %v", err)
	}
}

func TestCallGist(t *testing.T) {
	cases := []struct {
		u    toolUse
		m    Msg
		want string
	}{
		{toolUse{name: toolRead, args: map[string]any{}}, Msg{}, ""},
		{toolUse{name: toolRead, args: map[string]any{"path": "a.go", "offset": 10.0, "limit": 5.0}}, Msg{}, "read a.go lines 11-15"},
		{toolUse{name: toolRead, args: map[string]any{"path": "a.go", "offset": 10.0}}, Msg{}, "read a.go"},
		{toolUse{name: toolSearch, args: map[string]any{"pattern": "x"}}, Msg{}, "searched x in ."},
		{toolUse{name: toolSearch, args: map[string]any{"pattern": "x", "path": "src"}}, Msg{}, "searched x in src"},
		{toolUse{name: toolExec, args: map[string]any{"command": "go test"}}, Msg{Content: "exit_code: 1\nboom"}, "ran go test → exit 1"},
		{toolUse{name: toolExec, args: map[string]any{"command": "ls"}}, Msg{Content: "a\nb"}, "ran ls"},
		{toolUse{name: "other"}, Msg{}, ""},
	}
	for _, c := range cases {
		if got := callGist(c.u, c.m); got != c.want {
			t.Errorf("%s: %q, want %q", c.u.name, got, c.want)
		}
	}
}

func TestQuoteIndex(t *testing.T) {
	if got := quoteIndex("a b\tc", "b\tc"); got[0] != 2 {
		t.Error(got)
	}
	if got := quoteIndex("a b\t\tc", "b c"); got == nil || got[1] != 6 {
		t.Error(got)
	}
	if quoteIndex("abc", " ") != nil || quoteIndex("abc", "") != nil {
		t.Error("blank quote")
	}
}

func TestSaveErrors(t *testing.T) {
	dir := t.TempDir()
	save := func(s *Session) error { return s.Save() }
	if err := save(&Session{store: testFiles{}, name: filepath.Join(dir, "s.json"), Cost: math.NaN()}); err == nil {
		t.Error("unmarshalable session")
	}
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	if err := save(&Session{store: testFiles{}, name: filepath.Join(blocker, "x", "s.json")}); err == nil {
		t.Error("parent is a file")
	}
	if err := WriteFileAtomic(filepath.Join(dir, "missing", "f"), nil); err == nil {
		t.Error("no directory for the temp file")
	}
	p := filepath.Join(dir, "ro")
	os.WriteFile(p, []byte("x"), 0o444)
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	// only Windows refuses a rename over a read-only file
	if err := WriteFileAtomic(p, []byte("y")); err == nil && runtime.GOOS == "windows" {
		t.Error("read-only target")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".axon-write-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
	if !strings.HasSuffix(p, "ro") {
		t.Fail()
	}
}
