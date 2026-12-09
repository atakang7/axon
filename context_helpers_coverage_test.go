package axon

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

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
		{toolUse{name: toolExplore, args: map[string]any{"question": "where?"}}, Msg{}, "explore where?"},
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

func TestSaveSessionAtomicErrors(t *testing.T) {
	dir := t.TempDir()
	if err := saveSessionAtomic(&Session{path: filepath.Join(dir, "s.json"), Cost: math.NaN()}); err == nil {
		t.Error("unmarshalable session")
	}
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	if err := saveSessionAtomic(&Session{path: filepath.Join(blocker, "x", "s.json")}); err == nil {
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
