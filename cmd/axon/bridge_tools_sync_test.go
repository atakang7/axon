package main

import (
	"bytes"
	"os"
	"path/filepath"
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

