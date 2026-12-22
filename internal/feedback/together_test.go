package feedback

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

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
