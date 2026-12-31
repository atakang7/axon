package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVisualChangeNeedsCouncilWithScreenshots(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the game")
	b.call(toolWrite, map[string]any{"path": "index.html"}, "saved index.html", false)
	if c, r := reviewsOf(b.s).visualChange(""); !c || r {
		t.Fatalf("after writing a page: changed=%v reviewed=%v", c, r)
	}
	b.call("council", map[string]any{"prompt": "looks ok?"}, "fine", false)
	if _, r := reviewsOf(b.s).visualChange(""); r {
		t.Fatal("council without screenshots is not a review")
	}
	b.call("mentor__council", map[string]any{"prompt": "what is wrong?", "artifacts": []any{"shot.png"}}, "the scene is black", false)
	if _, r := reviewsOf(b.s).visualChange(""); !r {
		t.Fatal("screenshots sent to council are a review")
	}
	b.call(toolEdit, map[string]any{"path": "style.css"}, "edited style.css", false)
	if _, r := reviewsOf(b.s).visualChange(""); r {
		t.Fatal("a change after the review needs a new review")
	}
}

func TestNonVisualChangeNeedsNoReview(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix it")
	b.call(toolEdit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if c, _ := reviewsOf(b.s).visualChange(""); c {
		t.Fatal("a Go change is not visual")
	}
}

func TestRequiredReviewStopsWithoutAReviewer(t *testing.T) {
	a := &Agent{settings: Settings{Review: ReviewSettings{Required: true}}.WithDefaults()}
	if err := a.crew().reviewerReady(context.Background()); err == nil || !strings.Contains(err.Error(), "no council tool") {
		t.Fatalf("no council tool must stop the turn: %v", err)
	}
	a.tools = []Tool{{Name: "mentor__council"}}
	if err := a.crew().reviewerReady(context.Background()); err != nil {
		t.Fatalf("a council tool without a probe is enough: %v", err)
	}
	a.settings.Review.Required = false
	a.tools = nil
	if err := a.crew().reviewerReady(context.Background()); err != nil {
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

func gateAgent(msgs ...Msg) *Agent {
	return &Agent{tools: []Tool{{Name: "brother"}, {Name: "council"}, {Name: "write_file"}, {Name: "bash"}},
		session: &Session{Messages: msgs}}
}

func gcall(id, name, args string) Msg {
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = id, name, args
	return Msg{Role: "assistant", ToolCalls: []ToolCall{tc}}
}

func gresult(id, out string) Msg { return Msg{Role: "tool", ToolCallID: id, Content: out} }

func TestRouteCouncilAutoAttachesPendingShot(t *testing.T) {
	tmp := t.TempDir()
	png := filepath.Join(tmp, "desktop.png")
	if err := os.WriteFile(png, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	user := Msg{Role: "user", Content: "build ui"}
	ag := gateAgent(
		user,
		gcall("b", "brother", `{}`), gresult("b", "plan"),
		gcall("s", "screenshot", `{}`), gresult("s", "[screenshot saved to "+png+"]\n{\"problems\":[]}"),
	)
	out := ag.crew().routeCouncil("council", json.RawMessage(`{"prompt":"check autopilot"}`))
	if !strings.Contains(string(out), filepath.Base(png)) {
		t.Fatalf("expected pending screenshot to be auto-attached, got %s", string(out))
	}
	var args map[string]any
	if err := json.Unmarshal(out, &args); err != nil {
		t.Fatal(err)
	}
	if !sentImage(args) {
		t.Fatalf("expected sentImage(args) to be true after auto-attach: %s", string(out))
	}
	// Hallucinated/missing image path should be replaced with the real pending screenshot.
	out2 := ag.crew().routeCouncil("council", json.RawMessage(`{"prompt":"check","artifacts":["C:\\does-not-exist\\fake.png"]}`))
	if strings.Contains(string(out2), "fake.png") || !strings.Contains(string(out2), filepath.Base(png)) {
		t.Fatalf("expected missing image path to be replaced with real pending shot, got %s", string(out2))
	}
}

func TestCouncilCallAlwaysCarriesContract(t *testing.T) {
	a := &Agent{session: &Session{Cwd: "/w"}}
	a.settings.Review.Contract = "CONTRACT.md"
	out := string(a.crew().attachContract("mentor__council", json.RawMessage(`{"prompt":"x","artifacts":["a.png"]}`)))
	if !strings.Contains(out, "CONTRACT.md") || !strings.Contains(out, "a.png") {
		t.Fatalf("contract not attached: %s", out)
	}
	same := `{"artifacts":["CONTRACT.md"]}`
	if string(a.crew().attachContract("mentor__council", json.RawMessage(same))) != same {
		t.Fatal("contract attached twice")
	}
	if string(a.crew().attachContract("write", json.RawMessage(same))) != same {
		t.Fatal("non-council call changed")
	}
}

func TestBrotherReviewCarriesContractWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CONTRACT.md"), []byte("ideal"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{session: &Session{Cwd: dir}}
	out := string(a.crew().attachContract("mentor__brother", json.RawMessage(`{"prompt":"review","artifacts":["shot.png"]}`)))
	if !strings.Contains(out, "CONTRACT.md") || !strings.Contains(out, "shot.png") {
		t.Fatalf("screenshot review lost the contract: %s", out)
	}
	none := `{"prompt":"x"}`
	if string((&Agent{session: &Session{Cwd: t.TempDir()}}).crew().attachContract("mentor__brother", json.RawMessage(none))) != none {
		t.Fatal("attached a contract that does not exist")
	}
}

func TestBrotherPromptCarriesRunLedger(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build a page")
	a := &Agent{session: b.s}
	a.crew().markRunStart()
	a.session.Requests += 7
	a.session.Cost += 0.42
	out := a.crew().attachLedger(json.RawMessage(`{"prompt":"review this"}`))
	var args map[string]any
	if err := json.Unmarshal(out, &args); err != nil {
		t.Fatal(err)
	}
	p, _ := args["prompt"].(string)
	for _, want := range []string{"[run ledger]", "7 model steps", "$0.42", "STOP", "review this"} {
		if !strings.Contains(p, want) {
			t.Errorf("ledger prompt lacks %q: %s", want, p)
		}
	}
}
