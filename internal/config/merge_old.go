package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// mergeOldUserConfig folds the retired ~/.config/axon/config.yaml into the
// one config, axon.yaml, once: every key axon.yaml lacks is copied over, a
// key both set keeps axon.yaml's value, and the old file is renamed so it is
// never read again. Nothing happens when there is no old file.
func mergeOldUserConfig() {
	dir := UserDir()
	if dir == "" {
		return
	}
	old := filepath.Join(dir, "config.yaml")
	data, err := os.ReadFile(old)
	if err != nil {
		return
	}
	if err := mergeInto(userConfigPath(), data); err != nil {
		fmt.Fprintf(os.Stderr, "axon: could not merge %s into %s: %v; it is still read from there\n", old, userConfigPath(), err)
		return
	}
	done := old + ".merged-into-axon.yaml"
	if err := os.Rename(old, done); err != nil {
		fmt.Fprintf(os.Stderr, "axon: merged %s into %s but could not rename it: %v\n", old, userConfigPath(), err)
		return
	}
	fmt.Fprintf(os.Stderr, "axon: one config now: merged %s into %s (old file kept as %s)\n", old, userConfigPath(), done)
}

func mergeInto(path string, oldData []byte) error {
	var oldRoot yaml.Node
	if err := yaml.Unmarshal(oldData, &oldRoot); err != nil {
		return fmt.Errorf("parse old config: %w", err)
	}
	from := rootMapping(&oldRoot)

	var root yaml.Node
	if data, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	to := rootMapping(&root)

	for i := 0; i+1 < len(from.Content); i += 2 {
		key, val := from.Content[i], from.Content[i+1]
		have := mapField(to, key.Value)
		switch {
		case have == nil:
			to.Content = append(to.Content, key, val)
		case key.Value == "model" && have.Kind == yaml.MappingNode && val.Kind == yaml.ScalarNode && mapField(have, "name") == nil:
			// the runtime's model block gains the agent's model as its name
			setMapField(have, "name", val.Value)
		case have.Kind == yaml.MappingNode && val.Kind == yaml.MappingNode:
			// pruner, explorer: add the sub-keys axon.yaml lacks
			for j := 0; j+1 < len(val.Content); j += 2 {
				if mapField(have, val.Content[j].Value) == nil {
					have.Content = append(have.Content, val.Content[j], val.Content[j+1])
				}
			}
		}
	}

	out, err := marshalYAML(&root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}
