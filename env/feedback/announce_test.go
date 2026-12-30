package feedback

import (
	"context"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/env/control"
)

type stubWork struct {
	cards   []control.WorkCard
	replied []string
}

func (s *stubWork) Cards(context.Context) []control.WorkCard { return s.cards }
func (s *stubWork) Focused() (control.WorkCard, time.Time, bool) {
	return control.WorkCard{}, time.Time{}, false
}
func (s *stubWork) Reply(_ context.Context, _, cardID string, r control.CardReply) (control.WorkCard, error) {
	s.replied = append(s.replied, cardID+":"+r.Text)
	return control.WorkCard{ID: cardID, Project: "vlog", Headline: "Updated"}, nil
}

func TestAnnounce_ReachesListenerOnceAndPreservesShownCardSubject(t *testing.T) {
	card := control.WorkCard{ID: "card-1", Machine: "zperson", Project: "vlog", Headline: "Hero ready"}
	sw := &stubWork{cards: []control.WorkCard{card, {ID: "card-2", Machine: "zperson", Project: "other", Headline: "Other"}}}
	r := New(sw)

	// 1. Tell + Claim a real work card so "it" points to card-1.
	n1 := r.Tell(card)
	if !r.Claim(n1.ID) {
		t.Fatal("expected first Claim on card-1 to succeed")
	}

	// 2. Announce a finished timer and Claim it: listener receives it once,
	// second listener's Claim returns false, and "it" STILL resolves to card-1!
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	gotCh := make(chan News, 2)
	after := r.Latest()
	go func() {
		_ = r.Listen(ctx, after, func(n News) error {
			gotCh <- n
			return nil
		})
	}()
	time.Sleep(15 * time.Millisecond)

	tn := r.Announce("zperson", "Time's up: pasta")
	select {
	case heard := <-gotCh:
		if heard.Line != "Time's up: pasta." || heard.CardID != "" {
			t.Fatalf("unexpected announced news: %+v", heard)
		}
	case <-ctx.Done():
		t.Fatal("listener did not receive timer announcement")
	}

	if !r.Claim(tn.ID) {
		t.Fatal("expected first Claim on timer announcement to succeed")
	}
	if r.Claim(tn.ID) {
		t.Fatal("expected second Claim on timer announcement to return false")
	}

	// Saying "make it darker" with 2 open cards must STILL target card-1!
	if _, err := r.Say(context.Background(), Words{Text: "make it darker"}); err != nil {
		t.Fatalf("Say('make it darker') after timer announcement failed: %v", err)
	}
	if len(sw.replied) != 1 || sw.replied[0] != "card-1:make it darker" {
		t.Fatalf("expected reply routed to card-1, got %v", sw.replied)
	}
}
