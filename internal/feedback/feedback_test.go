package feedback

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/state"
)

type fakeWork struct {
	cards   []control.WorkCard
	focused control.WorkCard
	since   time.Time
	replies []control.CardReply
	to      []string
	err     error
}

func (f *fakeWork) Cards(context.Context) []control.WorkCard { return f.cards }
func (f *fakeWork) Focused() (control.WorkCard, time.Time, bool) {
	return f.focused, f.since, f.focused.ID != ""
}
func (f *fakeWork) Reply(_ context.Context, machine, id string, r control.CardReply) (control.WorkCard, error) {
	if f.err != nil {
		return control.WorkCard{}, f.err
	}
	f.replies, f.to = append(f.replies, r), append(f.to, machine+"/"+id)
	return control.WorkCard{ID: id, Machine: machine, AgentID: "a1"}, nil
}

func shopAndBlog(t *testing.T) (*fakeWork, string) {
	root := t.TempDir()
	return &fakeWork{cards: []control.WorkCard{
		{ID: "card-2", Machine: "lab", Project: "blog", Cwd: filepath.Join(root, "blog"), LiveURL: "http://localhost:4001", Headline: "The blog has tags", Status: control.CardOpen},
		{ID: "card-1", Machine: "pc", Project: "shop", Cwd: filepath.Join(root, "shop"), LiveURL: "http://127.0.0.1:4000/", Headline: "The cart is blue", Status: control.CardOpen},
	}}, root
}

func TestWordsReachTheRightResult(t *testing.T) {
	work, root := shopAndBlog(t)
	for name, tc := range map[string]struct {
		w    Words
		want string // empty: ask the user
	}{
		"the page":          {Words{URL: "http://localhost:4000/cart?x=1"}, "pc/card-1"},
		"the file":          {Words{File: filepath.Join(root, "blog", "a", "b.go")}, "lab/card-2"},
		"the project":       {Words{Project: "Shop"}, "pc/card-1"},
		"the exact card":    {Words{CardID: "card-2", Machine: "lab"}, "lab/card-2"},
		"another machine":   {Words{CardID: "card-2", Machine: "pc"}, ""},
		"a stranger's page": {Words{URL: "http://localhost:9999/"}, ""},
		"a stranger's file": {Words{File: filepath.Join(root, "shop-old", "x")}, ""},
		"nothing to go by":  {Words{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			work.replies, work.to = nil, nil
			tc.w.Text = "darker"
			_, err := New(work).Say(context.Background(), tc.w)
			if tc.want == "" {
				var unclear *UnclearError
				if !errors.As(err, &unclear) || len(work.to) != 0 {
					t.Fatalf("err=%v sent to %v, want a question", err, work.to)
				}
				return
			}
			if err != nil || len(work.to) != 1 || work.to[0] != tc.want {
				t.Fatalf("sent to %v (%v), want %s", work.to, err, tc.want)
			}
			if work.replies[0].Mode != control.ModeQueue {
				t.Fatal("a quick second remark would replace the first")
			}
		})
	}
}

func TestItMeansWhatTheUserHeardOrOpenedLast(t *testing.T) {
	work, _ := shopAndBlog(t)
	r := New(work)
	n := r.Tell(work.cards[0])
	r.Tell(work.cards[1])
	if !r.Claim(n.ID) || r.Claim(n.ID) {
		t.Fatal("news must be told exactly once")
	}
	if c, err := r.Subject(context.Background(), Words{}); err != nil || c.ID != "card-2" {
		t.Fatalf("got %s (%v), want the heard one", c.ID, err)
	}
	work.focused, work.since = work.cards[1], time.Now().Add(time.Second)
	if c, err := r.Subject(context.Background(), Words{}); err != nil || c.ID != "card-1" {
		t.Fatalf("got %s (%v), want the one opened since", c.ID, err)
	}
}

func TestFailedDeliveryIsNotAReceipt(t *testing.T) {
	work, _ := shopAndBlog(t)
	work.err = errors.New("lab is off")
	if _, err := New(work).Say(context.Background(), Words{Text: "darker", Project: "blog"}); err == nil {
		t.Fatal("told the user it arrived")
	}
}

