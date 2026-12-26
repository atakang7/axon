package phone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

// place is a chat that exists only here: events go in, and every call the
// plugin makes comes out. Its message IDs are words, as some places have them.
type place struct {
	ups   chan Event
	calls chan string // "Method ..."
	mu    sync.Mutex
	next  int
	kept  []Event          // given out and not confirmed yet: given again
	fail  map[string]error // method -> one failing answer
	slow  time.Duration    // how late a sent message is confirmed
}

func newPlace() *place {
	return &place{ups: make(chan Event, 10), calls: make(chan string, 50), next: 100, fail: map[string]error{}}
}

func (g *place) kinds() []Kind {
	return []Kind{{Name: "Paper"}, {Name: "Smoke", Open: func(key, address string) Chat {
		if key != "T" || address != "hill" {
			return nil
		}
		return g
	}, Join: func(_ context.Context, key string, show func(string) error) (string, int64, error) {
		return "hill", 4, show("smoke://" + key)
	}}}
}

var pairing = Pairing{Kind: "Smoke", Token: "T", Chat: "hill"}

func (g *place) Next(ctx context.Context, after int64, wait time.Duration) ([]Event, error) {
	end := time.After(min(wait, 50*time.Millisecond))
	for {
		g.mu.Lock()
		for more := true; more; {
			select {
			case e := <-g.ups:
				g.kept = append(g.kept, e)
			default:
				more = false
			}
		}
		g.kept = slices.DeleteFunc(g.kept, func(e Event) bool { return e.Mark <= after })
		out := slices.Clone(g.kept)
		g.mu.Unlock()
		if len(out) > 0 {
			return out, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-end:
			return nil, nil
		case <-time.After(time.Millisecond):
		}
	}
}

func (g *place) call(method, rest string) (string, error) {
	g.mu.Lock()
	bad, slow := g.fail[method], g.slow
	delete(g.fail, method)
	g.next++
	id := fmt.Sprint("m", g.next)
	g.mu.Unlock()
	if bad != nil {
		return "", bad
	}
	g.calls <- method + " " + rest
	if method == "Say" || method == "Show" || method == "Give" {
		time.Sleep(slow)
	}
	return id, nil
}

func (g *place) Say(_ context.Context, text, to string, _ bool) (string, error) {
	return g.call("Say", text+" >"+to)
}
func (g *place) Show(_ context.Context, pic []byte, caption string) (string, error) {
	return g.call("Show", string(pic)+" "+caption)
}
func (g *place) Give(_ context.Context, name string, data []byte) (string, error) {
	return g.call("Give", name+" "+string(data))
}
func (g *place) Nod(_ context.Context, msg string) error { _, err := g.call("Nod", msg); return err }
func (g *place) Hushed() Chat                            { return hushed{g} }
func (g *place) Typing(context.Context)                  { _, _ = g.call("Typing", "") }
func (g *place) Fetch(_ context.Context, ref string) ([]byte, error) {
	_, err := g.call("Fetch", ref)
	return []byte("bytes of " + ref), err
}
func (g *place) Limits() Limits { return Limits{Name: "Smoke", Takes: 2, Gives: 5} }

type hushed struct{ *place }

func (h hushed) Say(ctx context.Context, text, to string, ask bool) (string, error) {
	return h.place.Say(ctx, "(hushed) "+text, to, ask)
}

func (g *place) want(t *testing.T, parts ...string) string {
	t.Helper()
	select {
	case c := <-g.calls:
		for _, p := range parts {
			if !strings.Contains(c, p) {
				t.Fatalf("call %q lacks %q", c, p)
			}
		}
		return c
	case <-time.After(3 * time.Second):
		t.Fatalf("no call with %q", parts)
	}
	return ""
}

func (g *place) quiet(t *testing.T) {
	t.Helper()
	select {
	case c := <-g.calls:
		t.Fatalf("unexpected call %q", c)
	case <-time.After(150 * time.Millisecond):
	}
}

type fakeFeedback struct {
	news    chan feedback.News
	said    chan feedback.Words
	claimed sync.Map
}

func (f *fakeFeedback) Say(_ context.Context, w feedback.Words) (feedback.Receipt, error) {
	f.said <- w
	return feedback.Receipt{Line: "On it."}, nil
}

func (f *fakeFeedback) Claim(_ context.Context, id int64) bool {
	_, taken := f.claimed.LoadOrStore(id, true)
	return !taken
}

func (f *fakeFeedback) Told(int64, bool) {}

