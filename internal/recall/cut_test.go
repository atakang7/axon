package recall

import (
	"os"
	"path/filepath"
	"testing"
)

// What is remembered right after a power cut is still known the next time.
func TestWhatIsRememberedAfterACutOffLineIsKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.jsonl")
	if err := os.WriteFile(p, []byte(`{"id":"m1","kind":"tas`), 0o600); err != nil {
		t.Fatal(err)
	}
	mem, err := OpenMemory(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Add(t.Context(), MemoryRecord{Kind: "taste", Key: "tabs", Text: "Always tabs, never spaces.", Quote: "always tabs"}); err != nil {
		t.Fatal(err)
	}
	if mem, err = OpenMemory(p, nil); err != nil || mem.Len() != 1 {
		t.Fatalf("known after a restart: %d (%v), want 1", mem.Len(), err)
	}
}
