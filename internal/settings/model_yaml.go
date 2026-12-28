package settings

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// UnmarshalYAML accepts "model: <name>", the coding agent's short form, as
// well as the full block.
func (m *ModelConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*m = ModelConfig{Name: strings.TrimSpace(node.Value)}
		return nil
	}
	type plain ModelConfig
	return decodeStrict(node, (*plain)(m))
}

// decodeStrict decodes node as the settings decoder would: an unknown key is
// an error, not a setting that silently does nothing.
func decodeStrict(node *yaml.Node, out any) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	return dec.Decode(out)
}
