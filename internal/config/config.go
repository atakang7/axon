// Package config resolves the one thing cortex must decide before it can
// start: which model to talk to, with what role text, and which MCP servers
// to spawn.
//
// axon owns the runtime — providers, credentials, tool caps, retry policy.
// cortex owns the product — which of those providers to use, the role text
// that makes it a coding agent, and the terminal it talks through.
//
// This package is where that boundary is drawn. It reads cortex's own config,
// then hands the provider and model name to the caller so they can resolve it
// against axon's Settings.
//
// BOUNDARY RULE: config is a leaf. It imports nothing else from this module.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------------------
// The resolved shape
// ---------------------------------------------------------------------------

// Config is the fully resolved answer: every field is final, nothing here
// still needs the environment consulted. Load is the only constructor.
type Config struct {
	// Name labels this agent personality, e.g. "cortex" or "reviewer".
	Name string

	// Provider is the axon provider name, e.g. "openrouter".
	Provider string

	// ModelName is the model within that provider, e.g. "deepseek/deepseek-v3.2".
	ModelName string

	// SystemPrompt is the agent's role text, already read from disk if the
	// config pointed at a file.
	SystemPrompt string

	// MCPServers are subprocesses axon will spawn and harvest tools from.
	MCPServers []MCPServer

	// Pruner names the model that decides checkpoints: which older tool
	// results stay in context. Empty means the main model decides, which is
	// the default and usually the cheapest, since its prompt is cached.
	Pruner PrunerRef

	// Explorer names the cheaper, read-only model behind the explore tool.
	// Empty means no explore tool.
	Explorer ExplorerRef

	// ContextLimit is the estimated input-token ceiling for one request, as
	// cortex.yaml's context_limit set it. Nil means the config said nothing
	// and axon's own model.context_limit decides; a non-nil zero means no
	// ceiling at all.
	//
	// It is a pointer for the same reason axon's is: zero is a meaningful
	// value here, not "unset".
	ContextLimit *int

	// Warnings are notices about the config the user should see, such as a
	// retired setting that is now ignored.
	Warnings []string

	// Source records which file this came from, for the status line. Empty
	// when the built-in defaults were used.
	Source string
}

// MCPServer is one Model Context Protocol subprocess.
type MCPServer struct {
	Command    string
	Args       []string
	Env        []string
	IsolateEnv bool
}

// PrunerRef points at the model that decides checkpoints. An empty Model
// means the main model.
type PrunerRef struct {
	Provider string
	Model    string
}

// ExplorerRef points at the explore tool's models: Model first, then Models
// in turn when one fails. An empty Model means no explore tool.
type ExplorerRef struct {
	Provider string
	Model    string
	Models   []string
}

// ErrNoModel means neither a config file nor the environment named a model.
// The caller turns this into onboarding help rather than a bare failure.
var ErrNoModel = errors.New("config: no model configured")

// ---------------------------------------------------------------------------
// The file format
// ---------------------------------------------------------------------------

// file mirrors the YAML on disk. Provider and model are plain strings that
// reference entries in axon's config — cortex does not define endpoints or
// carry credentials.
type file struct {
	Name         string            `yaml:"name"`
	Provider     string            `yaml:"provider"`
	Model        string            `yaml:"model"`
	SystemPrompt string            `yaml:"system_prompt"`
	ContextLimit *int              `yaml:"context_limit"`
	Pruner       prunerFile        `yaml:"pruner"`
	Explorer     explorerFile      `yaml:"explorer"`
	MCPServers   map[string]mcpSrv `yaml:"mcp_servers"`
}

type mcpSrv struct {
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	Env     []string `yaml:"env"`
}

type prunerFile struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	// Models configured the free review pool removed in cortex 2.21. It is
	// still read so an old config loads, and reported as ignored.
	Models []string `yaml:"models,omitempty"`
}

type explorerFile struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	// Models are more explorers, tried after Model in turn.
	Models []string `yaml:"models,omitempty"`
}

// ---------------------------------------------------------------------------
// Loading
// ---------------------------------------------------------------------------

// Load resolves the configuration.
//
// With an explicit path, that file is the only file consulted and a missing
// one is an error — an operator who names a file means it.
//
// Otherwise two sources are layered, each overriding the last:
//
//  1. the user config at ~/.config/cortex/config.yaml
//  2. the project config at ./cortex.yaml
//
// The environment (LLM_PROVIDER, LLM_MODEL) overrides both, so a one-off
// shell export can switch models without editing anything.
//
// Providers and credentials are not resolved here — they live in axon's
// config. The caller loads axon.Settings separately and calls
// settings.NewClient(cfg.Provider, cfg.ModelName) to build the model.
func Load(explicitPath string) (Config, error) {
	var (
		merged  file
		sources []string
	)

	if explicitPath != "" {
		f, err := readFile(explicitPath)
		if err != nil {
			return Config{}, err
		}
		merged = f
		sources = append(sources, explicitPath)
	} else {
		for _, path := range candidatePaths() {
			f, err := readFile(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return Config{}, err
			}

			overlay(&merged, f)
			sources = append(sources, path)
		}
	}

	applyEnv(&merged)

	return finalize(merged, strings.Join(sources, ", "))
}

