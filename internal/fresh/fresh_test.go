package fresh

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// The test binary plays axon: a ".says" file beside it is its version.
func TestMain(m *testing.M) {
	if as, err := os.ReadFile(os.Args[0] + ".says"); err == nil {
		os.Stdout.Write(as)
		return
	}
	os.Exit(m.Run())
}

func install(t *testing.T, exe, version string) {
	t.Helper()
	me, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".says", []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe+".next", me, 0o755); err != nil {
		t.Fatal(err)
	}
	// Aside first, as an update does: Windows keeps a running program in place.
	_ = os.Rename(exe, fmt.Sprintf("%s.old.%d", exe, time.Now().UnixNano()))
	if err := os.Rename(exe+".next", exe); err != nil {
		t.Fatal(err)
	}
}

func TestAnotherVersionTakesOverOnceIdle(t *testing.T) {
	oldSelf, oldEvery := Self, Every
	Self, Every = "axon v1", 10*time.Millisecond
	defer func() { Self, Every = oldSelf, oldEvery }()
	exe := filepath.Join(t.TempDir(), "axon.exe")
	install(t, exe, "axon v1")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var busy atomic.Bool
	busy.Store(true)
	done := make(chan bool, 1)
	OnReplaced(func() bool { return !busy.Load() })
	go func() { Watch(ctx, exe); done <- Next() == exe }()
	quiet := func(why string) {
		t.Helper()
		select {
		case <-done:
			t.Fatal(why)
		case <-time.After(400 * time.Millisecond):
		}
	}
	time.Sleep(30 * time.Millisecond)
	busy.Store(false)
	install(t, exe, "axon v1")
	quiet("the same version again made it restart")
	busy.Store(true)
	install(t, exe, "axon v2")
	quiet("it restarted in the middle of work")
	busy.Store(false)
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("gave up")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the old version runs on")
	}
}
