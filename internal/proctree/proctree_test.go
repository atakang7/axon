package proctree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// As a subprocess this test binary is a command ("parent") that starts a
// program ("child"), which holds its output and touches a file while it lives.
func init() {
	beat := os.Getenv("PROCTREE_BEAT")
	switch os.Getenv("PROCTREE_AS") {
	case "child":
		for range 200 {
			f, err := os.OpenFile(beat, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = f.WriteString(".")
				_ = f.Close()
			}
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(0)
	case "breeds": // never stops starting programs
		for range 80 {
			child := exec.Command(os.Args[0])
			child.Env = append(os.Environ(), "PROCTREE_AS=child")
			_ = child.Start()
		}
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "parent", "leaves":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "PROCTREE_AS=child")
		child.Stdout = os.Stdout
		if child.Start() != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("said")
		if os.Getenv("PROCTREE_AS") == "parent" {
			time.Sleep(20 * time.Second)
		}
		os.Exit(0)
	}
}

func size(p string) int64 {
	fi, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func start(t *testing.T, ctx context.Context, as string) (*exec.Cmd, string) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	beat := filepath.Join(t.TempDir(), "beat")
	cmd := Command(ctx, exe)
	cmd.Env = append(os.Environ(), "PROCTREE_AS="+as, "PROCTREE_BEAT="+beat)
	return cmd, beat
}

func TestTheEndOfTheContextEndsTheWholeTree(t *testing.T) {
	for _, as := range []string{"parent", "breeds"} {
		t.Run(as, func(t *testing.T) { endsWholeTree(t, as) })
	}
}

func endsWholeTree(t *testing.T, as string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, beat := start(t, ctx, as)
	go func() {
		for i := 0; i < 500 && size(beat) == 0; i++ {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	begun := time.Now()
	if _, err := cmd.Output(); err == nil {
		t.Error("an ended command passed for finished")
	}
	if d := time.Since(begun); d > 10*time.Second {
		t.Errorf("waiting took %s", d)
	}
	// A Unix group gets a moment's grace, and a busy machine may need another.
	was, now := int64(-1), size(beat)
	for until := time.Now().Add(2 * time.Second); was != now && time.Now().Before(until); {
		time.Sleep(300 * time.Millisecond)
		was, now = now, size(beat)
	}
	if now == 0 || was != now {
		t.Errorf("what it started still runs (%d, %d)", was, now)
	}
}

func TestAProgramLeftRunningDoesNotHoldTheCaller(t *testing.T) {
	cmd, beat := start(t, context.Background(), "leaves")
	out, err := cmd.Output()
	if string(out) != "said" || !errors.Is(err, exec.ErrWaitDelay) {
		t.Errorf("%q %v", out, err)
	}
	// A busy machine may take seconds to let it write for the first time.
	was := size(beat)
	for until := time.Now().Add(5 * time.Second); size(beat) == was && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	if size(beat) == was {
		t.Error("the program left running was ended")
	}
	// It ends by itself; its folder can only go once it has.
	for i := 0; i < 50 && size(beat) != was; i++ {
		was = size(beat)
		time.Sleep(150 * time.Millisecond)
	}
}
