package voice

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLocalAgentsAreFoundAndReached(t *testing.T) {
	store := &LocalStore{Dir: t.TempDir(), Machine: "pc", PIDAlive: func(int) bool { return true }}
	card, _ := json.Marshal(AgentCard{PID: 1234, Name: "axon", Topic: "refactor voice", State: "idle"})
	if err := WriteAtomic(filepath.Join(store.AgentsDir(), "1234.json"), card); err != nil {
		t.Fatal(err)
	}
	cards, err := store.List(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("list: %+v %v", cards, err)
	}
	for _, by := range []string{"pc:1234", "1234", "AXON", "refactor"} {
		if c, ok := Resolve(cards, by); !ok || c.PID != 1234 {
			t.Errorf("%q did not find the agent", by)
		}
	}
	if _, ok := Resolve(cards, "video"); ok {
		t.Error("found an agent that is not there")
	}
	if _, err := store.Send(context.Background(), cards[0], VoiceCommand{Text: "run tests"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(store.Dir, "1234.in.json"))
	if err != nil || !strings.Contains(string(raw), "run tests") || !strings.Contains(string(raw), `"dispatch"`) {
		t.Fatalf("inbox: %s %v", raw, err)
	}
	store.PIDAlive = func(int) bool { return false }
	if cards, _ := store.List(context.Background()); len(cards) != 0 {
		t.Errorf("an agent that ended is still listed: %+v", cards)
	}
}