func (f *fakeFeedback) Listen(ctx context.Context, each func(feedback.News)) {
	for {
		select {
		case n := <-f.news:
			each(n)
		case <-ctx.Done():
			return
		}
	}
}

func (f *fakeFeedback) want(t *testing.T, w feedback.Words) {
	t.Helper()
	select {
	case got := <-f.said:
		if w.Key == "" {
			got.Key = "" // the test is not about it
		}
		if got != w {
			t.Fatalf("said %+v, want %+v", got, w)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("nothing was said, want %+v", w)
	}
}

func fast(t *testing.T) {
	g, l, p, w, s := grace, lookEvery, pollFor, pause, stopEvery
	stopEvery = 10 * time.Millisecond
	grace, lookEvery, pollFor, pause = 300*time.Millisecond, 10*time.Millisecond, time.Second, 10*time.Millisecond
	t.Cleanup(func() { grace, lookEvery, pollFor, pause, stopEvery = g, l, p, w, s })
}

func start(t *testing.T, p *Phone) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestTheChatIsTheWholeInterface(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	dir := t.TempDir()
	p := &Phone{
		Feedback: f, Kinds: g.kinds(), Known: stream.New(), Pictures: filepath.Join(dir, "pics"),
		Away: func() bool { return true },
		Link: func(n feedback.News) string { return n.URL },
		Ask:  func(_ context.Context, s string) (string, error) { return "You said " + s, nil },
		Hear: func(_ context.Context, ogg []byte) (string, error) { return "heard " + string(ogg), nil },
	}
	start(t, p) // before the pairing: the daemon picks it up by itself
	if err := Connect(context.Background(), g.kinds()[1], "T", p.Known, func(l string) {
		if l != "smoke://T" {
			t.Error(l)
		}
	}); err != nil {
		t.Fatal(err)
	}
	g.want(t, "Say", "This is Axon") // m101

	f.news <- feedback.News{ID: 1, Line: "shop: The cart is green.", CardID: "card-1", Machine: "lab", URL: "http://x/"}
	g.want(t, "Say", "The cart is green.", "http://x/") // m102

	g.ups <- Event{Mark: 5, ID: "a", Text: "darker", ReplyTo: "m102"}
	f.want(t, feedback.Words{Text: "darker", CardID: "card-1", Machine: "lab"})
	g.want(t, "Nod a")

	g.ups <- Event{Mark: 6, ID: "m102", Feel: 1}
	f.want(t, feedback.Words{Action: "approve", CardID: "card-1", Machine: "lab"})

	g.ups <- Event{Mark: 7, ID: "m102", Feel: -1}
	g.want(t, "Say What should change? >m102") // m104
	g.ups <- Event{Mark: 8, ID: "b", Text: "bigger", ReplyTo: "m104"}
	f.want(t, feedback.Words{Text: "bigger", CardID: "card-1", Machine: "lab"})
	g.want(t, "Nod b")

	g.ups <- Event{Mark: 9, ID: "c", Voice: "v"}
	g.want(t, "Fetch v")
	g.want(t, "Typing")
	g.want(t, "Say You said heard bytes of v")

	g.ups <- Event{Mark: 10, ID: "d", Text: "undo it", ReplyTo: "old", Was: "shop: Long ago."}
	g.want(t, "Typing")
	g.want(t, "Say You said undo it", "shop: Long ago.")

	g.ups <- Event{Mark: 11} // nothing to do with the user
	g.quiet(t)

	g.ups <- Event{Mark: 12, ID: "e", Text: "like this", Files: []File{{Ref: "big"}}, ReplyTo: "m102"}
	g.want(t, "Fetch big")
	w := <-f.said
	_, at, _ := strings.Cut(w.Text, "with it: ")
	if b, err := os.ReadFile(at); err != nil || string(b) != "bytes of big" || !strings.HasPrefix(w.Text, "like this") {
		t.Fatalf("picture: %q %v", w.Text, err)
	}
	g.want(t, "Nod e")

	// What was sent and handled survives a restart.
	pair, err := p.paired()
	if r, _ := p.kept("m102"); err != nil || p.after(pair) != 12 || r.Card != "card-1" {
		t.Fatalf("pairing %+v %v", pair, err)
	}
}

func TestAnAnswerCanBeatTheConfirmationOfItsMessage(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	g.slow = 200 * time.Millisecond
	known := stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Away: func() bool { return true },
		Ask: func(_ context.Context, s string) (string, error) { return "New wish: " + s, nil }})
	f.news <- feedback.News{ID: 1, Line: "Quick.", CardID: "card-1"}
	g.want(t, "Say Quick.") // m101
	g.ups <- Event{Mark: 1, ID: "a", Text: "darker", ReplyTo: "m101"}
	f.want(t, feedback.Words{Text: "darker", CardID: "card-1"})
}

