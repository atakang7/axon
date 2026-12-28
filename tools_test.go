package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
