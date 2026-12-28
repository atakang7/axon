package axon

import (
	"context"
	"strings"
	"testing"
)

func TestVisualChangeNeedsCouncilWithScreenshots(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the game")
	b.call(toolWrite, map[string]any{"path": "index.html"}, "saved index.html", false)
	if c, r := visualChange(b.s, ""); !c || r {
		t.Fatalf("after writing a page: changed=%v reviewed=%v", c, r)
	}
	b.call("council", map[string]any{"prompt": "looks ok?"}, "fine", false)
	if _, r := visualChange(b.s, ""); r {
		t.Fatal("council without screenshots is not a review")
	}
	b.call("mentor__council", map[string]any{"prompt": "what is wrong?", "artifacts": []any{"shot.png"}}, "the scene is black", false)
	if _, r := visualChange(b.s, ""); !r {
		t.Fatal("screenshots sent to council are a review")
	}
	b.call(toolEdit, map[string]any{"path": "style.css"}, "edited style.css", false)
	if _, r := visualChange(b.s, ""); r {
		t.Fatal("a change after the review needs a new review")
	}
}

func TestNonVisualChangeNeedsNoReview(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix it")
	b.call(toolEdit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if c, _ := visualChange(b.s, ""); c {
		t.Fatal("a Go change is not visual")
	}
}

func TestRequiredReviewStopsWithoutAReviewer(t *testing.T) {
	a := &Agent{settings: Settings{Review: ReviewSettings{Required: true}}.WithDefaults()}
	if err := a.reviewerReady(context.Background()); err == nil || !strings.Contains(err.Error(), "no council tool") {
		t.Fatalf("no council tool must stop the turn: %v", err)
	}
	a.tools = []Tool{{Name: "mentor__council"}}
	if err := a.reviewerReady(context.Background()); err != nil {
		t.Fatalf("a council tool without a probe is enough: %v", err)
	}
	a.settings.Review.Required = false
	a.tools = nil
	if err := a.reviewerReady(context.Background()); err != nil {
		t.Fatalf("not required: %v", err)
	}
}

func TestCouncilUnanswered(t *testing.T) {
	for _, c := range []struct {
		m    Msg
		want bool
	}{
		{Msg{Content: "# Frontier Council — 0/3 Brothers Responded"}, true},
		{Msg{Content: "Chrome extension is not connected yet"}, true},
		{Msg{Content: "boom", ToolFailed: true}, true},
		{Msg{Content: "# Frontier Council — 2/3 Brothers Responded\nthe sky is too dark"}, false},
	} {
		if got := councilUnanswered(c.m); got != c.want {
			t.Errorf("%q: got %v", c.m.Content, got)
		}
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
