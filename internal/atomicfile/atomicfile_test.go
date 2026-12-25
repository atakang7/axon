package atomicfile

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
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

// Whoever starts with an empty file because the real one can't be read just
// now would write over it.
func TestWhatIsKeptIsNotLostToABadRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kept.json")
	if got, err := Load[[]string](path); err != nil || len(*got) != 0 {
		t.Fatalf("no file: %v, %v", got, err)
	}
	if err := os.Symlink(path, path); err == nil { // on Windows only some may
		go func() {
			time.Sleep(100 * time.Millisecond)
			_ = Write(path, []byte(`["blue"]`), 0o600)
		}()
		if got, err := Load[[]string](path); err != nil || len(*got) != 1 {
			t.Errorf("can't be read for a moment: %v, %v", got, err)
		}
	}
	if err := Write(path, []byte(`["blue", 7]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load[[]string](path); err != nil || len(*got) != 0 {
		t.Errorf("damaged: %v, %v", got, err)
	}
	if b, _ := os.ReadFile(path + ".damaged"); string(b) != `["blue", 7]` {
		t.Errorf("the damaged one is now %q", b)
	}
}
