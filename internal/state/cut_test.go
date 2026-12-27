package state

import (
	"os"
	"path/filepath"
	"testing"
)

// A line that a power cut left half written neither takes the next event with
// it nor is handed on as one.
func TestTheEventAfterACutOffLineIsKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(`{"kind":"turn_do`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendEvent(map[string]string{"kind": "spawned"}); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	got := s.RecentEvents(0)
	if len(got) != 1 || string(got[0]) != `{"kind":"spawned"}` {
		t.Fatalf("after a restart: %s", got)
	}
}
