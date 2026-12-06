package axon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fresh session's first request names the workspace root. Without it a
// small model guessed a path (/c/Users/user/project) and worked outside the
// repository (eval web-3d-game, 2026-12-02).
func TestNewSessionCarriesTheWorkspaceBrief(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cfg := noToolsConfig(t)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	sys := a.session.Messages[0].Content
	if !strings.Contains(sys, "# Workspace") || !strings.Contains(sys, "Root: ") {
		t.Fatalf("no workspace brief in the system prompt:\n%s", sys[max(0, len(sys)-400):])
	}
}

func TestNewSessionEmptyWorkspaceCarriesWorkspaceBrief(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cfg := noToolsConfig(t)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	sys := a.session.Messages[0].Content
	if !strings.Contains(sys, "# Workspace") || !strings.Contains(sys, "Empty directory") {
		t.Fatalf("empty workspace brief missing:\n%s", sys[max(0, len(sys)-400):])
	}
}

func TestWorkspaceBriefListsSmallSubdirFilesInline(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "core"), 0o755)
	os.WriteFile(filepath.Join(dir, "core", "curves.js"), []byte(""), 0o644)
	os.WriteFile(filepath.Join(dir, "core", "timeline.js"), []byte(""), 0o644)
	brief := workspaceBrief(dir)
	if !strings.Contains(brief, "core/ (curves.js, timeline.js)") {
		t.Fatalf("expected inline subdir file list, got:\n%s", brief)
	}
}
