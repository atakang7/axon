package together

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func TestTheMachinesKnowTheSameAndShareTheWork(t *testing.T) {
	wasGone, wasEvery := Gone, Every
	Gone, Every = 300*time.Millisecond, 50*time.Millisecond
	defer func() { Gone, Every = wasGone, wasEvery }()
	ctx := context.Background()
	var at []Machine
	jobs, steady := map[string][]string{}, map[string]int{}
	group := func(name, knows string) (*Group, *stream.Stream, *httptest.Server) {
		w := stream.New()
		_ = w.Say(knows, true)
		g := &Group{Self: name, Known: w, Others: func(context.Context) []Machine { return at },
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
	for _, w := range []*stream.Stream{pcW, atticW, labW} {
		if len(w.All("")) != 3 || w.Get("secret", new(bool)) {
			t.Errorf("knows %v", w.All(""))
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
	jobs["lab"] = []string{"phone"}
	meet()
	if does, steady := attic.Doing("LAB"); len(does) != 1 || does[0] != "phone" || steady != Always {
		t.Errorf("the lab does %v, steady %d", does, steady)
	}
	if does, steady := lab.Doing("pc"); does != nil || steady != 0 {
		t.Errorf("a computer that is off does %v, steady %d", does, steady)
	}
	jobs["lab"] = nil
	meet()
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
