package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/phone"
)

type slowMind struct {
	mu    sync.Mutex
	err   error
	asked []string
	told  chan string
	taken bool                // what is told reaches the user
	again func(time.Duration) // ends the daemon, and changes how soon the next tries
}

func (m *slowMind) set(err error) { m.mu.Lock(); m.err = err; m.mu.Unlock() }
func (m *slowMind) think(_ context.Context, text string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return "", m.err
	}
	m.asked = append(m.asked, text)
	return "done", nil
}
func (m *slowMind) hear(_ context.Context, ogg []byte) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return "heard " + string(ogg), m.err
}
func (m *slowMind) tell(line string, told func()) {
	if m.taken && told != nil {
		told()
	}
	m.told <- line
}
func (m *slowMind) hears(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-m.told:
		if !strings.Contains(got, want) {
			t.Fatalf("told %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("never told %q", want)
	}
}

// start is a daemon starting; one that ran before has ended.
func newSlowMind(t *testing.T, again time.Duration) (*slowMind, func() *patient, string) {
	was := askAgain
	askAgain = again
	file := filepath.Join(t.TempDir(), "asked.json")
	m := &slowMind{told: make(chan string, 9), taken: true}
	end := func() {}
	t.Cleanup(func() { end(); askAgain = was })
	m.again = func(d time.Duration) { end(); askAgain = d }
	return m, func() *patient {
		end()
		ctx, off := context.WithCancel(context.Background())
		p := newPatient(ctx, file, m.think, m.hear, m.tell)
		end = func() { off(); <-p.gone }
		return p
	}, file
}

var noLine = errors.New("dial tcp: no route")

func TestWhatIsSaidWhileTheModelIsAwayIsAnsweredLater(t *testing.T) {
	m, start, file := newSlowMind(t, 10*time.Millisecond)
	m.set(noLine)
	p := start()
	for _, say := range []string{"make it blue", "no, green"} {
		if got, err := p.Ask(t.Context(), say); err != nil || got != holdingLine {
			t.Fatalf("%q, %v", got, err)
		}
	}
	if got := p.KeepNote([]byte("OGG"), "result card-3 on lab", noLine); got != holdingLine {
		t.Fatal(got)
	}
	m.set(nil)
	m.hears(t, "done")
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.asked) != 1 {
		t.Fatalf("asked %d times: %q", len(m.asked), m.asked)
	}
	at := -1
	for _, part := range []string{"make it blue", "no, green", "heard OGG", "card-3 on lab"} {
		i := strings.Index(m.asked[0], part)
		if i <= at {
			t.Errorf("%q is missing or out of order in %q", part, m.asked[0])
		}
		at = i
	}
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "blue") || strings.Contains(string(b), "done") {
		t.Errorf("still held: %s", b)
	}
}

func TestHeldWordsSurviveARestart(t *testing.T) {
	m, start, _ := newSlowMind(t, time.Hour)
	m.set(noLine)
	_, _ = start().Ask(t.Context(), "make it blue")
	m.set(nil)
	m.taken = false // nobody hears the answer before the next restart
	m.again(10 * time.Millisecond)
	start()
	m.hears(t, "done")
	start()
	m.hears(t, "done")
	m.again(0)
	if len(m.asked) != 1 {
		t.Errorf("done %d times", len(m.asked))
	}
}

func TestNewWordsBringTheHeldOnesAlong(t *testing.T) {
	m, start, _ := newSlowMind(t, time.Hour)
	p := start()
	m.set(noLine)
	_, _ = p.Ask(t.Context(), "make it blue")
	m.set(nil)
	if got, err := p.Ask(t.Context(), "and larger"); err != nil || got != "done" {
		t.Fatal(got, err)
	}
	if len(m.asked) != 1 || !strings.Contains(m.asked[0], "make it blue") || !strings.Contains(m.asked[0], "and larger") {
		t.Errorf("asked %q", m.asked)
	}
	if len(p.said()) != 0 {
		t.Error("still held")
	}
}

func TestStopDropsWhatIsHeld(t *testing.T) {
	m, start, _ := newSlowMind(t, time.Hour)
	p := start()
	m.set(noLine)
	_, _ = p.Ask(t.Context(), "delete it")
	m.set(nil)
	if got, _ := p.Ask(t.Context(), "Stop!"); !strings.Contains(got, "Stopped") || len(p.said()) != 0 || len(m.asked) != 0 {
		t.Errorf("%q, held %v, asked %q", got, p.said(), m.asked)
	}
	// The same, said while an answer is being made.
	m.set(noLine)
	_, _ = p.Ask(t.Context(), "delete it")
	ctx, stop := context.WithCancelCause(t.Context())
	stop(phone.ErrStopped)
	p.think = func(ctx context.Context, _ string) (string, error) { return "", ctx.Err() }
	for len(p.said()) > 0 { // a done context may lose the race for the turn
		_, _ = p.Ask(ctx, "and this")
	}
}

func TestOnlyWhatPassesIsHeld(t *testing.T) {
	m, start, _ := newSlowMind(t, time.Hour)
	p := start()
	for _, c := range []struct {
		err  error
		want string
	}{
		{&httpStatusErr{code: 400}, "can't reach"},
		{&halfDone{noLine}, "partway"},
	} {
		m.set(c.err)
		if _, err := p.Ask(t.Context(), "x"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v is told as %v", c.err, err)
		}
	}
	if len(p.said()) != 0 {
		t.Error("held for nothing")
	}
}