func TestNewsLine(t *testing.T) {
	for want, c := range map[string]control.WorkCard{
		"shop: The cart is blue.":                         {Project: "shop", Headline: "The cart is blue"},
		"The shop is ready. Ship it?":                     {Project: "shop", Headline: "The shop is ready", Question: "Ship it?"},
		"shop: The cart is blue. Its checks are failing.": {Project: "shop", Headline: "The cart is blue", VerifyStatus: "fail"},
	} {
		if got := line(c); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestNewsStreamCatchesUp(t *testing.T) {
	work, _ := shopAndBlog(t)
	r := New(work)
	first := r.Tell(work.cards[0])
	srv := httptest.NewServer(r)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/feedback/news?after=0", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	next := func() string {
		for lines.Scan() {
			if s, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				return s
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return ""
	}
	if s := next(); !strings.Contains(s, "blog") {
		t.Fatalf("missed the earlier news: %s", s)
	}
	second := r.Tell(work.cards[1])
	if s := next(); !strings.Contains(s, "cart") || second.ID <= first.ID {
		t.Fatalf("live news: %s", s)
	}
}

func TestFollowTellsNewResultsOnceAndSkipsQuietOnes(t *testing.T) {
	disk, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before := control.NewManager("pc", nil)
	if err := before.EnablePersistence(disk); err != nil {
		t.Fatal(err)
	}
	_, _ = before.PublishCard(context.Background(), control.WorkCard{Headline: "Old"})
	time.Sleep(20 * time.Millisecond) // longer than the coarsest clock ticks
	m := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return holdWorker{}, nil
	}) // Axon starts again, and something ends before anybody listens
	if err := m.EnablePersistence(disk); err != nil {
		t.Fatal(err)
	}
	_, _ = m.PublishCard(context.Background(), control.WorkCard{Headline: "Early"})
	mesh := Mesh{Manager: m}
	r := New(mesh)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { mesh.Follow(ctx, r); close(done) }()
	defer func() { cancel(); <-done }()
	defer m.Stop(context.Background(), "all")
	round, err := m.Spawn(ctx, control.SpawnSpec{Name: "round"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = m.Send(ctx, round.ID, control.SendRequest{Prompt: "a step of checked work", Round: true})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) { // a real card comes from inside the turn
		if st, err := m.Get(ctx, round.ID); err == nil && st.Round && st.Status == control.StatusWorking {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the step never began")
		}
	}
	time.Sleep(100 * time.Millisecond) // the follower reads what is already there
	for _, c := range []control.WorkCard{{Headline: "Round", AgentID: round.ID}, {Headline: "New"}, {Headline: "Newer"}} {
		if _, err := m.PublishCard(ctx, c); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	lctx, stop := context.WithTimeout(ctx, 400*time.Millisecond)
	defer stop()
	var got []string
	_ = r.Listen(lctx, 0, func(n News) error { got = append(got, n.Line); return nil })
	if strings.Join(got, " ") != "Early. New. Newer." {
		t.Fatalf("heard %q", got)
	}
}

// holdWorker works until it is stopped.
type holdWorker struct{}

func (holdWorker) PID() int { return 1 }
func (holdWorker) Step(ctx context.Context, _ string, _ func(string)) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}
func (holdWorker) Configure(control.ConfigPatch) error { return nil }
func (holdWorker) Close() error                        { return nil }

// cutPlane is another machine whose connection the test can cut.
type cutPlane struct {
	control.ControlPlane
	off    bool
	mu     sync.Mutex
	agents []control.AgentState
	cards  []control.WorkCard // newest first
	events chan control.FleetEvent
	looks  int // how often the results were read
}

func (p *cutPlane) ListCards(context.Context, bool) ([]control.WorkCard, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.looks++
	return append([]control.WorkCard(nil), p.cards...), nil
}

func (p *cutPlane) List(context.Context) ([]control.AgentState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]control.AgentState(nil), p.agents...), nil
}

func (p *cutPlane) Get(ctx context.Context, id string) (control.AgentState, error) {
	all, _ := p.List(ctx)
	for _, a := range all {
		if a.ID == id {
			return a, nil
		}
	}
	return control.AgentState{}, errors.New("gone")
}

func (p *cutPlane) Subscribe(ctx context.Context) (<-chan control.FleetEvent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.off {
		return nil, errors.New("no answer")
	}
	p.events = make(chan control.FleetEvent, 4)
	events := p.events
	context.AfterFunc(ctx, func() { p.cutThis(events) })
	return events, nil
}

func (p *cutPlane) cut() {
	p.mu.Lock()
	events := p.events
	p.mu.Unlock()
	p.cutThis(events)
}

// cutThis leaves a newer connection alone.
func (p *cutPlane) cutThis(events chan control.FleetEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.events != nil && p.events == events {
		close(p.events)
		p.events = nil
	}
}

// looked waits until the results have been read n times.
func (p *cutPlane) looked(t *testing.T, n int) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		p.mu.Lock()
		looks := p.looks
		p.mu.Unlock()
		if looks >= n {
			return
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("the results were read %d times, want %d", looks, n)
		}
	}
}

