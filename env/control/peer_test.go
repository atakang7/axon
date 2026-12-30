package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// Control Center is one page for every machine: it steers a remote card
// through the daemon it is served by, and voice hears which card is open.
func TestPeerCardsAreFocusedAndAnsweredFromOnePage(t *testing.T) {
	ctx := context.Background()
	factory := func(_ context.Context, spec SpawnSpec, _ string) (WorkerHandle, error) {
		return &fakeWorker{pid: 1, cfg: spec}, nil
	}
	lab := NewManager("lab", factory)
	var auth string
	labAPI := Handler(lab)
	labSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		labAPI.ServeHTTP(w, r)
	}))
	defer labSrv.Close()
	card, err := lab.PublishCard(ctx, WorkCard{Headline: "Green button", Kind: CardReview})
	if err != nil {
		t.Fatal(err)
	}

	here := NewManager("zperson", factory)
	here.SetPeerDiscovery(func(context.Context) []PeerNode {
		return []PeerNode{{Name: "zperson", Local: true}, {Name: "lab", BaseURL: labSrv.URL, Token: "secret"}}
	})
	srv := httptest.NewServer(Handler(here))
	defer srv.Close()
	post := func(path, body string) int {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := post("/v1/focus", `{"card_id":"`+card.ID+`","machine":"lab"}`); code >= 300 {
		t.Fatalf("focus: %d", code)
	}
	cli := &HTTPClient{BaseURL: srv.URL}
	if got, ok := cli.FocusedCard(ctx); !ok || got.Headline != "Green button" || got.Machine != "lab" {
		t.Errorf("focused card: %v %+v", ok, got)
	}
	if code := post("/v1/peer/lab/cards/"+card.ID+"/reply", `{"action":"approve"}`); code >= 300 {
		t.Errorf("remote reply: %d", code)
	}
	if auth != "Bearer secret" {
		t.Errorf("peer got authorization %q", auth)
	}
	if open, _ := lab.ListCards(ctx, true); len(open) != 0 {
		t.Errorf("card still open on lab: %+v", open)
	}
	if code := post("/v1/peer/nowhere/cards", `{}`); code != http.StatusNotFound {
		t.Errorf("unknown machine: %d", code)
	}
	post("/v1/focus", `{"card_id":""}`)
	if _, ok := cli.FocusedCard(ctx); ok {
		t.Error("focus was not cleared")
	}
}

func TestClipTextNeverCutsACharacter(t *testing.T) {
	for n := 1; n < 12; n++ {
		if s := clipText("günaydın dünya", n); !utf8.ValidString(s) {
			t.Errorf("clip at %d: %q", n, s)
		}
	}
}
