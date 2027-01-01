package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveContextLimitRoundTripsThroughLoad(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("APPDATA", tmp)

	if err := SaveModel("openrouter", "test/model"); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}

	// Negative limit is rejected
	if err := SaveContextLimit(-1); err == nil {
		t.Fatalf("expected error for negative context_limit")
	}

	// Save 100000 and verify Load() parses it back as *int (not !!str)
	if err := SaveContextLimit(100000); err != nil {
		t.Fatalf("SaveContextLimit(100000): %v", err)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load after SaveContextLimit(100000): %v", err)
	}
	if cfg.ContextLimit == nil || *cfg.ContextLimit != 100000 {
		t.Fatalf("loaded ContextLimit = %v, want 100000", cfg.ContextLimit)
	}

	// Save 0 ("no ceiling") and verify Load() preserves explicit 0
	if err := SaveContextLimit(0); err != nil {
		t.Fatalf("SaveContextLimit(0): %v", err)
	}
	cfg0, err := Load("")
	if err != nil {
		t.Fatalf("Load after SaveContextLimit(0): %v", err)
	}
	if cfg0.ContextLimit == nil || *cfg0.ContextLimit != 0 {
		t.Fatalf("loaded ContextLimit = %v, want 0", cfg0.ContextLimit)
	}
}

func TestResolveSystemPromptTildeAndWindowsPaths(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	promptFile := filepath.Join(tmp, "my_prompt.md")
	if err := os.WriteFile(promptFile, []byte("You are a test prompt."), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := resolveSystemPrompt("~/my_prompt.md")
	if err != nil {
		t.Fatalf("resolveSystemPrompt(~/...): %v", err)
	}
	if got != "You are a test prompt." {
		t.Fatalf("got %q, want file contents", got)
	}

	if !looksLikePath(`C:\prompts\agent`) {
		t.Errorf("looksLikePath should recognize Windows drive path")
	}
	if !looksLikePath(`.\prompt`) || !looksLikePath(`..\prompt`) {
		t.Errorf("looksLikePath should recognize Windows relative paths")
	}
	if looksLikePath("You are a helpful assistant.") {
		t.Errorf("prose should not look like a path")
	}
}

func TestFinalizeDeterministicMCPServerOrder(t *testing.T) {
	f := file{
		Provider: "openrouter",
		Model:    "test/model",
		MCPServers: map[string]mcpSrv{
			"zeta":  {Command: "z-bin"},
			"alpha": {Command: "a-bin"},
			"mid":   {Command: "m-bin"},
		},
	}
	cfg, err := finalize(f, t.TempDir())
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if len(cfg.MCPServers) != 3 ||
		cfg.MCPServers[0].Command != "a-bin" ||
		cfg.MCPServers[1].Command != "m-bin" ||
		cfg.MCPServers[2].Command != "z-bin" {
		t.Fatalf("non-deterministic MCPServers order: %+v", cfg.MCPServers)
	}
}
