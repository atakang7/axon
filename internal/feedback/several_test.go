package feedback

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/undo"
)

func TestSeveralInManyWords(t *testing.T) {
	for said, want := range map[string]struct {
		action string
		n      int
	}{
		"Undo both, please": {"undo", 2}, "can you undo them both?": {"undo", 2}, "Undo both of them": {"undo", 2},
		"take both back": {"undo", 2}, "undo the last two": {"undo", 2}, "Undo your last 3 changes.": {"undo", 3},
		"undo both anyway": {"undo_anyway", 2}, "bring them both back": {"redo", 2}, "redo the last two": {"redo", 2},
		"undo them": {"undo", 0}, "undo all of those": {"undo", 0},
		"İkisini de geri al": {"undo", 2}, "Son üçünü geri alır mısın?": {"undo", 3}, "son iki değişikliği geri al": {"undo", 2}, "ikisini de geri getir": {"redo", 2},
		"undo that": {}, "undo the last change": {}, "undo both buttons": {}, "make both blue": {}, "both": {}, "don't undo both": {}, "": {},
	} {
		if action, n := severalWords(said); action != want.action || n != want.n {
			t.Errorf("%q is %q %d, want %v", said, action, n, want)
		}
	}
}

// One worker wrote two words after each other in one folder, another one a
// word in its own.
func TestUndoBothTakesBackBoth(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	m := control.NewManager("pc", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return painter{s.Cwd}, nil
	})
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	m.SetProofHook(func(_ context.Context, _ control.AgentState, turn control.Turn) *control.WorkCard {
		return &control.WorkCard{Headline: turn.Reply}
	})
	t.Cleanup(func() { _ = m.Stop(ctx, "all") })
	r := New(Mesh{Manager: m})
	r.Keep(stream.New(), filepath.Join(t.TempDir(), "waiting.json"))

	shop, blog := t.TempDir(), t.TempDir()
	told := 0
	finished := func(id string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			cards, _ := m.ListCards(ctx, false)
			if st, _ := m.Get(ctx, id); len(cards) == told+1 && st.Status == control.StatusIdle {
				told++
				if n := r.Tell(cards[0]); !r.Claim(n.ID) {
					t.Fatal("it cannot be told")
				}
				return
			}
			if time.Now().After(end) {
				t.Fatal("it never finished")
			}
		}
	}
	start := func(dir, word string) string {
		t.Helper()
		a, err := m.Spawn(ctx, control.SpawnSpec{Cwd: dir, InitialPrompt: "write " + word})
		if err != nil {
			t.Fatal(err)
		}
		finished(a.ID)
		return a.ID
	}
	are := func(wantShop, wantBlog string) {
		t.Helper()
		s, _ := os.ReadFile(filepath.Join(shop, "a.txt"))
		b, _ := os.ReadFile(filepath.Join(blog, "a.txt"))
		if string(s) != wantShop || string(b) != wantBlog {
			t.Fatalf("shop %q and blog %q, want %q and %q", s, b, wantShop, wantBlog)
		}
	}
	says := func(text string, want ...string) {
		t.Helper()
		got, err := r.Say(ctx, Words{Text: text})
		line := got.Line
		if err != nil {
			line = err.Error()
		}
		for _, w := range want {
			if !strings.Contains(line, w) {
				t.Fatalf("%q: told %q, want %q", text, line, w)
			}
		}
	}

	start(blog, "tags")
	says("undo both", "only one", "Wrote tags", "Nothing was changed")
	are("", "tags")
	a := start(shop, "blue")
	if _, err := m.Send(ctx, a, control.SendRequest{Prompt: "write green"}); err != nil {
		t.Fatal(err)
	}
	finished(a)
	are("green", "tags")

	says("undo them", "How many")
	are("green", "tags")
	says("undo both", "Undone", "Wrote green", "Wrote blue")
	are("", "tags")
	says("undo both", "undone already") // the same wish arriving twice
	are("", "tags")
	says("bring them both back", "Back", "Wrote green", "Wrote blue")
	are("green", "tags")

	// The user's own edit is kept, and what lies under it stays too.
	if err := os.WriteFile(filepath.Join(shop, "a.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	says("undo the last three", `Undone: "Wrote tags"`, `"Wrote green" is not`, "anyway", `So "Wrote blue" stays`)
	are("mine", "")
	says("undo it anyway", "Undone")
	are("blue", "")
	says("undo the last three", `Undone: "Wrote blue".`)
	are("", "")
}

func TestUndoBothWhileOneComputerIsOff(t *testing.T) {
	work, _ := shopAndBlog(t)
	work.cards[0].AgentID, work.cards[1].AgentID = "a", "b"
	known := stream.New()
	r := New(work)
	r.Keep(known, filepath.Join(t.TempDir(), "waiting.json"))
	work.cards[1].CreatedAt = time.Now()
	work.cards[0].CreatedAt = time.Now().Add(time.Second)
	for _, c := range []control.WorkCard{work.cards[1], work.cards[0]} {
		if !r.Claim(r.Tell(c).ID) {
			t.Fatal("it cannot be told")
		}
	}
	work.cards = work.cards[1:] // the lab went off, and Axon restarted
	r = New(work)
	r.Keep(known, filepath.Join(t.TempDir(), "waiting.json"))
	if c, err := r.Subject(context.Background(), Words{Project: "blog"}); err != nil || c.ID != "card-2" {
		t.Fatalf("the blog is %+v, %v", c, err)
	}
	got, err := r.Say(context.Background(), Words{Text: "undo both", Key: "k"})
	if err != nil || len(work.to) != 2 || work.to[0] != "lab/card-2" || work.to[1] != "pc/card-1" {
		t.Fatalf("%+v, %v; went to %v", got, err, work.to)
	}
	if work.replies[0].Action != "undo" || work.replies[0].Key == work.replies[1].Key {
		t.Fatalf("%+v", work.replies)
	}
}
