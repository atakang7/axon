package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A computer too busy to start the new release in time must get it later; it
// used to skip that release for good.
func TestASlowStartIsTriedAgain(t *testing.T) {
	rs := newReleaseServer(t)
	exe, state := filepath.Join(t.TempDir(), "axon"), filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := firstStartLimit
	t.Cleanup(func() { firstStartLimit = real })
	firstStartLimit = -time.Second // over before it began, whatever the clock
	opts := updateOptions{APIURL: releaseAPIURL(), CurrentVer: "v0.0.1", ExePath: exe, StatePath: state, SkipModelTest: true}
	if _, err := performUpdate(context.Background(), opts); !errors.Is(err, errSlowStart) {
		t.Fatalf("got %v", err)
	}
	opts.SmokeRunner = func(context.Context, string, bool) error { return nil }
	if _, err := performUpdate(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(rs.bin) {
		t.Fatal("the release was never tried again")
	}
}
