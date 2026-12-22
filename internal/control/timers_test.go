package control

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/timers"
)

// Two machines that share a timer list it once, and one only the other machine
// has is stopped there.
func TestASharedTimerIsListedOnce(t *testing.T) {
	ctx := context.Background()
	shared, there := NewManager("pc", nil), NewManager("lab", nil)
	pcKnows, labKnows := stream.Open(filepath.Join(t.TempDir(), "stream")), stream.Open(filepath.Join(t.TempDir(), "stream"))
	shared.SetTimers(timers.New(pcKnows))
	there.SetTimers(timers.New(labKnows))
	srv := httptest.NewServer(Handler(there))
	defer srv.Close()
	shared.SetPeerDiscovery(func(context.Context) []PeerNode {
		return []PeerNode{{Name: "pc", Local: true}, {Name: "lab", BaseURL: srv.URL}}
	})
	if _, err := shared.Spawn(ctx, SpawnSpec{Kind: KindTimer, Name: "tea", Seconds: 600}); err != nil {
		t.Fatal(err)
	}
	data, err := pcKnows.Take()
	if err != nil {
		t.Fatal(err)
	}
	if err := labKnows.Merge("pc", data); err != nil {
		t.Fatal(err)
	}
	if _, err := there.Spawn(ctx, SpawnSpec{Kind: KindTimer, Name: "lab only", Seconds: 900}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	all := shared.MeshOverview(ctx, true).Agents
	for _, a := range all {
		got[a.Name] = a.Machine
	}
	if len(all) != 2 || got["tea"] != "pc" || got["lab only"] != "lab" {
		t.Errorf("under way: %+v", all)
	}
}

// An agent and the one checking it are one thing under way.
func TestACheckIsPartOfTheWork(t *testing.T) {
	got := foldChecks([]AgentState{{ID: "a", Status: StatusIdle}, {ID: "b", Status: StatusIdle},
		{ID: "c", For: "a", Runner: "claude", Turn: 2, Status: StatusWorking}, {ID: "d", For: "b", Status: StatusIdle}})
	if len(got) != 2 || got[0].Status != StatusWorking || got[0].CurrentStep != "being checked by claude, round 2" || got[1].Status != StatusIdle {
		t.Errorf("%+v", got)
	}
}
