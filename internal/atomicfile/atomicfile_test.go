package atomicfile

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestReadersAndWritersNeverMeetHalfAFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.json")
	if err := Write(path, bytes.Repeat([]byte("0"), 5000), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var readers, writers sync.WaitGroup
	readers.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			// A read may be refused during the swap, but never be partial.
			if b, err := os.ReadFile(path); err == nil && (len(b) != 5000 || bytes.Count(b, b[:1]) != 5000) {
				t.Errorf("read a mix of %d bytes", len(b))
				return
			}
		}
	})
	for _, c := range []string{"1", "2", "3"} {
		writers.Go(func() {
			for range 20 {
				if err := Write(path, bytes.Repeat([]byte(c), 5000), 0o600); err != nil {
					t.Error(err)
				}
			}
		})
	}
	writers.Wait()
	close(done)
	readers.Wait()
	if left, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(left) > 0 {
		t.Errorf("left behind %v", left)
	}
}

func TestAFailedWriteLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := Write(filepath.Join(dir, "no", "a"), nil, 0o600); err == nil {
		t.Fatal("wrote into a missing folder")
	}
}