func TestNewsGoesToThePhoneOnlyWhenTheComputerDidNotTellIt(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	known := stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Away: func() bool { return false },
		Picture: func(context.Context, feedback.News) []byte { return []byte("png") }})

	f.news <- feedback.News{ID: 1, Line: "Spoken."}
	f.Claim(context.Background(), 1) // the voice was first
	f.news <- feedback.News{ID: 2, Line: "Nobody said this."}
	g.mu.Lock()
	g.fail["Show"] = fmt.Errorf("bad picture: %w", ErrRefused)
	g.fail["Say"] = errors.New("slow down")
	g.mu.Unlock()
	f.news <- feedback.News{ID: 3, Line: "With a picture.", Picture: "a.png"}
	got := g.want(t, "Say") + g.want(t, "Say")
	if !strings.Contains(got, "Nobody said this.") || !strings.Contains(got, "With a picture.") {
		t.Fatalf("sent %q", got)
	}
	g.quiet(t)
}

// Three pieces of work end while the user is out: the phone buzzes once, and
// again only for what needs them. Each can still be answered by itself.
func TestResultsThatComeTogetherBuzzOnce(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	known := stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Away: func() bool { return true }})
	f.news <- feedback.News{ID: 1, Line: "The shop is ready."}
	if c := g.want(t, "The shop is ready."); strings.Contains(c, "hushed") {
		t.Fatalf("the first result makes no sound: %q", c)
	}
	f.news <- feedback.News{ID: 2, Line: "The blog is ready.", CardID: "blog"}
	g.want(t, "Say (hushed) The blog is ready.")
	f.news <- feedback.News{ID: 3, Line: "Which color?", Question: true}
	if c := g.want(t, "Which color?"); strings.Contains(c, "hushed") {
		t.Fatalf("a question makes no sound: %q", c)
	}
	g.quiet(t)
}

// again is feedback where news that didn't reach the user is news again.
type again struct {
	*fakeFeedback
	line string
	next atomic.Int64
}

func (a *again) Told(_ int64, reached bool) {
	if !reached {
		id := a.next.Add(1)
		go func() { a.news <- feedback.News{ID: 100 + id, Line: a.line} }()
	}
}

func TestNewsWaitsWhileTheChatIsBlocked(t *testing.T) {
	fast(t)
	g, f := newPlace(), &again{fakeFeedback: &fakeFeedback{news: make(chan feedback.News, 9)}, line: "The shop is ready."}
	known := stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	g.fail["Say"] = fmt.Errorf("blocked: %w", errors.Join(ErrShut, ErrRefused))
	var shut atomic.Int64
	start(t, &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Away: func() bool { return true }, Shut: func() int64 {
		id := 200 + shut.Add(1)
		f.news <- feedback.News{ID: id, Line: "It is blocked."}
		return id
	}})
	f.news <- feedback.News{ID: 1, Line: f.line}
	g.quiet(t)
	if _, taken := f.claimed.Load(int64(101)); taken || f.next.Load() != 1 {
		t.Fatalf("the computer can't tell it: taken %v, came back %d times", taken, f.next.Load())
	}
	if n := shut.Load(); n != 1 {
		t.Errorf("the user is told %d times at the computer that the chat is blocked", n)
	}
	g.ups <- Event{Mark: 1} // they opened the chat again
	g.want(t, "Say The shop is ready.")
	g.quiet(t)
}

