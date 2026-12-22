package feedback

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/state"
	"github.com/atakang7/axon/v2/internal/stream"
)

func TestARestartNeitherLosesNewsNorRepeatsIt(t *testing.T) {
	dir := t.TempDir()
	disk, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	// run is one life of Axon: what its user hears, of which they take in the first few.
	run := func(takesIn int, publish ...control.WorkCard) (heard []string) {
		m := control.NewManager("pc", nil)
		if err := m.EnablePersistence(disk); err != nil {
			t.Fatal(err)
		}
		for _, c := range publish {
			time.Sleep(2 * time.Millisecond)
			if _, err := m.PublishCard(context.Background(), c); err != nil {
				t.Fatal(err)
			}
		}
		mesh := Mesh{Manager: m}
		r := New(mesh)
		r.Keep(stream.Open(filepath.Join(dir, "stream")), filepath.Join(dir, "waiting.json"))
		ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer stop()
		done := make(chan struct{})
		go func() { mesh.Follow(ctx, r); close(done) }()
		time.Sleep(100 * time.Millisecond) // a plugin joins a little later, from now on
		Local{Router: r}.Listen(ctx, func(n News) {
			if len(heard) < takesIn && r.Claim(n.ID) {
				heard = append(heard, n.Line)
			}
		})
		<-done
		return heard
	}
	if got := run(1, control.WorkCard{Headline: "First"}, control.WorkCard{Headline: "Second"}); len(got) != 1 {
		t.Fatalf("first life: heard %q", got)
	}
	if got := run(9); len(got) != 1 || got[0] != "Second." {
		t.Fatalf("after a restart: heard %q, want what was not heard yet", got)
	}
	if got := run(9); len(got) != 0 {
		t.Fatalf("after another: heard %q again", got)
	}
}

func TestWhatOneMachineToldTheOtherDoesNotTellAgain(t *testing.T) {
	pc, lab := New(nil), New(nil)
	c := control.WorkCard{ID: "card-1", Machine: "lab", Headline: "The cart is blue"}
	if !lab.Claim(lab.Tell(c).ID) {
		t.Fatal("not told at all")
	}
	told, _ := lab.known.Take()
	if err := pc.known.Merge("lab", told); err != nil {
		t.Fatal(err)
	}
	if pc.Claim(pc.Tell(c).ID) {
		t.Error("told twice")
	}
	c.Headline = "The cart is darker"
	if !pc.Claim(pc.Tell(c).ID) {
		t.Error("the change was not told")
	}
	c.ID = "card-2"
	if !pc.Claim(pc.Tell(c).ID) {
		t.Error("another result was not told")
	}
}

// A clock that ran ahead and is put right, as on a PC with two systems.
func TestNewsIsToldAfterTheClockWasSetBack(t *testing.T) {
	dir := t.TempDir()
	disk, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	start := func() *control.Manager {
		m := control.NewManager("pc", nil)
		if err := m.EnablePersistence(disk); err != nil {
			t.Fatal(err)
		}
		return m
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if _, err := start().PublishCard(ctx, control.WorkCard{Headline: "Before"}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "state.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	ahead := time.Now().Add(3 * time.Hour).Format(time.RFC3339Nano)
	moved := regexp.MustCompile(`("created_at": ?)"[^"]*"`).ReplaceAll(b, []byte(`${1}"`+ahead+`"`))
	if string(moved) == string(b) {
		t.Fatalf("no times in %s", b)
	}
	if err := os.WriteFile(file, moved, 0o600); err != nil {
		t.Fatal(err)
	}

	if disk, err = state.Open(dir); err != nil {
		t.Fatal(err)
	}
	m := start()
	r := New(Mesh{Manager: m})
	var following sync.WaitGroup
	following.Go(func() { Mesh{Manager: m}.Follow(ctx, r) })
	defer following.Wait()
	defer stop()
	time.Sleep(100 * time.Millisecond) // it has looked at what is there
	if _, err := m.PublishCard(ctx, control.WorkCard{Headline: "After"}); err != nil {
		t.Fatal(err)
	}
	heard := ""
	_ = r.Listen(ctx, 0, func(n News) error {
		if heard += n.Line; strings.Contains(heard, "After") {
			stop()
		}
		return nil
	})
	if !strings.Contains(heard, "After.") {
		t.Errorf("heard %q", heard)
	}
}
