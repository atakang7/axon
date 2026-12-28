package axon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
