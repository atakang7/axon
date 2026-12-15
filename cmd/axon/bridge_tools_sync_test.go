package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The binary embeds cmd/axon/mentor-bridge.cjs; extension/mentor-bridge.cjs is the
// source. A stale embedded copy once shipped a prompt that named focus_tab while the
// running bridge had no such tool.
func TestEmbeddedBridgeMatchesExtensionBridge(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "extension", "mentor-bridge.cjs"))
	if err != nil {
		t.Skip("extension bridge not present:", err)
	}
	norm := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
	if !bytes.Equal(norm(src), norm(embeddedMentorBridge)) {
		t.Fatal("cmd/axon/mentor-bridge.cjs is stale: copy extension/mentor-bridge.cjs over it")
	}
}

func TestPromptBrowserToolsExistInBridge(t *testing.T) {
	prompt, err := os.ReadFile(filepath.Join("..", "..", "internal", "config", "prompt.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`\((new_page, [a-z_, ]+)\)`).FindSubmatch(prompt)
	if m == nil {
		t.Fatal("Live Chrome tools list not found in prompt.go")
	}
	for _, name := range strings.Split(string(m[1]), ", ") {
		if !regexp.MustCompile(`"?name"?: ?"` + name + `"`).Match(embeddedMentorBridge) {
			t.Errorf("prompt names browser tool %q but the embedded bridge has no such tool", name)
		}
	}
}
