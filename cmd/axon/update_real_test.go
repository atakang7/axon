package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
)

// realAxons builds the program twice, as two releases would.
func realAxons(t *testing.T) (v1, v2 string) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds axon twice")
	}
	dir, ext := t.TempDir(), ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	out := map[string]string{"v1.0.0": filepath.Join(dir, "one"+ext), "v2.0.0": filepath.Join(dir, "two"+ext)}
	var wg sync.WaitGroup
	for tag, path := range out {
		wg.Go(func() {
			b, err := exec.Command("go", "build", "-ldflags", "-s -w -X main.version="+tag, "-o", path, ".").CombinedOutput()
			if err != nil {
				t.Errorf("build %s: %v\n%s", tag, err, b)
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	return out["v1.0.0"], out["v2.0.0"]
}

// The whole way an update takes, with the real program: a new release is out,
// and whoever starts the old axon, or has it running, ends up in the new one.
func TestTheRealProgramUpdatesItselfAndCarriesOn(t *testing.T) {
	v1, v2 := realAxons(t)
	old, err := os.ReadFile(v1)
	if err != nil {
		t.Fatal(err)
	}
	e := hosttest.New(t)
	e.LLM.Reply = func(int, map[string]any) []string {
		return []string{hosttest.TextChunk("hello from the model"), hosttest.UsageChunk(1, 1)}
	}
	rs := newReleaseServer(t)
	if rs.bin, err = os.ReadFile(v2); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rs.bin)
	rs.tag, rs.sums = "v2.0.0", hex.EncodeToString(sum[:])+"  "+expectedAssetName(runtime.GOOS, runtime.GOARCH)+"\n"
	t.Setenv("AXON_NO_AUTO_UPDATE", "")

	install := func(t *testing.T) string {
		dir := t.TempDir()
		exe := filepath.Join(dir, filepath.Base(v1))
		if err := os.WriteFile(exe, old, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			// On Windows a child that saves the run keeps the binary until it is done.
			for end := time.Now().Add(20 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
				time.Sleep(40 * time.Millisecond)
			}
		})
		return exe
	}
	versionOf := func(t *testing.T, exe string) string {
		cmd := exec.Command(exe, "-version")
		cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1") // every start updates, this one too
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("-version: %v %s", err, out)
		}
		return string(out)
	}

	t.Run("an order", func(t *testing.T) {
		exe := install(t)
		if v := versionOf(t, exe); !strings.Contains(v, "1.0.0") {
			t.Fatalf("starts as %q", v)
		}
		cmd := exec.Command(exe, "-prompt", "say hello")
		var errOut strings.Builder
		cmd.Stderr = &errOut
		out, err := cmd.Output()
		if err != nil || strings.Count(string(out), "hello from the model") != 1 {
			t.Fatalf("the order was not answered once: %v\n%s\n%s", err, out, errOut.String())
		}
		// A slow machine may finish the update after the answer: then the next start has it.
		_ = exec.Command(exe, "-prompt", "say hello").Run()
		if v := versionOf(t, exe); !strings.Contains(v, "2.0.0") {
			t.Fatalf("still %q", v)
		}
	})

	t.Run("a failing order keeps its exit code", func(t *testing.T) {
		err := exec.Command(install(t), "-prompt", "x", "-config", filepath.Join(e.Root, "missing.yaml")).Run()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("the daemon", func(t *testing.T) {
		exe, addr := install(t), freeAddr(t)
		log := filepath.Join(t.TempDir(), "log")
		f, err := os.Create(log)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "env", "-name", "here", "-folder", e.Work, "-listen", addr)
		cmd.Stdout, cmd.Stderr = f, f
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			endTree(cmd.Process.Pid)
			_ = cmd.Wait()
			f.Close()
		})
		said := func() string { b, _ := os.ReadFile(log); return string(b) }
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if strings.Contains(said(), "v2.0.0 on "+addr) && envcli.Answers("http://"+addr+"/status") {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("the daemon is not in the new release:\n%s", said())
			}
		}
		time.Sleep(1500 * time.Millisecond) // longer than the supervisor waits to start another
		if n := strings.Count(said(), "v2.0.0 on "); n != 1 {
			t.Fatalf("started %d times:\n%s", n, said())
		}
	})
}
