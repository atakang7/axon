package session

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
)

func TestCallGist(t *testing.T) {
	cases := []struct {
		u    ToolUse
		m    model.Msg
		want string
	}{
		{ToolUse{Name: tools.Read, Args: map[string]any{}}, model.Msg{}, ""},
		{ToolUse{Name: tools.Read, Args: map[string]any{"path": "a.go", "offset": 10.0, "limit": 5.0}}, model.Msg{}, "read a.go lines 11-15"},
		{ToolUse{Name: tools.Read, Args: map[string]any{"path": "a.go", "offset": 10.0}}, model.Msg{}, "read a.go"},
		{ToolUse{Name: tools.Search, Args: map[string]any{"pattern": "x"}}, model.Msg{}, "searched x in ."},
		{ToolUse{Name: tools.Search, Args: map[string]any{"pattern": "x", "path": "src"}}, model.Msg{}, "searched x in src"},
		{ToolUse{Name: tools.Exec, Args: map[string]any{"command": "go test"}}, model.Msg{Content: "exit_code: 1\nboom"}, "ran go test → exit 1"},
		{ToolUse{Name: tools.Exec, Args: map[string]any{"command": "ls"}}, model.Msg{Content: "a\nb"}, "ran ls"},
		{ToolUse{Name: "other"}, model.Msg{}, ""},
	}
	for _, c := range cases {
		if got := callGist(c.u, c.m); got != c.want {
			t.Errorf("%s: %q, want %q", c.u.Name, got, c.want)
		}
	}
}

func TestSaveSessionAtomicErrors(t *testing.T) {
	dir := t.TempDir()
	if err := (&Session{path: filepath.Join(dir, "s.json"), Cost: math.NaN()}).Save(); err == nil {
		t.Error("unmarshalable session")
	}
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	if err := (&Session{path: filepath.Join(blocker, "x", "s.json")}).Save(); err == nil {
		t.Error("parent is a file")
	}
	if err := tools.WriteFileAtomic(filepath.Join(dir, "missing", "f"), nil); err == nil {
		t.Error("no directory for the temp file")
	}
	p := filepath.Join(dir, "ro")
	os.WriteFile(p, []byte("x"), 0o444)
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	// only Windows refuses a rename over a read-only file
	if err := tools.WriteFileAtomic(p, []byte("y")); err == nil && runtime.GOOS == "windows" {
		t.Error("read-only target")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
	if !strings.HasSuffix(p, "ro") {
		t.Fail()
	}
}
