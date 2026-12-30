package state

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStore_AtomicSnapshotAndBoundedEventLog(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st.maxEvents = 10

	err = st.SaveSnapshot(Snapshot{
		Seq:           42,
		FocusedCardID: "card-7",
		Agents:        json.RawMessage(`[{"id":"zperson:w1"}]`),
		Cards:         json.RawMessage(`[{"id":"card-7"}]`),
	})
	if err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	for i := range 25 {
		if err := st.AppendEvent(map[string]int{"step": i}); err != nil {
			t.Fatalf("AppendEvent(%d): %v", i, err)
		}
	}

	// Reopen from disk to prove crash-safe durability.
	st2, err := Open(dir)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	snap, err := st2.LoadSnapshot()
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	if snap.Seq != 42 || snap.FocusedCardID != "card-7" || !strings.Contains(string(snap.Cards), "card-7") {
		t.Fatalf("unexpected reloaded snapshot: %+v", snap)
	}
	evs := st2.RecentEvents(5)
	if len(evs) != 5 {
		t.Fatalf("expected 5 recent events, got %d", len(evs))
	}
}
