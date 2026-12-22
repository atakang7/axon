package feedback

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/state"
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
		r.Keep(filepath.Join(dir, "told.json"))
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
	told, _ := lab.Take()
	if err := pc.Merge("lab", told); err != nil {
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
