package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// alone waits until no other axon is updating the program at exe.
func alone(ctx context.Context, exe string) (free func(), err error) {
	f, err := os.OpenFile(exe+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	got := make(chan error, 1)
	go func() { got <- atomicfile.Lock(f) }()
	select {
	case err = <-got:
		if err == nil {
			return func() { atomicfile.Unlock(f); f.Close() }, nil
		}
		f.Close()
		return nil, err
	case <-ctx.Done():
		go func() { <-got; f.Close() }()
		return nil, fmt.Errorf("another axon is updating it: %w", ctx.Err())
	}
}

// Swap replaces exe with next, also while exe runs, and leaves the old program
// in place when it can't.
func Swap(exe, next string) error {
	if runtime.GOOS != "windows" {
		// One atomic step: another axon starting right now always finds a program.
		return os.Rename(next, exe)
	}
	// Windows lets a running program be moved away, but not replaced.
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
		old = fmt.Sprintf("%s.old.%d", exe, time.Now().UnixNano()) // that one still runs
	}
	had := false
	if _, err := os.Stat(exe); err == nil {
		if err := atomicfile.Replace(exe, old); err != nil {
			return err
		}
		had = true
	}
	if err := atomicfile.Replace(next, exe); err != nil {
		if had {
			_ = atomicfile.Replace(old, exe)
		}
		return err
	}
	_ = os.Remove(old) // while it runs it stays, until Clean
	return nil
}

func before(exe string) string { return exe + ".before" }

// keepBefore keeps the program at exe to go back to, and reports whether it
// did. One that is kept already stays: it proved itself, where the one that
// replaced it hasn't yet.
func keepBefore(exe string) (fresh bool, err error) {
	if _, err := os.Stat(before(exe)); err == nil {
		return false, nil
	}
	b, err := atomicfile.Read(exe)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil // nothing to go back to
	}
	if err != nil {
		return false, err
	}
	return true, atomicfile.Write(before(exe), b, 0o755)
}

// ErrNoWayBack means that no program from before an update is kept.
var ErrNoWayBack = errors.New("there is no earlier axon to go back to")

// Back puts the program from before the last update in its place again, and
// remembers in state that the release it leaves did not work here. It returns
// that release.
func Back(ctx context.Context, exe, state string) (string, error) {
	free, err := alone(ctx, exe)
	if err != nil {
		return "", err
	}
	defer free()
	if _, err := os.Stat(before(exe)); err != nil {
		return "", ErrNoWayBack
	}
	bad := recall(state).LastUpdatedTo
	failed(state, bad) // first: else an axon starting right now would take it again
	return bad, Swap(exe, before(exe))
}

// Trial is a start of the program at exe, which may be the first of a new
// release. Passed says that it worked, so there is no more need to go back.
type Trial struct {
	exe string
	it  os.FileInfo // nil when what starts isn't on trial
}

// Begin notes what stands at exe as it starts. A version the user picked is
// theirs, whatever it does.
func Begin(exe string) Trial {
	if _, err := os.Stat(before(exe)); err != nil || Held(exe) != "" {
		return Trial{}
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return Trial{}
	}
	_ = os.SameFile(fi, fi) // reads the file's identity now, not when it is compared
	return Trial{exe, fi}
}

// New reports whether the release that starts has not proved itself yet.
func (t Trial) New() bool { return t.it != nil }

// Passed forgets the earlier program, unless yet another release came in since:
// that one has to prove itself first.
func (t Trial) Passed() {
	if now, err := os.Stat(t.exe); err == nil && t.New() && os.SameFile(now, t.it) {
		_ = os.Remove(before(t.exe))
	}
}

// Mend puts a program back where an update was cut off between moving the old
// one away and the new one in, which only Windows can't do in one step.
func Mend(exe string) {
	if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	free, err := alone(ctx, exe) // an update that still goes on ends by itself
	if err != nil {
		return
	}
	defer free()
	if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
		return
	}
	var newest string
	var at time.Time
	olds, _ := filepath.Glob(exe + ".old*")
	for _, o := range append(olds, before(exe)) {
		if fi, err := os.Stat(o); err == nil && !fi.ModTime().Before(at) {
			newest, at = o, fi.ModTime()
		}
	}
	if newest != "" {
		_ = atomicfile.Replace(newest, exe)
	}
}

// Clean removes what earlier updates left next to exe.
func Clean(exe string) {
	olds, _ := filepath.Glob(exe + ".old*")
	for _, o := range olds {
		_ = os.Remove(o)
	}
	// Downloads left by an axon that was stopped halfway.
	news, _ := filepath.Glob(exe + ".new.*")
	for _, n := range news {
		if fi, err := os.Stat(n); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			_ = os.Remove(n)
		}
	}
	// Where no daemon runs, nobody says that the new release works. A day of
	// use does.
	if fi, err := os.Stat(before(exe)); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
		_ = os.Remove(before(exe))
	}
}
