package control

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/state"
)

func TestE2E_DurableStateCrashReloadAndSessionRehydration(t *testing.T) {
	stateDir := t.TempDir()
	st, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var resumedSessions []string
	var prompts []string

	factory := func(_ context.Context, spec SpawnSpec, sessionID string) (WorkerHandle, error) {
		mu.Lock()
		resumedSessions = append(resumedSessions, spec.Runner+":"+sessionID)
		mu.Unlock()
		return &fakeWorker{pid: 7777, sessionID: sessionID, cfg: spec, stepDelay: 5 * time.Millisecond}, nil
	}
	_ = prompts

	// Boot 1: Spawn a Claude runner, get the card of its finished turn, then simulate reboot.
	mgr1 := NewManager("zperson", factory)
	if err := mgr1.EnablePersistence(st); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	evs1, _ := mgr1.Subscribe(ctx)
	ag, err := mgr1.Spawn(ctx, SpawnSpec{
		Name:          "auth-api",
		Runner:        "claude",
		SessionID:     "claude-sess-99",
		Cwd:           stateDir,
		InitialPrompt: "Build JWT login endpoint",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Wait for the finished turn's card.
	waitForEvent(t, evs1, func(e FleetEvent) bool { return e.Kind == EventCardPublished }, 2*time.Second)

	// Boot 2: Fresh Manager on the SAME state.Store (simulating PC reboot / daemon restart).
	st2, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	var rebootWorker *fakeWorker
	mgr2 := NewManager("zperson", func(_ context.Context, spec SpawnSpec, sessionID string) (WorkerHandle, error) {
		mu.Lock()
		resumedSessions = append(resumedSessions, "rehydrated:"+spec.Runner+":"+sessionID)
		mu.Unlock()
		rebootWorker = &fakeWorker{pid: 8888, sessionID: sessionID, cfg: spec, stepDelay: 5 * time.Millisecond}
		return rebootWorker, nil
	})
	if err := mgr2.EnablePersistence(st2); err != nil {
		t.Fatal(err)
	}
	defer mgr2.Stop(ctx, "all")

	// 1. Saved WorkCards and dormant AgentState all survived reboot!
	cards, _ := mgr2.ListCards(ctx, true)
	if len(cards) != 1 || cards[0].Runner != "claude" || cards[0].Cwd != stateDir {
		t.Fatalf("reloaded cards mismatch: %+v", cards)
	}
	agents, _ := mgr2.List(ctx)
	if len(agents) != 1 || agents[0].ID != ag.ID || agents[0].SessionID != "claude-sess-99" {
		t.Fatalf("reloaded agents mismatch: %+v", agents)
	}

	// 2. Replying to the pre-reboot WorkCard transparently rehydrates claude-sess-99 and steers it!
	evs2, _ := mgr2.Subscribe(ctx)
	_, err = mgr2.ReplyCard(ctx, cards[0].ID, CardReply{
		Action: "revise",
		Text:   "Add rate limiting to login",
	})
	if err != nil {
		t.Fatalf("ReplyCard after reboot: %v", err)
	}
	doneEv := waitForEvent(t, evs2, func(e FleetEvent) bool { return e.Kind == EventTurnDone }, 2*time.Second)
	if !strings.Contains(doneEv.Summary, "Add rate limiting to login") || !strings.Contains(doneEv.Summary, "session=claude-sess-99") {
		t.Fatalf("rehydrated worker did not resume claude-sess-99 with card feedback: %q", doneEv.Summary)
	}

}
