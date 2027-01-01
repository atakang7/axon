package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOldUserConfigFoldsIntoTheOneConfig(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("AXON_CONFIG", "")
	t.Setenv("LLM_PROVIDER", "")
	t.Setenv("LLM_MODEL", "")
	t.Chdir(t.TempDir())
	dir := filepath.Join(xdg, "axon")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	one := filepath.Join(dir, "axon.yaml")
	os.WriteFile(one, []byte("providers:\n  openrouter: {base_url: x}\nmodel:\n  max_tokens: 9\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("provider: openrouter\nmodel: deepseek/deepseek-v3.2\npruner: {model: judge}\n"), 0o600)

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openrouter" || cfg.ModelName != "deepseek/deepseek-v3.2" || cfg.Pruner.Model != "judge" {
		t.Fatalf("got %s %s pruner %s", cfg.Provider, cfg.ModelName, cfg.Pruner.Model)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("old config.yaml still read")
	}
	data, _ := os.ReadFile(one)
	for _, want := range []string{"max_tokens: 9", "name: deepseek/deepseek-v3.2", "base_url: x"} {
		if !contains(string(data), want) {
			t.Fatalf("merged file lacks %q:\n%s", want, data)
		}
	}

	if err := SaveModel("openrouter", "other/model"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = Load("")
	data, _ = os.ReadFile(one)
	if cfg.ModelName != "other/model" || !contains(string(data), "max_tokens: 9") {
		t.Fatalf("SaveModel lost the runtime block or the pick: %s\n%s", cfg.ModelName, data)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && (s[:len(sub)] == sub || contains(s[1:], sub)))
}