func TestAFailureWhileDisconnectedIsStillToldOnce(t *testing.T) {
	old := retryEvery
	retryEvery = 10 * time.Millisecond
	defer func() { retryEvery = old }()
	bad := func(id, why string) control.WorkCard {
		return control.WorkCard{ID: id, Kind: control.CardError, Headline: "It stopped: " + why, CreatedAt: time.Now()}
	}
	p := &cutPlane{cards: []control.WorkCard{bad("old", "long ago")}}
	r := New(Mesh{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { Mesh{}.followOne(ctx, r, p, "laptop", new(sync.WaitGroup)); close(done) }()
	defer func() { cancel(); <-done }()

	p.looked(t, 1)
	p.mu.Lock()
	p.cards = append([]control.WorkCard{bad("shop", "no disk space")}, p.cards...)
	p.mu.Unlock()
	for n := range 2 { // the second time it has been told already
		p.cut()
		p.looked(t, n+2)
	}
	p.mu.Lock()
	p.cards = append([]control.WorkCard{bad("old again", "timed out")}, p.cards...)
	p.events <- control.FleetEvent{Kind: control.EventCardPublished}
	p.mu.Unlock()
	p.looked(t, 4)

	lctx, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	var got []string
	_ = r.Listen(lctx, 0, func(n News) error { got = append(got, n.Line); return nil })
	if strings.Join(got, " ") != "It stopped: no disk space. It stopped: timed out." {
		t.Fatalf("heard %q", got)
	}
}

// samePlane shows results that all came in the same tick of a coarse clock.
type samePlane struct {
	control.ControlPlane
	cards  chan []control.WorkCard
	events chan control.FleetEvent
}

func (p samePlane) ListCards(context.Context, bool) ([]control.WorkCard, error) {
	return <-p.cards, nil
}
func (p samePlane) List(context.Context) ([]control.AgentState, error) { return nil, nil }
func (p samePlane) Subscribe(context.Context) (<-chan control.FleetEvent, error) {
	return p.events, nil
}

func TestResultsOfTheSameMomentAreAllTold(t *testing.T) {
	tick := time.Now()
	card := func(id string) control.WorkCard {
		return control.WorkCard{ID: id, Headline: id, CreatedAt: tick, Status: control.CardOpen}
	}
	p := samePlane{cards: make(chan []control.WorkCard), events: make(chan control.FleetEvent)}
	r := New(Mesh{Manager: control.NewManager("me", nil)})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go Mesh{}.followOne(ctx, r, p, "pc", new(sync.WaitGroup))
	p.cards <- []control.WorkCard{card("old")}
	for _, list := range [][]control.WorkCard{{card("a"), card("old")}, {card("b"), card("a"), card("old")}} {
		p.events <- control.FleetEvent{Kind: control.EventCardPublished}
		p.cards <- list // the newest first
	}
	got := ""
	_ = r.Listen(ctx, 0, func(n News) error {
		if got += n.Line; strings.Contains(got, "b") {
			cancel()
		}
		return nil
	})
	if got != "a.b." {
		t.Errorf("heard %q", got)
	}
}

// A machine that goes dark in the middle of work is not silence: silence means
// all is well. A short gap, or nothing being worked on, is nobody's business.
func TestWorkOnAMachineThatWentDarkIsNews(t *testing.T) {
	was, wasLost := retryEvery, lostAfter
	retryEvery, lostAfter = 10*time.Millisecond, 100*time.Millisecond
	defer func() { retryEvery, lostAfter = was, wasLost }()
	busy := control.AgentState{ID: "a", Project: "shop", Status: control.StatusWorking}
	for name, c := range map[string]struct {
		does control.AgentState
		back bool
		want string
	}{
		"dark at work":  {busy, false, "I can't reach pc. It was still working on shop."},
		"a short gap":   {busy, true, ""},
		"dark but idle": {control.AgentState{ID: "a", Project: "shop", Status: control.StatusIdle}, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := &cutPlane{}
			r := New(Mesh{})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { Mesh{}.followOne(ctx, r, p, "pc", new(sync.WaitGroup)); close(done) }()
			defer func() { cancel(); <-done }()
			for up := false; !up; time.Sleep(time.Millisecond) {
				p.mu.Lock()
				if up = p.events != nil; up { // work that began after it was first seen
					p.agents = []control.AgentState{c.does}
					p.events <- control.FleetEvent{Kind: control.EventTurnStarted, AgentID: "a"}
				}
				p.mu.Unlock()
			}
			time.Sleep(50 * time.Millisecond)
			p.mu.Lock()
			p.off = !c.back
			p.mu.Unlock()
			p.cut()
			lctx, stop := context.WithTimeout(ctx, 500*time.Millisecond)
			defer stop()
			got := ""
			_ = r.Listen(lctx, 0, func(n News) error { got += n.Line; return nil })
			if got != c.want {
				t.Errorf("heard %q", got)
			}
		})
	}
}

func TestAnUndoInManyWords(t *testing.T) {
	for said, want := range map[string]string{
		"Can you undo that, please?": "undo", "no, undo it": "undo", "Actually, revert that.": "undo", "Undo your last change": "undo",
		"Bunu geri alır mısın?": "undo", "Lütfen geri al": "undo", "could you undo it anyway": "undo_anyway",
		"don't undo that": "", "undo the blue part": "", "can you": "", "no": "", "revert the header": "", "undo that and make it red": "",
	} {
		if got := undoWords(said, false); got != want {
			t.Errorf("%q is %q, want %q", said, got, want)
		}
	}
	if got := undoWords("ok, could you bring it back please", true); got != "redo" {
		t.Errorf("got %q", got)
	}
}
