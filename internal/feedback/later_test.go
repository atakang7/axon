package feedback

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
)

// farMachine is a real other machine that can go dark, and one that can go
// dark after taking a request but before answering it.
type farMachine struct {
	mgr       *control.Manager
	off, mute atomic.Bool
	replies   atomic.Int32
}

func awayPair(t *testing.T) (*farMachine, Mesh, control.WorkCard) {
	t.Helper()
	m := control.NewManager("pc", nil)
	card, err := m.PublishCard(context.Background(), control.WorkCard{Headline: "The cart is blue", Project: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	far, mesh := awayFrom(t, m)
	return far, mesh, card
}

func awayFrom(t *testing.T, m *control.Manager) (*farMachine, Mesh) {
	t.Helper()
	far := &farMachine{mgr: m}
	h := control.Handler(m)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if far.off.Load() {
			panic(http.ErrAbortHandler)
		}
		if r.Method == http.MethodPost {
			far.replies.Add(1)
			if far.mute.Load() {
				h.ServeHTTP(httptest.NewRecorder(), r)
				far.off.Store(true)
				panic(http.ErrAbortHandler)
			}
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	near := control.NewManager("laptop", nil)
	near.SetPeerDiscovery(func(context.Context) []control.PeerNode {
		return []control.PeerNode{{Name: "laptop", Local: true}, {Name: "pc", BaseURL: srv.URL}}
	})
	return far, Mesh{Manager: near}
}

func (f *farMachine) reply(t *testing.T) string {
	t.Helper()
	cards, err := f.mgr.ListCards(context.Background(), false)
	if err != nil || len(cards) != 1 {
		t.Fatal(cards, err)
	}
	return cards[0].Reply
}

func TestWordsForAComputerThatIsOffWaitForIt(t *testing.T) {
	ctx := context.Background()
	far, mesh, card := awayPair(t)
	// A result of this machine with the same number must not get the words.
	if own, _ := mesh.Manager.PublishCard(ctx, control.WorkCard{Headline: "Mine"}); own.ID != card.ID {
		t.Fatalf("want the same number, got %s and %s", own.ID, card.ID)
	}
	file := filepath.Join(t.TempDir(), "waiting.json")
	r := New(mesh)
	r.Keep(stream.New(), file)
	r.Tell(card)
	far.off.Store(true)
	about := Words{CardID: card.ID, Machine: "pc"}
	for _, text := range []string{"darker", "and bigger"} {
		about.Text = text
		got, err := r.Say(ctx, about)
		if err != nil || !got.Waiting || got.Line != "I can't reach pc right now. I'll pass it on when it's back." {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	_, err := r.Say(ctx, Words{Text: "undo that", CardID: card.ID, Machine: "pc"})
	var away *AwayError
	if !errors.As(err, &away) {
		t.Fatalf("an undo cannot wait, got %v", err)
	}

	r = New(mesh) // restarted
	r.Keep(stream.New(), file)
	r.passOnAll(ctx)
	if far.replies.Load() != 0 {
		t.Fatal("it is still off")
	}
	far.off.Store(false)
	r.passOnAll(ctx)
	r.passOnAll(ctx)
	if n := far.replies.Load(); n != 2 || far.reply(t) != "and bigger" {
		t.Fatalf("%d arrived, the last is %q", n, far.reply(t))
	}
	if cards, _ := mesh.Manager.ListCards(ctx, false); cards[0].Reply != "" {
		t.Fatal("the wrong machine got the words")
	}
	r = New(mesh)
	r.Keep(stream.New(), file)
	if _, ok := r.nextFor(""); ok {
		t.Fatal("delivered words come back after a restart")
	}
}

// hearer is a worker that writes down what it is told.
type hearer struct{ heard chan string }

func (hearer) PID() int { return 1 }
func (h hearer) Step(_ context.Context, said string, _ func(string)) (string, error) {
	h.heard <- said
	return "done", nil
}
func (hearer) Configure(control.ConfigPatch) error { return nil }
func (hearer) Close() error                        { return nil }

func (h hearer) once(t *testing.T, text string) {
	t.Helper()
	select {
	case said := <-h.heard:
		if !strings.Contains(said, text) {
			t.Fatalf("heard %q, want %q", said, text)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("never heard %q", text)
	}
	select {
	case said := <-h.heard:
		t.Fatalf("heard again: %q", said)
	case <-time.After(100 * time.Millisecond):
	}
}

func working(t *testing.T) (*control.Manager, hearer, control.WorkCard) {
	t.Helper()
	h := hearer{make(chan string, 9)}
	m := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) { return h, nil })
	t.Cleanup(func() { _ = m.Stop(context.Background(), "all") })
	st, err := m.Spawn(context.Background(), control.SpawnSpec{Name: "shop", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	card, err := m.PublishCard(context.Background(), control.WorkCard{Headline: "The button is blue", Project: "shop", AgentID: st.ID})
	if err != nil {
		t.Fatal(err)
	}
	return m, h, card
}

func TestWordsThatArrivedUnconfirmedAreHeardOnce(t *testing.T) {
	ctx := context.Background()
	m, h, card := working(t)
	far, mesh := awayFrom(t, m)
	r := New(mesh)
	far.mute.Store(true)
	got, err := r.Say(ctx, Words{Text: "darker", CardID: card.ID, Machine: "pc"})
	if err != nil || !got.Waiting {
		t.Fatalf("%+v, %v", got, err)
	}
	far.mute.Store(false)
	far.off.Store(false)
	r.passOnAll(ctx)
	if _, left := r.nextFor(""); left {
		t.Fatal("it still waits")
	}
	h.once(t, "darker")
}

// The daemon is started anew after it passed the user's words on and before it
// could say so. They are heard once, and nobody is told that it failed.
func TestAnAnswerHeardAsTheDaemonEndsIsHeardOnce(t *testing.T) {
	m, h, card := working(t)
	var api atomic.Pointer[Router]
	memory := stream.New()
	begin := func() {
		r := New(Mesh{Manager: m})
		r.Keep(memory, "")
		api.Store(r)
	}
	begin()
	api.Load().Claim(api.Load().Tell(card).ID)
	var cut atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut.CompareAndSwap(true, false) {
			api.Load().ServeHTTP(httptest.NewRecorder(), r)
			begin()
			panic(http.ErrAbortHandler)
		}
		api.Load().ServeHTTP(w, r)
	}))
	defer srv.Close()
	for _, text := range []string{"darker", "and bigger"} {
		cut.Store(true)
		got, err := Client{BaseURL: srv.URL}.Say(context.Background(), Words{Text: text})
		if err != nil || got.Line != "On it." || got.Card.ID != card.ID {
			t.Fatalf("%+v, %v", got, err)
		}
		h.once(t, text)
	}
}

// What was told on one computer is what "it" means on the next, also when
// something else is open there.
func TestItMeansTheSameOnTheirNextComputer(t *testing.T) {
	ctx := context.Background()
	far, mesh, card := awayPair(t)
	memory := stream.New()
	there := New(Mesh{Manager: far.mgr})
	there.Keep(memory, "")
	card.Machine = "pc"
	there.Claim(there.Tell(card).ID)
	if _, err := mesh.Manager.PublishCard(ctx, control.WorkCard{Headline: "The blog is up", Project: "blog"}); err != nil {
		t.Fatal(err)
	}
	here := New(mesh)
	here.Keep(memory, "")
	if got, err := here.Say(ctx, Words{Text: "make it darker"}); err != nil || got.Card.Project != "shop" || far.reply(t) != "make it darker" {
		t.Fatalf("%+v, %v", got, err)
	}
}

func TestWaitingWordsNobodyTakesAreSaid(t *testing.T) {
	far, mesh, card := awayPair(t)
	r := New(mesh)
	r.Tell(card)
	far.off.Store(true)
	card.ID = "card-99"
	if err := r.wait(waiting{Card: card, Reply: control.CardReply{Text: "darker"}}); err != nil {
		t.Fatal(err)
	}
	far.off.Store(false)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	r.passOnAll(ctx)
	var last string
	_ = r.Listen(ctx, 0, func(n News) error {
		if last = n.Line; strings.Contains(last, "darker") {
			stop()
		}
		return nil
	})
	if want := `pc is back, but what you said about shop didn't get through: "darker". Say it again as something new.`; last != want {
		t.Fatalf("heard %q", last)
	}
}

func TestComingBackPassesTheWordsOn(t *testing.T) {
	old := retryEvery
	retryEvery = 10 * time.Millisecond
	far, mesh, card := awayPair(t)
	r := New(mesh)
	r.Tell(card)
	far.off.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { mesh.Follow(ctx, r); close(done) }()
	defer func() { cancel(); <-done; retryEvery = old }()
	if _, err := r.Say(ctx, Words{Text: "darker", Project: "shop"}); err != nil {
		t.Fatal(err)
	}
	far.off.Store(false)
	for end := time.Now().Add(5 * time.Second); far.reply(t) != "darker"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the words never arrived")
		}
	}
}
