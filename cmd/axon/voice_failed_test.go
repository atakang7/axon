package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What never got through is there for a while, and then it is gone.
func TestFailedRecordingsDoNotStayForEver(t *testing.T) {
	freshHome(t)
	dir := filepath.Join(voiceDir(), "failed")
	saveFailed([]byte("old"))
	saveFailedTranscript("old words", os.ErrClosed)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("%d files, %v", len(files), err)
	}
	long := time.Now().Add(-8 * 24 * time.Hour)
	for _, f := range files {
		if err := os.Chtimes(filepath.Join(dir, f.Name()), long, long); err != nil {
			t.Fatal(err)
		}
	}
	mine := filepath.Join(dir, "mine.doc") // not Axon's
	if err := os.WriteFile(mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(mine, long, long)
	time.Sleep(2 * time.Millisecond)
	saveFailed([]byte("new"))
	files, _ = os.ReadDir(dir)
	if len(files) != 2 {
		t.Fatalf("%d files are left", len(files))
	}
	if b, _ := os.ReadFile(filepath.Join(dir, files[0].Name())); string(b) != "new" {
		t.Errorf("kept %q", b)
	}
}
