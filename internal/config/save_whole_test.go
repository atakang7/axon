package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Saving a setting never leaves half a config, and keeps a link a link.
func TestSavingTheConfigReplacesItWhole(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "mine.yaml"), filepath.Join(dir, "axon.yaml")
	if err := os.WriteFile(real, []byte("# mine\nmodel: a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	t.Setenv("AXON_CONFIG", link)
	before, err := os.Stat(real)
	if err != nil || !os.SameFile(before, before) { // Windows looks up which file it is only when asked
		t.Fatal(err)
	}
	if err := editUserConfig(func(root *yaml.Node) { root.Content[0].Content[1].Value = "b" }); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(real)
	if err != nil || os.SameFile(before, after) {
		t.Errorf("the file was written over in place: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v", err)
	}
	if got, _ := os.ReadFile(real); !strings.Contains(string(got), "# mine") || !strings.Contains(string(got), "model: b") {
		t.Errorf("saved %q", got)
	}
}
