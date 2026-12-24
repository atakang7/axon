package feedback

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/undo"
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
	_, err := r.Say(ctx, Words{Text: "stop", Action: "stop", CardID: card.ID, Machine: "pc"})
	var away *AwayError
	if !errors.As(err, &away) {
		t.Fatalf("that is about this moment only, got %v", err)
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

// painter writes the last word it is told into a.txt.
type painter struct{ dir string }

func (painter) PID() int { return 1 }
func (p painter) Step(_ context.Context, said string, _ func(string)) (string, error) {
	word := said[strings.LastIndex(said, " ")+1:]
	return "Wrote " + word, os.WriteFile(filepath.Join(p.dir, "a.txt"), []byte(word), 0o600)
}
func (painter) Configure(control.ConfigPatch) error { return nil }
func (painter) Close() error                        { return nil }

func TestAnUndoForAComputerThatIsOffWaitsForIt(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx, dir := context.Background(), t.TempDir()
	m := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return painter{dir}, nil
	})
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	m.SetProofHook(func(_ context.Context, _ control.AgentState, turn control.Turn) *control.WorkCard {
		return &control.WorkCard{Headline: turn.Reply}
	})
	t.Cleanup(func() { _ = m.Stop(ctx, "all") })
	is := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != want {
			t.Fatalf("the file says %q, want %q", b, want)
		}
	}
	a, err := m.Spawn(ctx, control.SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
	if err != nil {
		t.Fatal(err)
	}
	var card control.WorkCard
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		cards, _ := m.ListCards(ctx, false)
		if st, _ := m.Get(ctx, a.ID); len(cards) == 1 && st.Status == control.StatusIdle {
			card = cards[0]
			break
		}
		if time.Now().After(end) {
			t.Fatal("it never finished")
		}
	}
	card.Machine = "pc"

	far, mesh := awayFrom(t, m)
	r := New(mesh)
	r.Keep(stream.New(), filepath.Join(t.TempDir(), "waiting.json"))
	r.Tell(card)
	say := func(text string) {
		t.Helper()
		got, err := r.Say(ctx, Words{Text: text, CardID: card.ID, Machine: "pc"})
		if err != nil || !got.Waiting {
			t.Fatalf("%q: %+v, %v", text, got, err)
		}
	}
	back := func(want string) {
		t.Helper()
		far.off.Store(false)
		r.passOnAll(ctx)
		n := r.news[len(r.news)-1]
		if !strings.HasPrefix(n.Line, "pc is back.") || !strings.Contains(n.Line, want) || n.CardID != card.ID {
			t.Fatalf("the user is told %+v, want %q", n, want)
		}
		if !r.Claim(n.ID) {
			t.Fatal("it cannot be told")
		}
		far.off.Store(true)
	}

	far.off.Store(true)
	say("undo that")
	is("blue")
	back("Undone. One file")
	is("")

	// Said while it is off, the second is about what the first will have done.
	card.Undone = true
	r.show(card)
	say("bring it back")
	say("undo that")
	say("put it back")
	back("It's back")
	is("blue")

	// What was changed since is not lost, and "anyway" is about that result.
	say("undo that")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	back("undo it anyway")
	is("mine")
	far.off.Store(false)
	if got, err := r.Say(ctx, Words{Text: "undo it anyway"}); err != nil || !strings.HasPrefix(got.Line, "Undone.") {
		t.Fatalf("%+v, %v", got, err)
	}
	is("")
}

// atWork is a painter whose agent can be kept at its work.
type atWork struct {
	painter
	go_ chan struct{}
}

