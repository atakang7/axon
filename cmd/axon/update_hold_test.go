package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
)

// A version the user picked stays, however long axon runs: neither a session
// nor the daemon replaces it, and the choice is not forgotten.
func TestAPickedVersionIsNotUpdatedAway(t *testing.T) {
	e := hosttest.New(t)
	rs := newReleaseServer(t)
	exe := fakeExe(t, e.Root)
	if err := os.WriteFile(exe+".hold", []byte("v1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldVersion := piece.Version
	piece.Version = "v1.0.0"
	defer func() { piece.Version = oldVersion }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick, done := make(chan time.Time), make(chan struct{})
	installs := 0
	go func() {
		watchReleases(ctx, tick, func(string) {}, func() string { installs++; return "" })
		close(done)
	}()
	tick <- time.Time{}
	tick <- time.Time{} // the first check is over once the second tick is taken

	cancel()
	<-done

	if installs != 0 {
		t.Errorf("a session installed another version %d times", installs)
	}
	if n := rs.hits.Load(); n != 0 {
		t.Errorf("releases were asked for %d times", n)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old-binary" {
		t.Error("the binary was replaced")
	}
	if heldAt(exe) == "" {
		t.Error("the user's choice was forgotten")
	}
}
