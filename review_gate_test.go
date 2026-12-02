package axon

import "testing"

func TestVisualChangeNeedsCouncilWithScreenshots(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the game")
	b.call(toolWrite, map[string]any{"path": "index.html"}, "saved index.html", false)
	if c, r := b.s.visualChange(); !c || r {
		t.Fatalf("after writing a page: changed=%v reviewed=%v", c, r)
	}
	b.call("council", map[string]any{"prompt": "looks ok?"}, "fine", false)
	if _, r := b.s.visualChange(); r {
		t.Fatal("council without screenshots is not a review")
	}
	b.call("mentor__council", map[string]any{"prompt": "what is wrong?", "artifacts": []any{"shot.png"}}, "the scene is black", false)
	if _, r := b.s.visualChange(); !r {
		t.Fatal("screenshots sent to council are a review")
	}
	b.call(toolEdit, map[string]any{"path": "style.css"}, "edited style.css", false)
	if _, r := b.s.visualChange(); r {
		t.Fatal("a change after the review needs a new review")
	}
}

func TestNonVisualChangeNeedsNoReview(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix it")
	b.call(toolEdit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if c, _ := b.s.visualChange(); c {
		t.Fatal("a Go change is not visual")
	}
}
