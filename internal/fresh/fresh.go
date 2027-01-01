// Package fresh keeps an old axon from running on. main watches once, for every
// axon there is, whether its own file became another version, whoever replaced
// it. A program that stays open only says how it leaves; main starts the new one.
package fresh

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/proctree"
)

// Self is what this program answers to -version. Empty, as in a test binary,
// means it never looks for a successor.
var Self string

// Every is how often the file is looked at; a variable so tests are quick.
var Every = 5 * time.Second

var (
	mu    sync.Mutex // held while the program decides, so Next waits for the answer
	leave func() bool
	next  string
)

// OnReplaced sets how this program makes way for a newer one: f begins to
// leave and is true, or is false while it is in the middle of something, and is
// then asked again. A program that says nothing is left to finish.
func OnReplaced(f func() bool) {
	mu.Lock()
	defer mu.Unlock()
	leave = f
}

// Next is the axon to start now that this one has left, or "".
func Next() string {
	mu.Lock()
	defer mu.Unlock()
	return next
}

func makeWay(exe string) bool {
	mu.Lock()
	defer mu.Unlock()
	if leave == nil || !leave() {
		return false
	}
	next = exe
	return true
}

// Watch looks at the program at exe until this one left for another version.
func Watch(ctx context.Context, exe string) {
	if Self == "" || exe == "" {
		return
	}
	seen, _ := os.Stat(exe)
	newer := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(Every):
		}
		// Asked only when the file changed: two axons may install the same
		// release one after the other, and that is no reason to start again.
		if now, err := os.Stat(exe); err == nil && !same(seen, now) {
			if v := versionOf(ctx, exe); v != "" {
				seen, newer = now, v != Self
			}
		}
		if newer && makeWay(exe) {
			return
		}
	}
}

func same(a, b os.FileInfo) bool {
	return a != nil && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// versionOf is "" while the file cannot run, such as one half written.
func versionOf(ctx context.Context, exe string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-version")
	cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
	proctree.Detach(cmd) // no console window flashes up
	out, err := cmd.Output()
	if err != nil {
		cmd = exec.CommandContext(ctx, exe, "-version")
		cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
		proctree.DetachNoBreakaway(cmd)
		if out, err = cmd.Output(); err != nil {
			return ""
		}
	}
	return strings.TrimSpace(string(out))
}

// Become starts exe with this program's arguments in its place, for a program
// without a terminal. On Unix it does not return; on Windows, which cannot
// swap a running program, the caller ends right after.
func Become(exe string) error {
	_ = syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ())
	cmd := exec.Command(exe, os.Args[1:]...)
	proctree.Detach(cmd)
	if cmd.Start() == nil {
		return nil
	}
	cmd = exec.Command(exe, os.Args[1:]...)
	proctree.DetachNoBreakaway(cmd)
	return cmd.Start()
}
