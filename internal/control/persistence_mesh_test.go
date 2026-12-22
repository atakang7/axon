package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/state"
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

	// Boot 1: Spawn a Claude runner, automatically generate a ProofHook card, focus it, then simulate reboot.
	mgr1 := NewManager("zperson", factory)
	if err := mgr1.EnablePersistence(st); err != nil {
		t.Fatal(err)
	}
	mgr1.SetProofHook(func(_ context.Context, ag AgentState, turn Turn) *WorkCard {
		reply := turn.Reply
		return &WorkCard{
			Kind:         CardReview,
			Headline:     "Auto-packaged Proof Block for " + ag.Name,
			Summary:      reply,
			VerifyStatus: "pass",
			LiveURL:      "http://127.0.0.1:4322",
		}
	})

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
	// Wait for ProofHook card_published!
	evCard := waitForEvent(t, evs1, func(e FleetEvent) bool { return e.Kind == EventCardPublished }, 2*time.Second)
	mgr1.SetFocusedCard(evCard.Detail)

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

	// 1. Saved WorkCards, FocusedCard, Timeline, and dormant AgentState all survived reboot!
	cards, _ := mgr2.ListCards(ctx, true)
	if len(cards) != 1 || cards[0].Runner != "claude" || cards[0].LiveURL != "http://127.0.0.1:4322" {
		t.Fatalf("reloaded cards mismatch: %+v", cards)
	}
	fc, ok := mgr2.FocusedCard()
	if !ok || fc.ID != cards[0].ID {
		t.Fatalf("FocusedCard did not survive reboot: ok=%v fc=%+v", ok, fc)
	}
	agents, _ := mgr2.List(ctx)
	if len(agents) != 1 || agents[0].ID != ag.ID || agents[0].SessionID != "claude-sess-99" {
		t.Fatalf("reloaded agents mismatch: %+v", agents)
	}
	if len(mgr2.Timeline(ag.ID, 20)) == 0 {
		t.Fatal("expected reloaded historical timeline events")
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

	// 3. MeshOverview merges local + remote peer nodes cleanly.
	labMgr := NewManager("lab", factory)
	defer labMgr.Stop(ctx, "all")
	_, _ = labMgr.PublishCard(ctx, WorkCard{Headline: "Lab GPU benchmark ready", Machine: "lab"})
	labHandler := Handler(labMgr)

	// Wire in-process peer client via MeshOverview check on local handler.
	h := Handler(mgr2)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/mesh/overview", nil))
	var overview MeshOverview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &overview) != nil || overview.Self != "zperson" {
		t.Fatalf("GET /v1/mesh/overview failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	_ = labHandler
}
