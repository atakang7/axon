package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/update"
)

// A release that says its version and then crashes as a daemon: the computer
// goes back to the axon before it by itself, and stays there.
func TestAReleaseThatKeepsCrashingIsTakenBack(t *testing.T) {
	v1, _ := realAxons(t)
	old, err := os.ReadFile(v1)
	if err != nil {
		t.Fatal(err)
	}
	dir, name := t.TempDir(), "broken"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-version" {
		fmt.Println("axon v2.0.0")
		return
	}
	fmt.Println("the broken one")
	os.Exit(3)
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, name), src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}

	e := newCLIEnv(t)
	rs := newReleaseServer(t)
	if rs.bin, err = os.ReadFile(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rs.bin)
	rs.tag, rs.sums = "v2.0.0", hex.EncodeToString(sum[:])+"  "+update.Asset(runtime.GOOS, runtime.GOARCH)+"\n"
	t.Setenv("AXON_NO_AUTO_UPDATE", "")

	exe, addr := filepath.Join(t.TempDir(), filepath.Base(v1)), freeAddr(t)
	if err := os.WriteFile(exe, old, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "log")
	f, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "env", "-name", "here", "-folder", e.work, "-listen", addr)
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
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		s := said()
		if i := strings.LastIndex(s, "the broken one"); i >= 0 && strings.Contains(s[i:], "v1.0.0 on "+addr) && envAnswers("http://"+addr+"/status") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the daemon never came back:\n%s", s)
		}
	}
	if !strings.Contains(said(), "v2.0.0 keeps stopping here") {
		t.Errorf("not told:\n%s", said())
	}
	n := strings.Count(said(), "the broken one")
	if b, _ := os.ReadFile(exe); string(b) != string(old) {
		t.Error("the old axon is not in place")
	}
	time.Sleep(3 * time.Second)
	if now := strings.Count(said(), "the broken one"); now != n {
		t.Errorf("the broken release came back:\n%s", said())
	}
}
