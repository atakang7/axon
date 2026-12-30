package control

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
)

func TestE2E_WorkCardLifecycleBoardAndArtifacts(t *testing.T) {
	mgr := NewManager("zperson", func(_ context.Context, spec SpawnSpec, sessionID string) (WorkerHandle, error) {
		return &fakeWorker{pid: 5100, sessionID: sessionID, cfg: spec, stepDelay: 10 * time.Millisecond}, nil
	})
	defer mgr.Stop(context.Background(), "all")

	h := Handler(mgr)
	client := &HTTPClient{
		BaseURL: "http://control.local",
		HTTP:    netx.NewClient(netx.Options{Transport: handlerTransport{h}}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := mgr.Subscribe(ctx)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	// 1. Spawn a live agent that will emit a WorkCard.
	st, err := client.Spawn(ctx, SpawnSpec{Name: "landing-designer"})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}

	// 2. Stage a local artifact file (e.g. screenshot) and publish a WorkCard.
	imgPath := filepath.Join(t.TempDir(), "hero.png")
	wantBytes := []byte("fake-png-bytes-12345")
	if err := os.WriteFile(imgPath, wantBytes, 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}

	card, err := client.PublishCard(ctx, WorkCard{
		AgentID:  st.ID,
		Project:  "axon-web",
		Kind:     CardReview,
		Headline: "Hero section v2 ready",
		Summary:  "Swapped gradient and tightened CTA spacing.",
		Question: "Ship this or tweak contrast?",
		Artifacts: []Artifact{
			{Type: "image", Path: imgPath, Caption: "Desktop hero"},
			{Type: "url", Href: "http://localhost:3000", Caption: "Live preview"},
		},
	})
	if err != nil {
		t.Fatalf("PublishCard: %v", err)
	}
	if card.ID == "" || card.Status != CardOpen || card.Machine != "zperson" {
		t.Fatalf("unexpected card: %+v", card)
	}

	evPub := waitForEvent(t, events, func(e FleetEvent) bool { return e.Kind == EventCardPublished }, 2*time.Second)
	if evPub.Detail != card.ID || evPub.AgentID != st.ID {
		t.Fatalf("unexpected EventCardPublished: %+v", evPub)
	}

	// 3. ListCards(openOnly=true) returns the open card with its artifacts.
	openCards, err := client.ListCards(ctx, true)
	if err != nil || len(openCards) != 1 || openCards[0].ID != card.ID || len(openCards[0].Artifacts) != 2 {
		t.Fatalf("ListCards(openOnly=true) = (%+v, %v)", openCards, err)
	}

	// 4. GET /board serves the live HTML board UI.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/board", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Axon Control Center") {
		t.Fatalf("GET /board status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// 5. GET /v1/artifact?path=... serves the local artifact bytes.
	recArt := httptest.NewRecorder()
	h.ServeHTTP(recArt, httptest.NewRequest(http.MethodGet, "/v1/artifact?path="+url.QueryEscape(imgPath), nil))
	gotBytes, _ := io.ReadAll(recArt.Result().Body)
	if recArt.Code != http.StatusOK || string(gotBytes) != string(wantBytes) {
		t.Fatalf("GET /v1/artifact status=%d body=%q", recArt.Code, string(gotBytes))
	}

	// 6. ReplyCard resolves the card and steers the owning live agent with the reply text.
	resolved, err := client.ReplyCard(ctx, card.ID, CardReply{
		Action: "revise",
		Text:   "Make the headline 20% larger",
	})
	if err != nil {
		t.Fatalf("ReplyCard: %v", err)
	}
	if resolved.Status != CardResolved || resolved.ResolvedAt == nil || resolved.Reply != "Make the headline 20% larger" {
		t.Fatalf("unexpected resolved card: %+v", resolved)
	}

	waitForEvent(t, events, func(e FleetEvent) bool {
		return e.Kind == EventCardResolved && e.Detail == card.ID
	}, 2*time.Second)

	evDone := waitForEvent(t, events, func(e FleetEvent) bool {
		return e.Kind == EventTurnDone && e.AgentID == st.ID
	}, 2*time.Second)
	if !strings.Contains(evDone.Summary, "Make the headline 20% larger") {
		t.Fatalf("agent did not receive WorkCard reply: %q", evDone.Summary)
	}

	// Open-only list is now empty; full list still retains history.
	openAfter, err := client.ListCards(ctx, true)
	if err != nil || len(openAfter) != 0 {
		t.Fatalf("ListCards(openOnly=true) after reply = (%d, %v), want 0", len(openAfter), err)
	}
	allAfter, err := client.ListCards(ctx, false)
	if err != nil || len(allAfter) != 1 || allAfter[0].Status != CardResolved {
		t.Fatalf("ListCards(openOnly=false) = (%+v, %v)", allAfter, err)
	}

	// 7. Replying with action="stop" stops the owning agent.
	card2, err := client.PublishCard(ctx, WorkCard{
		AgentID:  st.ID,
		Kind:     CardDecision,
		Headline: "Continue refactor?",
	})
	if err != nil {
		t.Fatalf("PublishCard 2: %v", err)
	}
	if _, err := client.ReplyCard(ctx, card2.ID, CardReply{Action: "stop"}); err != nil {
		t.Fatalf("ReplyCard stop: %v", err)
	}
	agents, err := client.List(ctx)
	if err != nil || len(agents) != 0 {
		t.Fatalf("List after card stop = (%d, %v), want 0", len(agents), err)
	}

	// 8. Replying to an unknown card ID returns an error.
	if _, err := client.ReplyCard(ctx, "card-missing", CardReply{Action: "approve"}); err == nil {
		t.Fatal("expected error for missing card ID")
	}
}

func TestReplyThatCannotArriveLeavesTheCardOpen(t *testing.T) {
	m := NewManager("pc", nil)
	ctx := context.Background()
	c, err := m.PublishCard(ctx, WorkCard{AgentID: "gone", Headline: "The cart is blue"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReplyCard(ctx, c.ID, CardReply{Text: "darker"}); err == nil {
		t.Fatal("a lost reply was reported as delivered")
	}
	if open, _ := m.ListCards(ctx, true); len(open) != 1 {
		t.Fatal("the card was closed although nobody got the reply")
	}
	if _, err := m.ReplyCard(ctx, c.ID, CardReply{Action: "approve"}); err != nil {
		t.Fatalf("approving finished work: %v", err)
	}
}

func TestReplyToAGoneAgentStartsASuccessor(t *testing.T) {
	m := NewManager("pc", func(_ context.Context, spec SpawnSpec, session string) (WorkerHandle, error) {
		return &fakeWorker{pid: 1, sessionID: session, cfg: spec, stepDelay: time.Millisecond}, nil
	})
	ctx := context.Background()
	defer m.Stop(ctx, "all")
	events, _ := m.Subscribe(ctx)
	c, _ := m.PublishCard(ctx, WorkCard{AgentID: "gone", Cwd: t.TempDir(), Headline: "The cart is blue"})
	got, err := m.ReplyCard(ctx, c.ID, CardReply{Text: "darker"})
	if err != nil || got.AgentID == "gone" || got.AgentID == "" {
		t.Fatalf("maker %q, err %v", got.AgentID, err)
	}
	ev := waitForEvent(t, events, func(e FleetEvent) bool { return e.Kind == EventTurnDone && e.AgentID == got.AgentID }, 2*time.Second)
	if !strings.Contains(ev.Summary, "darker") || !strings.Contains(ev.Summary, "The cart is blue") {
		t.Fatalf("successor was not told enough: %q", ev.Summary)
	}
}
