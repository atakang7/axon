package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestASnapshotOutlivesTheProgram(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if snap, err := st.LoadSnapshot(); err != nil || snap.Seq != 0 {
		t.Fatalf("before anything was saved: %+v, %v", snap, err)
	}
	if err := st.SaveSnapshot(Snapshot{Seq: 42, Cards: json.RawMessage(`[{"id":"card-7"}]`)}); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := again.LoadSnapshot()
	if err != nil || snap.Seq != 42 || !strings.Contains(string(snap.Cards), "card-7") || snap.UpdatedAt.IsZero() {
		t.Fatalf("read back %+v, %v", snap, err)
	}
}

// Older releases also saved which card was in focus.
func TestAnOldSnapshotStillLoads(t *testing.T) {
	dir := t.TempDir()
	old := `{"seq":9,"focused_card_id":"card-7","agents":[{"id":"pc:w1"}],"cards":[{"id":"card-7"}]}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := st.LoadSnapshot()
	if err != nil || snap.Seq != 9 || !strings.Contains(string(snap.Agents), "pc:w1") {
		t.Fatalf("read back %+v, %v", snap, err)
	}
}
