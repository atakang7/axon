package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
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
	oldVersion, oldEvery := version, envcli.UpdateEvery
	version, envcli.UpdateEvery = "v1.0.0", 5*time.Millisecond
	defer func() { version, envcli.UpdateEvery = oldVersion, oldEvery }()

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

	daemon, _ := envcli.KeepUpdated(ctx, version, checkDaemonUpdate, func() int64 { return 0 })
	select {
	case <-daemon.Done():
		t.Error("the daemon left for another version")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	<-done
	time.Sleep(20 * time.Millisecond) // the daemon's check is over before the settings go back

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
