package feedback

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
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
	m := control.NewManager("pc", nil)
	_, _ = m.PublishCard(context.Background(), control.WorkCard{Headline: "Old"})
	mesh := Mesh{Manager: m, Quiet: func(id string) bool { return id == "round" }}
	r := New(mesh)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { mesh.Follow(ctx, r); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(100 * time.Millisecond) // the follower reads what is already there
	for _, c := range []control.WorkCard{{Headline: "Round", AgentID: "round"}, {Headline: "New"}, {Headline: "Newer"}} {
		if _, err := m.PublishCard(ctx, c); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	lctx, stop := context.WithTimeout(ctx, 400*time.Millisecond)
	defer stop()
	var got []string
	_ = r.Listen(lctx, 0, func(n News) error { got = append(got, n.Line); return nil })
	if strings.Join(got, " ") != "New. Newer." {
		t.Fatalf("heard %q", got)
	}
}
