package axon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Shared utilities
// ---------------------------------------------------------------------------

// WriteFileAtomic writes atomically: tmp file in the same dir, then rename. The
// rename is atomic on POSIX, so a crash mid-write never leaves a half-written
// file at `path` — readers see either the old contents or the new, never a
// truncated mix. Same-dir tmp matters: cross-filesystem renames degrade to
// copy+unlink and lose the atomicity guarantee.
//
// File mode handling: if the destination already exists, its mode is preserved.
// New files default to 0644.
func WriteFileAtomic(path string, data []byte) error {
	return writeFileAtomicMode(path, data, 0o644)
}

// writeFileAtomicMode is WriteFileAtomic with the mode a new file gets.
func writeFileAtomicMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)

	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".axon-write-*")
	if err != nil {
		return err
	}

	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	// one error path: the first failure wins, the temp file always closes
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = renameRetry(tmpPath, path)
	}
	if err != nil {
		cleanup()
	}
	return err
}

// binaryFileRefusal sniffs the first 8KB of path for binary indicators. NUL
// bytes are the strong signal (compiled executables, archives, images). We
// also flag content that is not valid UTF-8 and has a high ratio of control
// bytes (excluding tab/CR/LF) — that catches binary formats that happen to
// have no NULs in their header, like some compressed streams.
//
// Refuse up front with a one-line message that names size, so the model can
// decide whether to use a deliberate tool (strings, hexdump via exec) instead.
func binaryFileRefusal(abs string) (string, bool) {
	f, err := os.Open(abs)
	if err != nil {
		return "", false
	}
	defer f.Close()
	var buf [8192]byte
	n, _ := f.Read(buf[:])
	if n == 0 {
		return "", false
	}
	sample := buf[:n]
	hasNUL := false
	ctrl := 0
	for _, b := range sample {
		switch {
		case b == 0:
			hasNUL = true
		case b < 0x09, b == 0x0B, b == 0x0C, (b > 0x0D && b < 0x20), b == 0x7F:
			ctrl++
		}
	}
	// Decision tree:
	//   NUL byte                                → binary (strong signal).
	//   ctrl-byte ratio > 10% of sample         → binary. Bytes like
	//       0x01..0x08 are technically valid single-byte ASCII per
	//       utf8.Valid, so we cannot rely on UTF-8 validity alone — a
	//       sample full of 0x01..0x08 still passes utf8.Valid but is
	//       obviously not text.
	//   invalid UTF-8 AND any ctrl bytes        → binary. Catches binary
	//       streams that happen to be sub-10% control but are clearly not
	//       text encodings.
	// Files that are valid UTF-8 with no control bytes — including Latin-1
	// content that happens to also be valid UTF-8 — pass through.
	binary := hasNUL || ctrl*100 > n*10 || (!utf8.Valid(sample) && ctrl > 0)
	if !binary {
		return "", false
	}
	fi, _ := f.Stat()
	size := int64(-1)
	if fi != nil {
		size = fi.Size()
	}
	return fmt.Sprintf("[binary file refused: %s (%d bytes). Loading binary content into context burns tokens with no value. If you need bytes, use exec with `strings`, `xxd`, or `file` deliberately.]", abs, size), true
}

// limitBuf is a write-capped buffer used to bound tool output size.
//
// It is mutex-guarded because os/exec writes into it from an internal copier
// goroutine. When a command is killed on timeout that goroutine can still be
// running while the caller reads the result, so an unguarded bytes.Buffer here
// is a live data race, not a theoretical one.
type limitBuf struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.truncated = true
		b.buf.Write(p[:remaining])
		return len(p), nil
	}
	return b.buf.Write(p)
}

// snapshot returns what has been captured so far, and whether anything was
// dropped for exceeding the cap. Safe to call while writes are still arriving.
func (b *limitBuf) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String(), b.truncated
}

// renameRetry replaces path with tmp. On Windows a rename onto a file that
// another process has open for a moment (a reader, a sync, a virus scan)
// fails with "Access is denied"; that hold lasts milliseconds, so trying
// again for up to two seconds turns a lost save into a late one.
func renameRetry(tmp, path string) error {
	err := os.Rename(tmp, path)
	for wait := 10 * time.Millisecond; err != nil && wait <= time.Second; wait *= 2 {
		if _, serr := os.Stat(tmp); serr != nil {
			return err
		}
		time.Sleep(wait)
		err = os.Rename(tmp, path)
	}
	return err
}