// candidatePaths lists the config files to layer, least specific first.
func candidatePaths() []string {
	var paths []string

	if dir := UserDir(); dir != "" {
		paths = append(paths, filepath.Join(dir, "config.yaml"))
	}

	paths = append(paths, projectConfigName())

	return paths
}

func userConfigDir() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); dir != "" {
		return dir
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	return filepath.Join(home, ".config")
}

// readFile parses one YAML file. A missing file surfaces as os.ErrNotExist so
// the cascade can skip it while an explicit path can refuse it.
func readFile(path string) (file, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return file{}, err
	}

	var f file
	if err := yaml.Unmarshal(data, &f); err != nil {
		return file{}, fmt.Errorf("config: parse %s: %w", path, err)
	}

	return f, nil
}

// overlay copies every field the higher-priority file actually set onto the
// accumulated result. Absent fields leave the lower layer intact — that is
// what makes a project config able to override only the model name.
func overlay(dst *file, src file) {
	setString(&dst.Name, src.Name)
	setString(&dst.Provider, src.Provider)
	setString(&dst.Model, src.Model)
	setString(&dst.SystemPrompt, src.SystemPrompt)
	if src.ContextLimit != nil {
		limit := *src.ContextLimit
		dst.ContextLimit = &limit
	}
	setString(&dst.Pruner.Provider, src.Pruner.Provider)
	setString(&dst.Pruner.Model, src.Pruner.Model)
	if src.Pruner.Models != nil {
		dst.Pruner.Models = append([]string{}, src.Pruner.Models...)
	}
	setString(&dst.Explorer.Provider, src.Explorer.Provider)
	setString(&dst.Explorer.Model, src.Explorer.Model)
	if src.Explorer.Models != nil {
		dst.Explorer.Models = append([]string{}, src.Explorer.Models...)
	}

	if len(src.MCPServers) > 0 {
		if dst.MCPServers == nil {
			dst.MCPServers = map[string]mcpSrv{}
		}
		for name, srv := range src.MCPServers {
			dst.MCPServers[name] = srv
		}
	}
}

// applyEnv lets the environment win over every file. Only model selection is
// overridable — credentials and endpoints are axon's concern.
func applyEnv(f *file) {
	setString(&f.Provider, os.Getenv("LLM_PROVIDER"))
	setString(&f.Model, os.Getenv("LLM_MODEL"))
}

// setString assigns only when the incoming value carries content, so an
// unset field never blanks out a value a lower layer supplied.
func setString(dst *string, src string) {
	if v := strings.TrimSpace(src); v != "" {
		*dst = v
	}
}

// ---------------------------------------------------------------------------
// Finalisation
// ---------------------------------------------------------------------------

// finalize turns the merged file into a Config: defaults filled, indirections
// resolved. Credential resolution is deliberately absent — axon handles it.
func finalize(f file, source string) (Config, error) {
	cfg := Config{
		Name:      f.Name,
		Provider:  f.Provider,
		ModelName: f.Model,
		Source:    source,
	}
	if f.ContextLimit != nil {
		limit := *f.ContextLimit
		if limit < 0 {
			return Config{}, fmt.Errorf("config: context_limit %d is negative — use 0 for no limit, or a token count", limit)
		}
		cfg.ContextLimit = &limit
	}

	if cfg.Name == "" {
		cfg.Name = "axon"
	}

	if cfg.ModelName == "" {
		return Config{}, ErrNoModel
	}

	if cfg.Provider == "" {
		return Config{}, fmt.Errorf("config: model %q has no provider — set provider: in the config or export LLM_PROVIDER", cfg.ModelName)
	}

	cfg.Pruner = PrunerRef{Provider: f.Pruner.Provider, Model: f.Pruner.Model}
	cfg.Explorer = ExplorerRef{Provider: f.Explorer.Provider, Model: f.Explorer.Model}
	seen := map[string]bool{f.Explorer.Model: true}
	for _, m := range f.Explorer.Models {
		if m = strings.TrimSpace(m); m != "" && !seen[m] {
			seen[m] = true
			cfg.Explorer.Models = append(cfg.Explorer.Models, m)
		}
	}
	if len(f.Pruner.Models) > 0 {
		cfg.Warnings = append(cfg.Warnings, "pruner.models, the free review pool, is retired and ignored: a cheap model no longer decides what leaves the context. Checkpoints are decided by "+orMain(cfg.Pruner.Model)+". Remove pruner.models from your config.")
	}

	prompt, err := resolveSystemPrompt(f.SystemPrompt)
	if err != nil {
		return Config{}, err
	}
	cfg.SystemPrompt = prompt

	names := make([]string, 0, len(f.MCPServers))
	for name := range f.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		srv := f.MCPServers[name]
		if srv.Command == "" {
			continue
		}
		cfg.MCPServers = append(cfg.MCPServers, MCPServer{
			Command: srv.Command,
			Args:    srv.Args,
			Env:     srv.Env,
		})
	}

	return cfg, nil
}