// Machines of one user can run different versions of Axon.
func TestThePairingOfAnOlderAxonIsTakenOver(t *testing.T) {
	file, known := filepath.Join(t.TempDir(), "phone.json"), stream.New()
	old := `{"token":"T","chat":7,"after":3,"sent":{"101":{"card":"c"}}}`
	write := func(at time.Time) {
		if err := errors.Join(os.WriteFile(file, []byte(old), 0o600), os.Chtimes(file, at, at)); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Add(-time.Hour)
	write(before)
	Bring(known, file)
	p := &Phone{Known: known, Name: "pc"}
	pair, err := p.paired()
	if r, _ := p.kept("101"); err != nil || pair.Chat != "7" || pair.Home != "pc" || p.after(pair) != 3 || r.Card != "c" {
		t.Fatalf("%+v %v", pair, err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("the key is still in the old file")
	}
	if err := Disconnect(known); err != nil || Connected(known) {
		t.Error("still connected")
	}
	write(before)
	Bring(known, file) // an old file never undoes what was said since
	if Connected(known) {
		t.Error("connected again")
	}
	write(time.Now().Add(time.Second))
	Bring(known, file) // the older Axon was connected afresh
	if !Connected(known) {
		t.Error("the new connection was lost")
	}
}

func TestTwoMachinesThatWereApartNeverGoBack(t *testing.T) {
	a, b := &Phone{Known: stream.New(), Name: "pc"}, &Phone{Known: stream.New(), Name: "lab"}
	a.handled(pairing, 9)
	b.handled(pairing, 5) // later, and knowing less
	theirs, err := b.Known.Take()
	if err != nil || a.Known.Merge("lab", theirs) != nil || a.after(pairing) != 9 {
		t.Errorf("went back to %d", a.after(pairing))
	}
	other := pairing
	if other.Chat = "valley"; a.after(other) != 0 {
		t.Error("another chat counts from here")
	}
}

// A worker can be done, or give up, before Axon has said that it began.
func TestTheAnswerComesBeforeTheNews(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News)}
	p := &Phone{Feedback: f, Kinds: g.kinds(), Known: stream.New(), Away: func() bool { return true },
		Ask: func(context.Context, string) (string, error) {
			f.news <- feedback.News{ID: 1, Line: "It is ready."}
			time.Sleep(200 * time.Millisecond)
			return "On it.", nil
		}}
	if err := p.Known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	start(t, p)
	g.ups <- Event{Mark: 1, ID: "a", Text: "build it"}
	var said []string
	for len(said) < 2 {
		select {
		case c := <-g.calls:
			if strings.HasPrefix(c, "Say") {
				said = append(said, c)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("only %q", said)
		}
	}
	if !strings.Contains(said[0], "On it.") || !strings.Contains(said[1], "It is ready.") {
		t.Errorf("the phone shows %q", said)
	}
}

// Axon ends while it listens to a voice note: the next one hears it. Before,
// the note counted as handled and nobody ever answered it.
func TestAVoiceNoteOutlivesTheAxonThatHeardIt(t *testing.T) {
	fast(t)
	g := newPlace()
	p := &Phone{Feedback: &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}, Known: stream.New(), Name: "pc", Kinds: g.kinds()}
	if err := Connect(t.Context(), g.kinds()[1], "T", p.Known, func(string) {}); err != nil {
		t.Fatal(err)
	}
	listens := make(chan struct{})
	p.Hear = func(ctx context.Context, _ []byte) (string, error) {
		close(listens)
		<-ctx.Done()
		return "", ctx.Err()
	}
	ctx, off := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	g.ups <- Event{Mark: 9, ID: "9", Voice: "note"}
	<-listens
	off()
	<-done

	next := &Phone{Feedback: p.Feedback, Known: p.Known, Name: p.Name, Kinds: p.Kinds}
	next.Hear = func(context.Context, []byte) (string, error) { return "make it blue", nil }
	asked := make(chan string, 9)
	next.Ask = func(_ context.Context, text string) (string, error) { asked <- text; return "On it.", nil }
	start(t, next)
	select {
	case got := <-asked:
		if got != "make it blue" {
			t.Fatalf("asked %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the voice note is lost")
	}
	time.Sleep(50 * time.Millisecond)
	if len(asked) != 0 {
		t.Fatal("asked twice")
	}
}

// Axon ends while it passes on what was said about a result: the next one says
// it again with the same key, so the worker hears it once.
func TestWordsAboutAResultOutliveTheAxonThatHeardThem(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	p := &Phone{Feedback: f, Known: stream.New(), Name: "pc", Kinds: g.kinds(), Away: func() bool { return true }}
	if err := Connect(t.Context(), g.kinds()[1], "T", p.Known, func(string) {}); err != nil {
		t.Fatal(err)
	}
	ctx, off := context.WithCancel(t.Context())
	cut := &cutOff{fakeFeedback: f, off: off}
	p.Feedback = cut
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	g.ups <- Event{Mark: 9, ID: "9", Text: "darker"}
	<-done
	first := <-f.said

	start(t, &Phone{Feedback: f, Known: p.Known, Name: "pc", Kinds: p.Kinds})
	if first.Key == "" {
		t.Fatal("no key")
	}
	f.want(t, first)
}

// cutOff ends Axon while the words are on their way.
type cutOff struct {
	*fakeFeedback
	off func()
}

func (c *cutOff) Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error) {
	c.said <- w
	c.off()
	return feedback.Receipt{}, ctx.Err()
}
