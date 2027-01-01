package mirror

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A connection that breaks halfway must not cost the file that was there.
func TestABrokenStreamLeavesTheOldFile(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(src, "a.txt"), bytes.Repeat([]byte("new"), 2000), 0o644)
	os.WriteFile(filepath.Join(dst, "a.txt"), []byte("old"), 0o644)
	var buf bytes.Buffer
	if _, err := WriteTar(&buf, src, []string{"a.txt", "missing.txt"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTar(bytes.NewReader(buf.Bytes()[:3000]), dst, nil); err == nil {
		t.Fatal("a cut stream passed")
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(got) != "old" {
		t.Fatalf("a.txt = %d bytes, want the old file", len(got))
	}
	if left, _ := os.ReadDir(dst); len(left) != 1 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

func TestCoversLooksAtParents(t *testing.T) {
	held := map[string]File{"a/b": {Held: true}}
	for p, want := range map[string]bool{"a/b": true, "a/b/c/d": true, "a": false, "a/bc": false, "x": false} {
		if Covers(held, p) != want {
			t.Errorf("Covers(%q) = %v", p, !want)
		}
	}
}
