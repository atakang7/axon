package axon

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
	return LoadOrCreateSessionAt("")
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type dirWS string

func (d dirWS) Dir() string                    { return string(d) }
func (d dirWS) ResolvePath(p string) string    { return filepath.Join(string(d), p) }
func (d dirWS) RecordEdit(path, before string) {}

func TestReadOfTextAlreadyInViewReturnsAPointer(t *testing.T) {
	a := &Agent{session: &Session{}}
	body := strings.Repeat("line of the file\n", 40)
	a.session.Append(Msg{Role: "system", Content: "sys"})
	a.session.Append(Msg{Role: "user", Content: "go"})
	a.session.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Type: "function"}}})
	a.session.Append(Msg{Role: "tool", ToolCallID: "c1", ToolName: toolRead, Content: body})
	last := &a.session.Messages[len(a.session.Messages)-1]
	last.Content = "[#" + last.ID + "]\n" + body

	got := a.dedupRead(Msg{Role: "tool", ToolName: toolRead, Content: body})
	if !strings.Contains(got.Content, "unchanged") || !strings.Contains(got.Content, "#"+last.ID) {
		t.Fatalf("repeat read not deduplicated: %q", got.Content)
	}
	other := a.dedupRead(Msg{Role: "tool", ToolName: toolRead, Content: body + "changed\n"})
	if other.Content != body+"changed\n" {
		t.Fatal("a different text must pass through")
	}
}

func TestWorkspaceBriefNamesCommandsAndInstructions(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0644)
	os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"scripts":{"test":"vitest run"}}`), 0644)
	os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("Run make check before you finish.\n"), 0644)
	os.MkdirAll(filepath.Join(root, "src"), 0755)
	brief := workspaceBrief(root)
	for _, want := range []string{"src/ (0)", "go test ./...", "npm run test (vitest run)", "AGENTS.md", "Run make check"} {
		if !strings.Contains(brief, want) {
			t.Fatalf("brief lacks %q:\n%s", want, brief)
		}
	}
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
	b.call(toolEdit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if v := b.s.verification(); !v.wrote || v.state != "unverified" || v.note() == "" {
		t.Fatalf("after an edit: %+v", v)
	}
	b.call(toolExec, map[string]any{"command": "ls && cat a.go"}, "exit_code: 0\na.go", false)
	if v := b.s.verification(); v.state != "unverified" {
		t.Fatalf("looking is not checking: %+v", v)
	}
	b.call(toolExec, map[string]any{"command": "go test ./..."}, "exit_code: 1\nFAIL", false)
	if v := b.s.verification(); v.state != "failed" || !strings.Contains(v.note(), "failed") {
		t.Fatalf("a failing check: %+v", v)
	}
	b.call(toolExec, map[string]any{"command": "cd pkg && go test ./..."}, "exit_code: 0\nok", false)
	if v := b.s.verification(); v.state != "verified" || v.note() != "" {
		t.Fatalf("a passing check: %+v", v)
	}
	if !strings.Contains(b.s.stateBlock(), "passed") {
		t.Fatalf("state block: %s", b.s.stateBlock())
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

func TestWhatIsNoPictureIsRefused(t *testing.T) {
	dir := t.TempDir()
	vi := ViewImageTool(dirWS(dir))

	// non-image renamed .png -> refused
	os.WriteFile(filepath.Join(dir, "fake.png"), []byte("not a png at all"), 0644)
	if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "fake.png"})); err == nil {
		t.Fatal("expected refusal for fake.png")
	}

	// missing / folder -> refused
	if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "missing.png"})); err == nil {
		t.Fatal("expected refusal for missing file")
	}
	os.MkdirAll(filepath.Join(dir, "imgdir"), 0755)
	if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "imgdir"})); err == nil {
		t.Fatal("expected refusal for folder")
	}
}

// The two lists of limits, the settings' and the tools' own, are the same.
func TestTheToolsLimitsAreTheSettings(t *testing.T) {
	if DefaultLimits() != tools.DefaultLimits() {
		t.Errorf("settings %+v, tools %+v", DefaultLimits(), tools.DefaultLimits())
	}
}