func orMain(model string) string {
	if model == "" {
		return "the main model"
	}
	return model
}

// resolveSystemPrompt returns the role text. A value that names a file is
// read from disk, so a long prompt can live in Markdown next to the config
// instead of being folded into a YAML scalar.
func resolveSystemPrompt(v string) (string, error) {
	v = strings.TrimSpace(v)

	if v == "" {
		return DefaultSystemPrompt, nil
	}

	if !looksLikePath(v) {
		return v, nil
	}

	path := v
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, path[2:])
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("config: read system_prompt %s: %w", v, err)
	}

	return string(data), nil
}

// looksLikePath distinguishes a prompt from a pointer to one. A prompt is
// prose: it has spaces and newlines. A path does not, and ends in a document
// extension or starts with a path separator.
func looksLikePath(v string) bool {
	if strings.ContainsAny(v, " \n\t") {
		return false
	}

	if len(v) >= 3 && ((v[0] >= 'a' && v[0] <= 'z') || (v[0] >= 'A' && v[0] <= 'Z')) && v[1] == ':' && (v[2] == '\\' || v[2] == '/') {
		return true
	}

	return strings.HasSuffix(v, ".md") ||
		strings.HasSuffix(v, ".txt") ||
		strings.HasPrefix(v, "./") ||
		strings.HasPrefix(v, "../") ||
		strings.HasPrefix(v, `.\`) ||
		strings.HasPrefix(v, `..\`) ||
		strings.HasPrefix(v, "/") ||
		strings.HasPrefix(v, "~/") ||
		strings.HasPrefix(v, `~\`)
}

// SaveModel persists a model selection back to the user config file so the
// choice survives restarts. The file is rewritten with yaml.Node so comments
// and field order are preserved; only the top-level provider and model fields
// are touched.
//
// The path is the user config (~/.config/cortex/config.yaml). If it does not
// exist, it is created with just the provider and model, so a session that
// started from environment overrides can still pin a model.
func SaveModel(provider, model string) error {
	path := userConfigPath()
	if path == "" {
		return errors.New("config: cannot locate user config dir")
	}

	var root yaml.Node
	if data, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("config: parse %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	m := rootMapping(&root)
	setMapField(m, "provider", provider)
	setMapField(m, "model", model)

	out, err := yaml.Marshal(&root)
	if err != nil {
		return fmt.Errorf("config: marshal %s: %w", path, err)
	}

	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("config: mkdir %s: %w", dir, err)
		}
	}

	return os.WriteFile(path, out, 0o644)
}

// SavePruner persists the checkpoint model back to the user config file so
// the choice survives restarts. An empty model clears it: the main model
// decides. The retired free pool (pruner.models) is removed either way.
//
// The path is the user config (~/.config/cortex/config.yaml). If it does not
// exist, it is created with just the pruner block. Comments and field order
// are preserved.
func SavePruner(provider, model string) error {
	return saveRoleModel("pruner", provider, model)
}

// SaveExplorer persists the explore tool's model. An empty model clears it:
// no explore tool.
func SaveExplorer(provider, model string) error {
	return saveRoleModel("explorer", provider, model)
}

func saveRoleModel(key, provider, model string) error {
	path := userConfigPath()
	if path == "" {
		return errors.New("config: cannot locate user config dir")
	}

	var root yaml.Node
	if data, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("config: parse %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	m := rootMapping(&root)
	node := findOrCreateMap(m, key)
	if key == "pruner" {
		// The retired free review pool goes with any new choice.
		deleteMapField(node, "models")
	}
	if model == "" {
		deleteMapField(node, "provider")
		deleteMapField(node, "model")
	} else {
		setMapField(node, "provider", provider)
		setMapField(node, "model", model)
	}

	out, err := yaml.Marshal(&root)
	if err != nil {
		return fmt.Errorf("config: marshal %s: %w", path, err)
	}

	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("config: mkdir %s: %w", dir, err)
		}
	}

	return os.WriteFile(path, out, 0o644)
}

// userConfigPath returns the path to the user-level config file, or "" if the
// config dir cannot be resolved.
func userConfigPath() string {
	dir := UserDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config.yaml")
}

// rootMapping resolves the top-level mapping node from a parsed document.
// yaml.Unmarshal into a yaml.Node yields a DocumentNode (Kind==DocumentNode)
// whose first child is the mapping; when the file is empty the node is blank
// and must be created. Callers that mutate fields must operate on this
// mapping, not the document wrapper, or the marshal output is malformed.
func rootMapping(root *yaml.Node) *yaml.Node {
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		m := root.Content[0]
		if m.Kind == yaml.MappingNode {
			return m
		}
	}

	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if root.Kind == 0 {
		root.Kind = yaml.DocumentNode
	}
	root.Content = []*yaml.Node{m}
	return m
}

// SaveContextLimit persists the request budget the editor's slider chose. Zero
// is written as 0, not deleted: "no ceiling" is a real choice, and a config
// that omits the key would silently fall back to axon's default instead.
func SaveContextLimit(tokens int) error {
	if tokens < 0 {
		return fmt.Errorf("config: context_limit %d is negative — use 0 for no limit, or a token count", tokens)
	}

	path := userConfigPath()
	if path == "" {
		return errors.New("config: cannot locate user config dir")
	}

	var root yaml.Node
	if data, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("config: parse %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	setMapIntField(rootMapping(&root), "context_limit", tokens)

	out, err := yaml.Marshal(&root)
	if err != nil {
		return fmt.Errorf("config: marshal %s: %w", path, err)
	}

	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("config: mkdir %s: %w", dir, err)
		}
	}

	return os.WriteFile(path, out, 0o644)
}

// findOrCreateMap returns the mapping node under key in a mapping parent,
// creating it (as a mapping) if absent. If key exists but is not a mapping,
// it is replaced.
func findOrCreateMap(parent *yaml.Node, key string) *yaml.Node {
	if parent.Kind != yaml.MappingNode {
		parent.Kind = yaml.MappingNode
	}

	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value == key {
			child := parent.Content[i+1]
			if child.Kind != yaml.MappingNode {
				child = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				parent.Content[i+1] = child
			}
			return child
		}
	}

	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	parent.Content = append(parent.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		child,
	)
	return child
}

// setMapIntField sets an integer field in a mapping node, creating or replacing it.
func setMapIntField(m *yaml.Node, key string, value int) {
	if m.Kind != yaml.MappingNode {
		m.Kind = yaml.MappingNode
	}
	s := strconv.Itoa(value)
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Value = s
			m.Content[i+1].Kind = yaml.ScalarNode
			m.Content[i+1].Tag = "!!int"
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: s},
	)
}

// setMapField sets a string field in a mapping node, creating or replacing it.
func setMapField(m *yaml.Node, key, value string) {
	if m.Kind != yaml.MappingNode {
		m.Kind = yaml.MappingNode
	}

	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Value = value
			m.Content[i+1].Kind = yaml.ScalarNode
			m.Content[i+1].Tag = "!!str"
			return
		}
	}

	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value},
	)
}

// deleteMapField removes key from a mapping node, if present.
func deleteMapField(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// UserDir is cortex's per-user directory (the one holding config.yaml), or ""
// when the platform has none. Model preferences and the catalog cache live
// here so choosing a model never needs the config file.
func UserDir() string {
	dir := userConfigDir()
	if dir == "" {
		return ""
	}
	return userDirIn(dir)
}

// userDirIn picks axon/ or the old cortex/ directory. The axon runtime has
// always kept axon.yaml in axon/, so the directory alone does not mark a CLI
// install: axon/ is used once it holds a CLI file, cortex/ while only it does.
func userDirIn(dir string) string {
	current, legacy := filepath.Join(dir, "axon"), filepath.Join(dir, "cortex")
	for _, f := range []string{"models.json", "config.yaml"} {
		if _, err := os.Stat(filepath.Join(current, f)); err == nil {
			return current
		}
	}
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return current
}

// The agent was called cortex before it moved into the axon repository.
// Existing installs keep working: when the axon path does not exist but the
// old cortex one does, the old one is used. Nothing is moved or copied.
func legacyFallback(current, legacy string) string {
	if _, err := os.Stat(current); err != nil {
		if _, err := os.Stat(legacy); err == nil {
			return legacy
		}
	}
	return current
}

// projectConfigName is the per-project config file: ./axon.yaml, or the
// older ./cortex.yaml when only that one exists.
func projectConfigName() string {
	return legacyFallback("axon.yaml", "cortex.yaml")
}
