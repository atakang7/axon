package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFindBridgeScriptSyncsEmbedded(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CORTEX_CONFIG_DIR", tmp)
	t.Setenv("AXON_CONFIG_DIR", tmp)
	t.Setenv("AXON_BRIDGE_SCRIPT", "")

	dst := filepath.Join(tmp, "mentor-bridge.cjs")
	if err := os.WriteFile(dst, []byte("// stale old bridge"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := findBridgeScript()
	if got == "" {
		t.Fatal("findBridgeScript returned empty")
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, embeddedMentorBridge) {
		t.Fatalf("expected embedded mentor-bridge.cjs to overwrite stale copy at %s", got)
	}

	// Verify explicit AXON_BRIDGE_SCRIPT override wins when set.
	custom := filepath.Join(tmp, "custom-bridge.cjs")
	if err := os.WriteFile(custom, []byte("// custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_BRIDGE_SCRIPT", custom)
	if got2 := findBridgeScript(); got2 != custom {
		t.Fatalf("expected custom override %s, got %s", custom, got2)
	}
}
