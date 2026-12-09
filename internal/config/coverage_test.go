package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLoadRejectsAnUnparseableCascadeFile(t *testing.T) {
	_, work := workspace(t)
	write(t, filepath.Join(work, "axon.yaml"), "model: [unclosed")
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("Load = %v, want a parse error", err)
	}
}

func TestOverlayMergesPrunerExplorerAndMCP(t *testing.T) {
	user, work := workspace(t)
	write(t, filepath.Join(user, "cortex", "config.yaml"), `
provider: p
model: m
mcp_servers:
  a: {command: one}
  skip: {command: ""}
`)
	write(t, filepath.Join(work, "axon.yaml"), `
pruner: {provider: pp, model: pm, models: [x]}
explorer: {provider: ep, model: em, models: [em, " e2 ", e2, ""]}
mcp_servers:
  b: {command: two, args: [--x], env: [K=V]}
`)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Pruner.Model != "pm" || cfg.Explorer.Model != "em" {
		t.Fatalf("roles = %+v %+v", cfg.Pruner, cfg.Explorer)
	}
	if len(cfg.Explorer.Models) != 1 || cfg.Explorer.Models[0] != "e2" {
		t.Errorf("explorer models = %v, want deduped [e2]", cfg.Explorer.Models)
	}
	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], "pm") {
		t.Errorf("warnings = %v", cfg.Warnings)
	}
	if len(cfg.MCPServers) != 2 || cfg.MCPServers[0].Command != "one" || cfg.MCPServers[1].Args[0] != "--x" {
		t.Errorf("mcp = %+v", cfg.MCPServers)
	}
	if orMain("") != "the main model" || orMain("x") != "x" {
		t.Error("orMain")
	}
}

func TestFinalizeRejectsNegativeLimitAndMissingProvider(t *testing.T) {
	neg := -1
	if _, err := finalize(file{Model: "m", Provider: "p", ContextLimit: &neg}, ""); err == nil {
		t.Error("negative limit must fail")
	}
	if _, err := finalize(file{Model: "m"}, ""); err == nil || !strings.Contains(err.Error(), "no provider") {
		t.Errorf("missing provider = %v", err)
	}
	if _, err := finalize(file{Model: "m", Provider: "p", SystemPrompt: "./missing.md"}, ""); err == nil {
		t.Error("missing prompt file must fail")
	}
}

func TestResolveSystemPromptExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	write(t, filepath.Join(home, "p.md"), "role")
	got, err := resolveSystemPrompt("~/p.md")
	if err != nil || got != "role" {
		t.Fatalf("resolve = %q, %v", got, err)
	}
}

func TestUserConfigDirFallsBackToHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if got := userConfigDir(); got != filepath.Join(home, ".config") {
		t.Errorf("userConfigDir = %q", got)
	}
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if runtime.GOOS == "windows" {
		t.Setenv("HOMEDRIVE", "")
		t.Setenv("HOMEPATH", "")
	}
	if got := userConfigDir(); got != "" {
		t.Errorf("userConfigDir without a home = %q", got)
	}
	if UserDir() != "" || userConfigPath() != "" {
		t.Error("no home means no user dir")
	}
	for name, err := range map[string]error{
		"model":    SaveModel("p", "m"),
		"pruner":   SavePruner("p", "m"),
		"explorer": SaveExplorer("p", "m"),
		"limit":    SaveContextLimit(1),
	} {
		if err == nil || !strings.Contains(err.Error(), "cannot locate") {
			t.Errorf("%s save = %v", name, err)
		}
	}
}

func TestSaveRoleModelsRoundTrip(t *testing.T) {
	user, _ := workspace(t)
	path := filepath.Join(user, "cortex", "config.yaml")
	write(t, path, "# keep\nprovider: p\nmodel: m\npruner: scalar\nexplorer: {provider: a, model: b}\n")

	if err := SavePruner("pp", "pm"); err != nil {
		t.Fatal(err)
	}
	if err := SaveExplorer("", ""); err != nil {
		t.Fatal(err)
	}
	if err := SaveContextLimit(5); err != nil {
		t.Fatal(err)
	}
	if err := SaveContextLimit(7); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	s := string(data)
	for _, want := range []string{"# keep", "model: pm", "context_limit: 7"} {
		if !strings.Contains(s, want) {
			t.Errorf("config missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "model: b") || strings.Contains(s, "context_limit: 5") {
		t.Errorf("stale values remain:\n%s", s)
	}
}

func TestEditUserConfigErrors(t *testing.T) {
	user, _ := workspace(t)
	path := filepath.Join(user, "cortex", "config.yaml")

	write(t, path, "a: [unclosed")
	if err := SaveModel("p", "m"); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Errorf("parse error = %v", err)
	}

	// A directory where the file should be cannot be read as a file.
	_ = os.Remove(path)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveModel("p", "m"); err == nil {
		t.Error("unreadable config must fail")
	}
	_ = os.Remove(path)

	old := marshalYAML
	marshalYAML = func(any) ([]byte, error) { return nil, errors.New("nope") }
	err := SaveModel("p", "m")
	marshalYAML = old
	if err == nil || !strings.Contains(err.Error(), "marshal") {
		t.Errorf("marshal error = %v", err)
	}

	// A file where the config directory should be blocks MkdirAll.
	blocker := filepath.Join(t.TempDir(), "xdg")
	write(t, blocker, "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(blocker, "sub"))
	if err := SaveModel("p", "m"); err == nil || !strings.Contains(err.Error(), "mkdir") {
		t.Errorf("mkdir error = %v", err)
	}
}

func TestYAMLNodeHelpers(t *testing.T) {
	parent := &yaml.Node{Kind: yaml.ScalarNode}
	child := findOrCreateMap(parent, "k")
	if parent.Kind != yaml.MappingNode || child.Kind != yaml.MappingNode {
		t.Fatal("findOrCreateMap must coerce to mappings")
	}
	if findOrCreateMap(parent, "k") != child {
		t.Error("existing child must be reused")
	}

	m := &yaml.Node{Kind: yaml.ScalarNode}
	setMapIntField(m, "n", 1)
	setMapIntField(m, "n", 2)
	if m.Kind != yaml.MappingNode || len(m.Content) != 2 || m.Content[1].Value != "2" {
		t.Errorf("setMapIntField = %+v", m.Content)
	}
	s := &yaml.Node{Kind: yaml.ScalarNode}
	setMapField(s, "k", "v")
	if s.Kind != yaml.MappingNode {
		t.Error("setMapField must coerce to a mapping")
	}
	deleteMapField(s, "absent")
	deleteMapField(s, "k")
	if len(s.Content) != 0 {
		t.Error("deleteMapField")
	}

	// A document whose root is not a mapping is replaced by one.
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode}}}
	if rootMapping(doc).Kind != yaml.MappingNode {
		t.Error("rootMapping")
	}
}
