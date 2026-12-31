package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func workspace(t *testing.T) (userDir, workDir string) {
	t.Helper()

	root := t.TempDir()

	userDir = filepath.Join(root, "xdg")
	if err := os.MkdirAll(filepath.Join(userDir, "axon"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", userDir)

	for _, key := range []string{"LLM_PROVIDER", "LLM_MODEL", "AXON_SETTINGS", "AXON_CONFIG"} {
		t.Setenv(key, "")
	}

	workDir = filepath.Join(root, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(workDir)

	return userDir, workDir
}

func write(t *testing.T, path, body string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsFileIsCanonicalAndLegacyAxonYAMLStillLoads(t *testing.T) {
	userDir, workDir := workspace(t)

	// A ./axon.yaml in the working directory is an agent manifest, NOT a
	// second user-settings file — coding/config.Load must not mix it in.
	write(t, filepath.Join(workDir, "axon.yaml"), "name: other-agent\nmodel: wrong\n")

	// Legacy ~/.config/axon/axon.yaml still loads when settings.yaml is absent.
	write(t, filepath.Join(userDir, "axon", "axon.yaml"), "name: legacy-user\nprovider: openai\nmodel: gpt-4o\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openai" || cfg.ModelName != "gpt-4o" || cfg.Name != "legacy-user" {
		t.Fatalf("legacy load = %+v", cfg)
	}

	// Once ~/.config/axon/settings.yaml exists, it wins over legacy axon.yaml.
	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "name: current-user\nprovider: openrouter\nmodel: qwen/qwen3\n")
	cfg, err = Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openrouter" || cfg.ModelName != "qwen/qwen3" || cfg.Name != "current-user" {
		t.Fatalf("settings.yaml load = %+v", cfg)
	}
}

func TestEnvironmentOverridesSettingsFile(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "provider: openai\nmodel: gpt-4o\n")
	t.Setenv("LLM_MODEL", "llama3")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModelName != "llama3" {
		t.Errorf("model = %q, want llama3 from the environment", cfg.ModelName)
	}
}

func TestExplicitPathIgnoresUserSettings(t *testing.T) {
	userDir, workDir := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "name: personal\nprovider: openai\nmodel: gpt-4o\n")

	explicit := filepath.Join(workDir, "reviewer.yaml")
	write(t, explicit, "name: reviewer\nprovider: openai\nmodel: o3\n")

	cfg, err := Load(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "reviewer" {
		t.Errorf("name = %q, want reviewer", cfg.Name)
	}
}

func TestExplicitPathMustExist(t *testing.T) {
	workspace(t)

	if _, err := Load("nope.yaml"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

func TestNoModelAnywhereIsDistinguishable(t *testing.T) {
	workspace(t)

	if _, err := Load(""); !errors.Is(err, ErrNoModel) {
		t.Fatalf("err = %v, want ErrNoModel", err)
	}
}

func TestMissingProviderIsAnError(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "model: gpt-4o\n")

	_, err := Load("")
	if err == nil {
		t.Fatal("want an error: a model with no provider cannot be resolved")
	}
	if !strings.Contains(err.Error(), "provider") {
		t.Errorf("err = %v, want it to mention provider", err)
	}
}

func TestSystemPromptIsReadFromAFileWhenItNamesOne(t *testing.T) {
	userDir, workDir := workspace(t)

	write(t, filepath.Join(workDir, "reviewer.md"), "You review code.")
	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "provider: openai\nmodel: gpt-4o\nsystem_prompt: ./reviewer.md\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SystemPrompt != "You review code." {
		t.Errorf("system prompt = %q, want the file's contents", cfg.SystemPrompt)
	}
}

func TestSystemPromptProseIsUsedLiterally(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "provider: openai\nmodel: gpt-4o\nsystem_prompt: You are terse.\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SystemPrompt != "You are terse." {
		t.Errorf("system prompt = %q, want it used as written", cfg.SystemPrompt)
	}
}

func TestAbsentSystemPromptFallsBackToTheDefault(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "provider: openai\nmodel: gpt-4o\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SystemPrompt != DefaultSystemPrompt {
		t.Error("want the built-in coding-agent prompt when the config supplies none")
	}
}

func TestLooksLikePath(t *testing.T) {
	paths := []string{"./reviewer.md", "../shared/prompt.md", "/etc/axon/prompt.txt", "~/prompts/go.md", "prompt.md"}
	for _, v := range paths {
		if !looksLikePath(v) {
			t.Errorf("looksLikePath(%q) = false, want true", v)
		}
	}

	prose := []string{"You are terse.", "Review code.\nBe brief.", "You are axon"}
	for _, v := range prose {
		if looksLikePath(v) {
			t.Errorf("looksLikePath(%q) = true, want false", v)
		}
	}
}

func TestDefaultNameIsAxon(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "provider: ollama\nmodel: llama3\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "axon" {
		t.Errorf("name = %q, want axon as the default", cfg.Name)
	}
}

func TestSaveModelPersistsAcrossRestarts(t *testing.T) {
	userDir, _ := workspace(t)

	write(t, filepath.Join(userDir, "axon", "settings.yaml"), "name: personal\nprovider: openai\nmodel: gpt-4o\n")

	if err := SaveModel("openai", "gpt-4o-mini"); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModelName != "gpt-4o-mini" {
		t.Errorf("model = %q, want gpt-4o-mini persisted from SaveModel", cfg.ModelName)
	}
	if cfg.Provider != "openai" {
		t.Errorf("provider = %q, want openai", cfg.Provider)
	}
	if cfg.Name != "personal" {
		t.Errorf("name = %q, want personal preserved", cfg.Name)
	}
}

func TestSaveModelCreatesSettingsFileWhenNoneExists(t *testing.T) {
	userDir, _ := workspace(t)

	if err := SaveModel("ollama", "llama3"); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "ollama" || cfg.ModelName != "llama3" {
		t.Errorf("got %s/%s, want ollama/llama3", cfg.Provider, cfg.ModelName)
	}

	if _, err := os.Stat(filepath.Join(userDir, "axon", "settings.yaml")); err != nil {
		t.Errorf("user settings not written to settings.yaml: %v", err)
	}
}

func TestContextLimitKeepsZeroAndRejectsNegatives(t *testing.T) {
	userDir, _ := workspace(t)
	settingsPath := filepath.Join(userDir, "axon", "settings.yaml")

	write(t, settingsPath, "provider: openai\nmodel: gpt-4o\ncontext_limit: 0\n")

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ContextLimit == nil || *cfg.ContextLimit != 0 {
		t.Fatalf("context_limit = %v, want 0 kept as no limit", cfg.ContextLimit)
	}

	write(t, settingsPath, "provider: openai\nmodel: gpt-4o\ncontext_limit: 250000\n")
	if cfg, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if cfg.ContextLimit == nil || *cfg.ContextLimit != 250000 {
		t.Fatalf("context_limit = %v, want 250000", cfg.ContextLimit)
	}

	write(t, settingsPath, "provider: openai\nmodel: gpt-4o\n")
	if cfg, err = Load(""); err != nil {
		t.Fatal(err)
	}
	if cfg.ContextLimit != nil {
		t.Fatalf("context_limit = %d, want nil when the file says nothing", *cfg.ContextLimit)
	}

	write(t, settingsPath, "provider: openai\nmodel: gpt-4o\ncontext_limit: -5\n")
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "context_limit") {
		t.Fatalf("err = %v, want a complaint about context_limit", err)
	}
}
