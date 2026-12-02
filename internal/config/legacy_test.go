package config

import (
	"os"
	"path/filepath"
	"testing"
)

// An install from before the rename keeps its ~/.config/cortex directory.
func TestUserDirFallsBackToLegacyCortexDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	if got, want := UserDir(), filepath.Join(home, "axon"); got != want {
		t.Fatalf("fresh install: got %s, want %s", got, want)
	}
	if err := os.MkdirAll(filepath.Join(home, "cortex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := UserDir(), filepath.Join(home, "cortex"); got != want {
		t.Fatalf("legacy install: got %s, want %s", got, want)
	}
	if err := os.MkdirAll(filepath.Join(home, "axon"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := UserDir(), filepath.Join(home, "axon"); got != want {
		t.Fatalf("both present: got %s, want %s", got, want)
	}
}
