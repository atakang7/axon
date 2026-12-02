package axon

import "testing"

func TestParseLessonsKeepsWellFormedLinesOnly(t *testing.T) {
	got := parseLessons("Here you go:\n- rule | contract-before-code | Write the acceptance checks before any code so the end check has a target.\nlesson | x | too short\nfoo | bar | not a valid kind at all here\nlesson | test-at-real-speed | Run the gameplay test at real frame rate, not a stepped hook, before claiming it plays.\nNONE")
	if len(got) != 2 || got[0].Key != "contract-before-code" || got[1].Kind != "lesson" {
		t.Fatalf("got %+v", got)
	}
}

func TestRequiredReviewIsNotCappedAtTwo(t *testing.T) {
	a := &Agent{}
	if a.reviewLimit() != 2 {
		t.Fatal("advice review should nudge twice")
	}
	a.settings.Review.Required = true
	if a.reviewLimit() <= 2 {
		t.Fatal("required review gave up after two notes")
	}
}