func (a atWork) Step(ctx context.Context, said string, note func(string)) (string, error) {
	if strings.Contains(said, "long") {
		select {
		case <-a.go_:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		word := said[strings.LastIndex(said, " ")+1:]
		return "Wrote " + word, os.WriteFile(filepath.Join(a.dir, word+".txt"), []byte(word), 0o600)
	}
	return a.painter.Step(ctx, said, note)
}

func TestAnUndoWaitsUntilTheAgentIsFree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, where := range []string{"here", "on another computer"} {
		t.Run(where, func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			dir, done := t.TempDir(), make(chan struct{})
			m := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
				return atWork{painter{dir}, done}, nil
			})
			m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
			m.SetProofHook(func(_ context.Context, _ control.AgentState, turn control.Turn) *control.WorkCard {
				return &control.WorkCard{Headline: turn.Reply}
			})
			mesh := Mesh{Manager: m}
			if where != "here" {
				_, mesh = awayFrom(t, m)
			}
			file := filepath.Join(t.TempDir(), "waiting.json")
			r := New(mesh)
			r.Keep(stream.New(), file)
			followed := make(chan struct{})
			go func() { defer close(followed); mesh.Follow(ctx, r) }()
			t.Cleanup(func() { stop(); <-followed; _ = m.Stop(context.Background(), "all") })
			until := func(what string, ok func() bool) {
				t.Helper()
				for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("never: " + what)
					}
				}
			}
			is := func(name, want string) bool {
				b, _ := os.ReadFile(filepath.Join(dir, name))
				return string(b) == want
			}
			told := func(part string) func() bool {
				return func() bool {
					r.mu.Lock()
					defer r.mu.Unlock()
					return slices.ContainsFunc(r.news, func(n News) bool { return strings.Contains(n.Line, part) })
				}
			}
			a, err := m.Spawn(ctx, control.SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
			if err != nil {
				t.Fatal(err)
			}
			until("the first result", told("Wrote blue"))
			until("free", func() bool { st, _ := m.Get(ctx, a.ID); return st.Status == control.StatusIdle })
			cards, _ := m.ListCards(ctx, false)
			blue := cards[0]
			busy := func(words string) {
				t.Helper()
				if _, err := m.Send(ctx, a.ID, control.SendRequest{Prompt: words}); err != nil {
					t.Fatal(err)
				}
				until("at work", func() bool { st, _ := m.Get(ctx, a.ID); return st.Status == control.StatusWorking })
			}
			say := func(text, want string) {
				t.Helper()
				got, err := r.Say(ctx, Words{Text: text, CardID: blue.ID, Machine: "pc"})
				if err != nil || !strings.Contains(got.Line, want) {
					t.Fatalf("%q: %+v, %v, want %q", text, got, err, want)
				}
			}

			busy("a long one: red")
			say("undo that", "I'll undo it as soon as that's done.")
			say("bring it back", "I'll leave it as it is.")
			say("undo that", "I'll undo it as soon as that's done.")
			if !is("a.txt", "blue") {
				t.Fatal("it was undone under the agent's hands")
			}
			if _, behind := r.nextFor("pc"); behind {
				t.Fatal("it holds up what is said to that computer")
			}
			again := New(mesh)
			again.Keep(stream.New(), file)
			if !again.willBeUndone(blue) {
				t.Fatal("a restart forgets it")
			}
			done <- struct{}{}
			until("the undo", func() bool { return is("a.txt", "") })
			until("the news of it", told("The other work is done. About"))
			if !is("red.txt", "red") {
				t.Fatal("the other work was touched")
			}

			// "Anyway" waits too, but gives up only what was there when it was said.
			say("bring it back", "It's back")
			write := func(what string) {
				t.Helper()
				time.Sleep(20 * time.Millisecond) // file times are coarse
				if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(what), 0o600); err != nil {
					t.Fatal(err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			write("mine")
			busy("a long one: green")
			say("undo it anyway", "I'll undo it as soon as that's done.")
			write("newer")
			done <- struct{}{}
			until("the question", told("This would lose that."))
			if !is("a.txt", "newer") {
				t.Fatal("it lost what came after the user's words")
			}
			busy("a long one: brown")
			say("undo it anyway", "I'll undo it as soon as that's done.")
			done <- struct{}{}
			until("the undo of what was there", func() bool {
				cards, _ := m.ListCards(ctx, false)
				return is("a.txt", "") && slices.ContainsFunc(cards, func(c control.WorkCard) bool { return c.ID == blue.ID && c.Undone })
			})
		})
	}
}
