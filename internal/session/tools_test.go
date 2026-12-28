package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/tools"
)

func newTestSession(t *testing.T) *Session {
	t.Helper()
	t.Setenv("AXON_SESSION_PATH", filepath.Join(t.TempDir(), "session.json"))
	return OpenOrNew("")
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGitBashPathsResolveOnWindows(t *testing.T) {
	cases := map[string]string{
		"/c/Users/you/projects/x.js": `C:\Users\you\projects\x.js`,
		"/d":                         `D:\`,
		"/c/":                        `C:\`,
		"/tmp/x":                     "/tmp/x", // not a drive: unchanged
		`C:\already\windows`:         `C:\already\windows`,
		"relative/path":              "relative/path",
	}
	for in, want := range cases {
		if got := msysPath(in, "windows"); got != want {
			t.Errorf("msysPath(%q) = %q, want %q", in, got, want)
		}
	}
	if got := msysPath("/c/Users", "linux"); got != "/c/Users" {
		t.Errorf("non-Windows paths must not change: %q", got)
	}
}

func TestVerificationNeedsACheckAfterTheLastChange(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix it")
	b.call(tools.Edit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if v := b.s.Verification(); !v.Wrote || v.State != "unverified" || v.Note() == "" {
		t.Fatalf("after an edit: %+v", v)
	}
	b.call(tools.Exec, map[string]any{"command": "ls && cat a.go"}, "exit_code: 0\na.go", false)
	if v := b.s.Verification(); v.State != "unverified" {
		t.Fatalf("looking is not checking: %+v", v)
	}
	b.call(tools.Exec, map[string]any{"command": "go test ./..."}, "exit_code: 1\nFAIL", false)
	if v := b.s.Verification(); v.State != "failed" || !strings.Contains(v.Note(), "failed") {
		t.Fatalf("a failing check: %+v", v)
	}
	b.call(tools.Exec, map[string]any{"command": "cd pkg && go test ./..."}, "exit_code: 0\nok", false)
	if v := b.s.Verification(); v.State != "verified" || v.Note() != "" {
		t.Fatalf("a passing check: %+v", v)
	}
	if !strings.Contains(b.s.StateBlock(), "passed") {
		t.Fatalf("state block: %s", b.s.StateBlock())
	}
}

func TestAChangeIsTakenBackByteForByte(t *testing.T) {
	s, dir := newTestSession(t), t.TempDir()
	if err := s.SetCwd(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "a.txt")
	was := "one\r\ntwo\r\nno newline at the end"
	if err := os.WriteFile(p, []byte(was), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.EditTool(s).Fn(context.Background(), mustJSON(t, map[string]any{"path": "a.txt", "old_string": "one\ntwo", "new_string": "1\n2"})); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "1\r\n2\r\nno newline at the end" {
		t.Errorf("holds %q", b)
	}
	if info, _ := os.Stat(p); runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("a program is no longer one: %v", info.Mode())
	}
	e, ok := s.Undo()
	if !ok || e.Before != was {
		t.Errorf("remembers %+v", e)
	}
}
