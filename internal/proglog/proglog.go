// Package proglog is the small file that says why a program without a window,
// the daemon or Voice, was unwell. It holds program trouble only; what agents
// said and did is in their sessions and traces.
//
// A program runs inside Run and uses the standard log package. A crash writes
// its own reason there.
package proglog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
)

// Names are the programs that keep a log.
var Names = []string{"daemon", "voice"}

// limit is the most a log takes on disk; past it the older half goes.
const limit = 1 << 20

// Path is where the log of the program called name is.
func Path(name string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("log folder: %w", err)
	}
	return filepath.Join(base, "axon", "log", name+".log"), nil
}

// Run runs program with the standard log, the reason of a crash, and the error
// it ends with going to name's file. clean takes the secrets out of what is
// written. Without a log the program runs all the same.
func Run(name string, clean func(string) string, program func() error) error {
	if err := open(name, clean); err != nil {
		log.Printf("no log file: %v", err)
	}
	err := program()
	if err != nil {
		log.Printf("stopped: %v", err)
	}
	return err
}

func open(name string, clean func(string) string) error {
	if clean == nil {
		return errors.New("nothing takes the secrets out")
	}
	path, err := Path(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create log folder: %w", err)
	}
	// What a crash wrote got past clean.
	if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
		if err := os.WriteFile(path, []byte(clean(string(newest(old)))), 0o600); err != nil {
			return fmt.Errorf("open log: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		return fmt.Errorf("log crashes: %w", err)
	}
	// The file first: a program without a window may have no stderr.
	log.SetOutput(io.MultiWriter(&file{f: f, path: path, clean: clean}, os.Stderr))
	return nil
}

// file is written by one goroutine at a time: the log package sees to that.
type file struct {
	f     *os.File
	path  string
	clean func(string) string
}

// Write never fails: a full disk must not stop the program, nor what it says
// on stderr.
func (w *file) Write(p []byte) (int, error) {
	if st, err := w.f.Stat(); err == nil && st.Size()+int64(len(p)) > limit {
		if old, err := os.ReadFile(w.path); err == nil {
			_ = os.WriteFile(w.path, newest(old), 0o600) // in place: f goes on at its end
		}
	}
	_, _ = w.f.WriteString(w.clean(string(p)))
	return len(p), nil
}

// newest is the newer half of a log that is getting long, from a whole line on.
func newest(b []byte) []byte {
	if len(b) <= limit/2 {
		return b
	}
	b = b[len(b)-limit/2:]
	return b[bytes.IndexByte(b, '\n')+1:]
}

// Show writes every program's log to w, with where it is.
func Show(w io.Writer) error {
	for _, name := range Names {
		path, err := Path(name)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			b, err = []byte("nothing yet\n"), nil
		}
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "== %s (%s)\n%s\n", name, path, b); err != nil {
			return err
		}
	}
	return nil
}