// Paying for more credit is enough: nobody says it all again after that.
func TestWhatIsSaidWithoutCreditIsDoneOnceThereIsSome(t *testing.T) {
	m, start, _ := newSlowMind(t, 10*time.Millisecond)
	m.set(&httpStatusErr{code: 402})
	p := start()
	if got, err := p.Ask(t.Context(), "make it blue"); err != nil || !strings.Contains(got, "credit has run out") || !strings.Contains(got, "holding on") {
		t.Fatalf("%q, %v", got, err)
	}
	time.Sleep(100 * time.Millisecond) // tried again meanwhile, and still held
	if len(p.said()) != 1 {
		t.Fatal("let go of")
	}
	m.set(nil)
	m.hears(t, "done")
}

// Credit that runs out in the evening is paid for in the morning. What was said
// is still done then, and the model knows which evening "tonight" was.
func TestWhatIsHeldOverNightIsStillDone(t *testing.T) {
	m, start, _ := newSlowMind(t, 10*time.Millisecond)
	m.set(&httpStatusErr{code: 402})
	p, at := start(), time.Now().Add(-10*time.Hour)
	_ = p.change(func(k *heldWords) { k.Said = []heldWord{{Text: "make it blue", At: at}} })
	p.nudge()
	time.Sleep(100 * time.Millisecond)
	if len(p.said()) != 1 || len(m.told) != 0 {
		t.Fatalf("held %v, told %d", p.said(), len(m.told))
	}
	m.set(nil)
	m.hears(t, "done")
	if len(m.asked) != 1 || !strings.Contains(m.asked[0], at.Format("Monday 2 January 15:04")+", 10 hours ago: make it blue") {
		t.Errorf("asked %q", m.asked)
	}
}

// Axon can end at any moment while it thinks. Before it has done anything the
// next one simply goes on. After that the user hears it, and nothing is done
// twice.
func TestAxonEndsWhileItThinks(t *testing.T) {
	for _, c := range []struct {
		begun bool
		want  string
		asked int
	}{{false, "done", 1}, {true, "in the middle of what you asked: “make it blue”", 0}} {
		m, start, file := newSlowMind(t, time.Hour)
		p := start()
		thinks := make(chan struct{})
		p.think = func(ctx context.Context, _ string) (string, error) {
			if c.begun {
				p.begin()
			}
			close(thinks)
			<-ctx.Done() // the power goes: nobody hears of an answer
			return "", ctx.Err()
		}
		ctx, off := context.WithCancel(t.Context())
		gone := make(chan struct{})
		go func() { _, _ = p.Ask(ctx, "make it blue"); close(gone) }()
		<-thinks
		if err := p.change(func(k *heldWords) { k.Said = append(k.Said, heldWord{Text: "and the shop?", At: time.Now()}) }); err != nil {
			t.Fatal(err)
		}
		off()
		<-gone
		start()
		m.hears(t, c.want)
		if c.begun {
			m.hears(t, "done") // what nobody had begun on is still answered
		}
		m.again(0)
		if n := strings.Count(strings.Join(m.asked, ""), "make it blue"); n != c.asked {
			t.Errorf("begun %v: thought about it %d times, want %d", c.begun, n, c.asked)
		}
		if b, _ := os.ReadFile(file); strings.Contains(string(b), "blue") || strings.Contains(string(b), "shop") {
			t.Errorf("still held: %s", b)
		}
	}
}

// An answer that never got out is told by the next Axon, and one that did is not
// told again.
func TestAnAnswerIsKeptUntilItIsTold(t *testing.T) {
	m, start, _ := newSlowMind(t, time.Hour)
	p := start()
	if got, err := p.Ask(t.Context(), "make it blue"); err != nil || got != "done" {
		t.Fatalf("%q, %v", got, err)
	}
	p = start() // the power went before it was sent
	m.hears(t, "done")
	if _, err := p.Ask(t.Context(), "and the shop?"); err != nil {
		t.Fatal(err)
	}
	p.Got("done", false) // no network
	m.hears(t, "done")
	if _, err := p.Ask(t.Context(), "and the cart?"); err != nil {
		t.Fatal(err)
	}
	p.Got("done", true)
	start()
	m.again(0)
	if len(m.told) != 0 {
		t.Errorf("told again: %s", <-m.told)
	}
	if len(m.asked) != 3 {
		t.Errorf("thought %d times", len(m.asked))
	}
}

// What comes in while an answer is being found is not let go of with it.
func TestWordsThatComeInMeanwhileAreKept(t *testing.T) {
	_, start, _ := newSlowMind(t, time.Hour)
	p := start()
	p.think = func(context.Context, string) (string, error) {
		return "done", p.change(func(k *heldWords) { k.Said = append(k.Said, heldWord{Text: "and the shop?", At: time.Now()}) })
	}
	if got, err := p.Ask(t.Context(), "make it blue"); err != nil || got != "done" {
		t.Fatalf("%q, %v", got, err)
	}
	if said := p.said(); len(said) != 1 || said[0].Text != "and the shop?" {
		t.Errorf("held: %v", said)
	}
}
