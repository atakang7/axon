package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// SaveModel persists a model selection back to the user config file so the
// choice survives restarts. The file is rewritten with yaml.Node so comments
// and field order are preserved; only the top-level provider and model fields
// are touched.
//
// The path is the user config (~/.config/axon/axon.yaml). If it does not
// exist, it is created with just the provider and model, so a session that
// started from environment overrides can still pin a model.
func SaveModel(provider, model string) error {
	return editUserConfig(func(root *yaml.Node) {
		m := rootMapping(root)
		setMapField(m, "provider", provider)
		if block := mapField(m, "model"); block != nil && block.Kind == yaml.MappingNode {
			// the runtime's model block: the agent's pick is its name
			setMapField(block, "name", model)
			return
		}
		setMapField(m, "model", model)
	})
}

// SavePruner persists the checkpoint model back to the user config file so
// the choice survives restarts. An empty model clears it: the main model
// decides. The retired free pool (pruner.models) is removed either way.
//
// The path is the user config (~/.config/axon/axon.yaml). If it does not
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
	return editUserConfig(func(root *yaml.Node) {
		node := findOrCreateMap(rootMapping(root), key)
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
	})
}

// marshalYAML is yaml.Marshal; a variable so a test can make it fail.
var marshalYAML = yaml.Marshal

// editUserConfig reads the user config as a yaml.Node (empty when the file
// does not exist yet), applies edit, and writes it back. Working on the node
// tree rather than a struct keeps the user's comments and field order.
func editUserConfig(edit func(root *yaml.Node)) error {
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

	edit(&root)

	out, err := marshalYAML(&root)
	if err != nil {
		return fmt.Errorf("config: marshal %s: %w", path, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("config: mkdir %s: %w", filepath.Dir(path), err)
	}

	return os.WriteFile(path, out, 0o644)
}

// userConfigPath returns the user settings file, the same file the runtime
// reads: $AXON_SETTINGS, else $AXON_CONFIG, else ~/.config/axon/settings.yaml
// (falling back to legacy ~/.config/axon/axon.yaml when settings.yaml does not
// exist yet so an existing user's settings keep loading and saving).
// Returns "" when there is no config dir.
func userConfigPath() string {
	if path := strings.TrimSpace(os.Getenv("AXON_SETTINGS")); path != "" {
		return path
	}
	if path := strings.TrimSpace(os.Getenv("AXON_CONFIG")); path != "" {
		return path
	}
	dir := UserDir()
	if dir == "" {
		return ""
	}
	settings := filepath.Join(dir, "settings.yaml")
	if _, err := os.Stat(settings); err == nil {
		return settings
	}
	legacy := filepath.Join(dir, "axon.yaml")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return settings
}

// flattenModel turns the runtime's model block into the agent's model name,
// so "model: {name: x, max_tokens: ...}" reads as "model: x" here.
func flattenModel(m *yaml.Node) {
	block := mapField(m, "model")
	if block == nil || block.Kind != yaml.MappingNode {
		return
	}
	name := mapField(block, "name")
	if name == nil || name.Kind != yaml.ScalarNode {
		*block = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: ""}
		return
	}
	*block = *name
}

// mapField returns the value node for key in mapping m, or nil.
func mapField(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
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

	return editUserConfig(func(root *yaml.Node) {
		setMapIntField(rootMapping(root), "context_limit", tokens)
	})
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
