package roster

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestLocalAgentsAreFound(t *testing.T) {
	store := &LocalStore{Dir: t.TempDir(), Machine: "pc", PIDAlive: func(int) bool { return true }}
	card, _ := json.Marshal(AgentCard{PID: 1234, Name: "axon", Topic: "refactor voice", State: "idle"})
	if err := WriteAtomic(filepath.Join(store.AgentsDir(), "1234.json"), card); err != nil {
		t.Fatal(err)
	}
	cards, err := store.List(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("list: %+v %v", cards, err)
	}
	store.PIDAlive = func(int) bool { return false }
	if cards, _ := store.List(context.Background()); len(cards) != 0 {
		t.Errorf("an agent that ended is still listed: %+v", cards)
	}
}
