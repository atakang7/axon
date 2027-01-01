package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The cards of every machine are read together, and one that is off is left
// out without spoiling the rest.
func TestEveryCardComesFromEveryMachineThatAnswers(t *testing.T) {
	ctx := context.Background()
	lab := NewManager("lab", nil)
	var auth string
	labAPI := Handler(lab)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		labAPI.ServeHTTP(w, r)
	}))
	defer srv.Close()
	gone := httptest.NewServer(nil)
	gone.Close()

	here := NewManager("here", nil)
	here.SetPeerDiscovery(func(context.Context) []PeerNode {
		return []PeerNode{{Name: "here", Local: true}, {Name: "gone", BaseURL: gone.URL}, {Name: "no address"},
			{Name: "lab", BaseURL: srv.URL, Token: "secret"}}
	})
	if _, err := here.PublishCard(ctx, WorkCard{Headline: "Older"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // a clock on Windows may stand still for 15
	if _, err := lab.PublishCard(ctx, WorkCard{Headline: "Newer"}); err != nil {
		t.Fatal(err)
	}
	cards := here.EveryCard(ctx)
	if len(cards) != 2 || cards[0].Machine != "lab" || cards[1].Machine != "here" {
		t.Fatalf("got %+v", cards)
	}
	if auth != "Bearer secret" {
		t.Errorf("the other machine got authorization %q", auth)
	}
}
