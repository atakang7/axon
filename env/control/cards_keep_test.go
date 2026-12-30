package control

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestOldResultsMakeRoomAnsweredOnesFirst(t *testing.T) {
	m := NewManager("pc", nil)
	m.cards = map[string]WorkCard{}
	start := time.Now().Add(-time.Hour)
	for i := range maxCards {
		c := WorkCard{ID: fmt.Sprint(i), Status: CardOpen, CreatedAt: start.Add(time.Duration(i) * time.Second)}
		if i == 7 {
			c.Status = CardResolved
		}
		m.cards[c.ID] = c
	}
	m.focusedCardID = "0"
	for _, id := range []string{"new", "newer"} {
		if _, err := m.PublishCard(context.Background(), WorkCard{ID: id, Headline: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.cards) != maxCards {
		t.Fatalf("%d results kept, want %d", len(m.cards), maxCards)
	}
	for id, want := range map[string]bool{"7": false, "0": true, "1": false, "2": true, "new": true, "newer": true} {
		if _, ok := m.cards[id]; ok != want {
			t.Errorf("result %s kept = %v, want %v", id, ok, want)
		}
	}
}
