package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
)

func TestSmallLeftovers(t *testing.T) {
	hosttest.New(t)

	// update state with no path.
	if !loadUpdateState("").LastCheck.IsZero() {
		t.Error("no path loads nothing")
	}
	saveUpdateState("", updateState{LastCheck: time.Now()})

	// A backup slot that cannot be cleared (a running old copy) gets a unique name; the swap still lands.
	dir := t.TempDir()
	exe := filepath.Join(dir, "axon")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	_ = os.MkdirAll(filepath.Join(exe+".old", "x"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "cand"), []byte("new"), 0o755)
	if err := atomicSwapBinary(exe, filepath.Join(dir, "cand")); err != nil {
		t.Errorf("blocked backup: %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("exe = %q", b)
	}
}
