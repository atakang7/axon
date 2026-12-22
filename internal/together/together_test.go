package together

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type words map[string]bool

var wordsMu sync.Mutex

func (w words) Take() (json.RawMessage, error) {
	wordsMu.Lock()
	defer wordsMu.Unlock()
	return json.Marshal(map[string]bool(w))
}
func (w words) Merge(_ string, raw json.RawMessage) error {
	wordsMu.Lock()
	defer wordsMu.Unlock()
	var o map[string]bool
	if err := json.Unmarshal(raw, &o); err != nil {
		return err
	}
	for k := range o {
		w[k] = true
	}
	return nil
}

func TestTheMachinesKnowTheSameAndShareTheWork(t *testing.T) {
	wasGone, wasEvery := Gone, Every
	Gone, Every = 300*time.Millisecond, 50*time.Millisecond
	defer func() { Gone, Every = wasGone, wasEvery }()
	ctx := context.Background()
	var at []Machine
	jobs, steady := map[string][]string{}, map[string]int{}
	group := func(name, knows string) (*Group, words, *httptest.Server) {
		w := words{knows: true}
		g := &Group{Self: name, Parts: map[string]Part{"w": w}, Others: func(context.Context) []Machine { return at },
			Allow: func(*http.Request) bool { return name != "work" }, Busy: func() []string { return jobs[name] }, Steady: func() int { return steady[name] }}
		srv := httptest.NewServer(g)
		t.Cleanup(srv.Close)
		at = append(at, Machine{Name: name, BaseURL: srv.URL})
		return g, w, srv
	}
	pc, pcW, pcSrv := group("pc", "a")
	attic, atticW, _ := group("attic", "b")
	lab, labW, _ := group("lab", "c")
	work, _, _ := group("work", "secret") // shares nothing with us

	if pc.Mine("phone", "pc") {
		t.Error("it began before it knew what the others do")
	}
	for range 2 {
		for _, g := range []*Group{pc, attic, lab, work} {
			g.meet(ctx)
		}
	}
	for _, w := range []words{pcW, atticW, labW} {
		if len(w) != 3 || w["secret"] {
			t.Errorf("knows %v", w)
		}
	}
	who := func(want string) {
		t.Helper()
		for name, g := range map[string]*Group{"pc": pc, "attic": attic, "lab": lab} {
			if name == "pc" && want != "pc" {
				continue // it is off
			}
			if got := g.Mine("phone", "pc"); got != (name == want) {
				t.Errorf("%s: %v, and it should be %s", name, got, want)
			}
		}
	}
	who("pc")
	time.Sleep(Gone + 50*time.Millisecond)
	who("pc") // they slept through it: that does not make it off
	pcSrv.CloseClientConnections()
	pcSrv.Config.Handler = http.NotFoundHandler()
	attic.meet(ctx)
	lab.meet(ctx)
	who("pc") // one question without an answer can be a network just waking up
	time.Sleep(Gone)
	attic.meet(ctx)
	lab.meet(ctx)
	who("attic")
	steady["attic"], steady["lab"] = 3, 7
	meet := func() { attic.meet(ctx); lab.meet(ctx) }
	meet()
	who("lab") // the one that is always on stands in, whatever its name
	steady["attic"] = 0
	meet()
	who("attic") // an older Axon does not say, and both must still agree
	steady["lab"] = 0
	meet()

	// Back again: it waits until the other has let go.
	jobs["attic"] = []string{"phone"}
	pc.meet(ctx)
	if pc.Mine("phone", "pc") {
		t.Error("two at once")
	}
	if pc.LastDone("phone").IsZero() {
		t.Error("it does not know that another did it")
	}
	jobs["attic"] = nil
	pc.meet(ctx)
	if !pc.Mine("phone", "pc") {
		t.Error("nobody does it")
	}
}
