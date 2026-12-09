package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorldCmdFlagsAndRun(t *testing.T) {
	// Point XDG_CONFIG_HOME / HOME to temp dir so worldCmd doesn't touch real user data
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("APPDATA", filepath.Join(tmp, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	_ = os.MkdirAll(filepath.Join(tmp, "data"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "config", "axon"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "config", "axon", ".env"), []byte("OPENROUTER_API_KEY=sk-test\n"), 0o600)
	_ = os.WriteFile(filepath.Join(tmp, "config", "axon", "axon.yaml"), []byte("providers:\n  openrouter:\n    base_url: https://openrouter.ai/api/v1\n    api_key: $OPENROUTER_API_KEY\n    models:\n      test/model: {}\n"), 0o644)

	if err := worldCmd([]string{"-json"}); err != nil {
		t.Fatalf("worldCmd -json: %v", err)
	}
	if err := worldCmd([]string{"nonexistent-project-query"}); err != nil {
		t.Fatalf("worldCmd query: %v", err)
	}
	if err := worldCmd([]string{}); err != nil {
		t.Fatalf("worldCmd default: %v", err)
	}
	if err := worldCmd([]string{"-bogus-flag"}); err == nil {
		t.Fatalf("expected error for unknown flag")
	}
}
