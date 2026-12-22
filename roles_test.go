package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScreenshotReviewGoesToClaudeAndGeminiOnly(t *testing.T) {
	a := &Agent{session: &Session{}}
	out := a.routeCouncil("mentor__council", json.RawMessage(`{"prompt":"ok?","artifacts":["a.png"],"judges":["chatgpt","claude","gemini"],"continue_thread":true}`))
	var args map[string]any
	json.Unmarshal(out, &args)
	j, _ := json.Marshal(args["judges"])
	if string(j) != `["claude","gemini"]` || args["continue_thread"] != false {
		t.Fatalf("judges=%s continue=%v", j, args["continue_thread"])
	}
	if p, _ := args["prompt"].(string); !strings.HasPrefix(p, judgeRole) || !strings.Contains(p, "ok?") {
		t.Fatalf("judge role missing: %q", p)
	}
	twice := a.routeCouncil("mentor__council", out)
	var again map[string]any
	json.Unmarshal(twice, &again)
	if strings.Count(again["prompt"].(string), judgeRole[:30]) != 1 {
		t.Fatal("judge role added twice")
	}
	text := `{"prompt":"which lib?"}`
	if string(a.routeCouncil("mentor__council", json.RawMessage(text))) != text {
		t.Fatal("a question without screenshots was rerouted")
	}
}

func TestDoneNeedsJudgesPassAndBrotherYes(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the page")
	b.call(toolWrite, map[string]any{"path": "index.html"}, "saved", false)
	shot := map[string]any{"prompt": "x", "artifacts": []any{"s.png"}}
	if st := b.s.reviewState(); !st.changed || st.done(true) {
		t.Fatal("unreviewed page counted as done")
	}
	b.call("mentor__council", shot, "Claude: button overlaps title. FAIL\nGemini: PASS", false)
	if st := b.s.reviewState(); !st.judged || st.judgePass {
		t.Fatal("one FAIL must fail the judges")
	}
	b.call("mentor__council", shot, "Claude: PASS\nGemini: PASS", false)
	st := b.s.reviewState()
	if !st.judgePass || st.done(true) {
		t.Fatal("judges pass but brother has not seen it: not done")
	}
	if !st.done(false) {
		t.Fatal("without a brother tool, judges pass is done")
	}
	b.call("mentor__brother", shot, "NOT YET: too busy, I want calm", false)
	if st := b.s.reviewState(); !st.tasted || st.tasteYes || st.done(true) {
		t.Fatal("NOT YET counted as taste approval")
	}
	if n := b.s.reviewState().nextReviewNote("", true); !strings.Contains(n, "I want calm") {
		t.Fatalf("note does not pass on the brother's words: %s", n)
	}
	b.call("mentor__brother", shot, "YES, this is what I want", false)
	if !b.s.reviewState().done(true) {
		t.Fatal("judges PASS + brother YES is done")
	}
	b.call(toolEdit, map[string]any{"path": "style.css"}, "edited", false)
	if b.s.reviewState().done(true) {
		t.Fatal("a change after both reviews needs new reviews")
	}
}

func TestReviewOutcomeLabels(t *testing.T) {
	if o := (reviewState{changed: true, judged: true}).reviewOutcome(); !strings.HasPrefix(o, "BLOCKED") {
		t.Fatal(o)
	}
	if o := (reviewState{changed: true, judged: true, judgePass: true}).reviewOutcome(); !strings.HasPrefix(o, "DONE WITH NOTES") {
		t.Fatal(o)
	}
}

func TestNextReviewNoteUsesFreshShotInsteadOfLoopingScreenshots(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "desktop.png")
	os.WriteFile(png, []byte("\x89PNG\r\n\x1a\n"), 0o644)

	b := newRunBuilder(t)
	b.user("build ui")
	b.call(toolWrite, map[string]any{"path": "styles.css"}, "saved", false)
	b.call("screenshot", map[string]any{"target": "index.html"}, "[screenshot saved to "+png+"]", false)
	b.call("mentor__council", map[string]any{"artifacts": []any{png}}, "Claude: PASS\nGemini: PASS", false)

	st := b.s.reviewState()
	if st.freshShot != png || !st.judgePass || st.tasted {
		t.Fatalf("unexpected reviewState: %+v", st)
	}
	note := st.nextReviewNote("", true)
	if !strings.Contains(note, "Call brother RIGHT NOW") || !strings.Contains(note, "do NOT take another screenshot") {
		t.Fatalf("expected direct brother handoff with freshShot, got: %s", note)
	}
}

func TestRouteBrotherInjectsQualityBarAndAntiAnchoring(t *testing.T) {
	a := &Agent{session: &Session{}}
	// Turn 1 planning call (no image): injects fast code/plan framing
	planOut := a.routeBrother("mentor__brother", json.RawMessage(`{"prompt":"Build VortexSim"}`))
	var planArgs map[string]any
	json.Unmarshal(planOut, &planArgs)
	if p, _ := planArgs["prompt"].(string); !strings.HasPrefix(p, "You are my brother") || !strings.Contains(p, "exact root cause or invariants") {
		t.Fatalf("plan framing missing: %q", p)
	}
	// Turn 1 planning call WITH a user-supplied reference image (no files written yet): routes to brotherPlanRole, NOT review!
	refOut := a.routeBrother("mentor__brother", json.RawMessage(`{"prompt":"Lock CONTRACT.md from reference","artifacts":["reference.png"]}`))
	var refArgs map[string]any
	json.Unmarshal(refOut, &refArgs)
	if p, _ := refArgs["prompt"].(string); !strings.Contains(p, "exact numeric silhouette/proportion ratios") || strings.Contains(p, "Do NOT anchor") {
		t.Fatalf("pre-write reference image should use brotherPlanRole, got: %q", p)
	}
	// Visual review call (with image AFTER a file was written): injects anti-anchoring review framing + frontier context
	b := newRunBuilder(t)
	b.user("build a 3D replica")
	b.call("write_file", map[string]any{"path": "index.html"}, "saved", false)
	aBuilt := &Agent{session: b.s}
	revOut := aBuilt.routeBrother("mentor__brother", json.RawMessage(`{"prompt":"check this","artifacts":["shot.png"]}`))
	var revArgs map[string]any
	json.Unmarshal(revOut, &revArgs)
	if p, _ := revArgs["prompt"].(string); !strings.Contains(p, "Do NOT anchor") || !strings.Contains(p, "check this") {
		t.Fatalf("anti-anchoring review framing missing: %q", p)
	}
	// driftCheck ("Hey, quick pause") is left untouched
	driftIn := `{"prompt":"Hey, quick pause, this isn't a review.","artifacts":["shot.png"]}`
	if string(aBuilt.routeBrother("mentor__brother", json.RawMessage(driftIn))) != driftIn {
		t.Fatal("driftCheck prompt should not be rewritten")
	}
}

func TestEnsureRealImageArtifactKeepsReferenceAndPendingShot(t *testing.T) {
	dir := t.TempDir()
	ref := filepath.Join(dir, "reference.png")
	shot := filepath.Join(dir, "axon-shots", "desktop.png")
	os.MkdirAll(filepath.Dir(shot), 0o755)
	os.WriteFile(ref, []byte("png"), 0o644)
	os.WriteFile(shot, []byte("png"), 0o644)

	args := map[string]any{"artifacts": []any{ref}}
	if !ensureRealImageArtifact(args, shot) {
		t.Fatal("expected true")
	}
	arts, _ := args["artifacts"].([]any)
	if len(arts) != 2 || arts[0] != ref || arts[1] != shot {
		t.Fatalf("expected both reference and pendingShot attached, got: %#v", arts)
	}
}

func TestDriftCheckAsksBrotherEveryTenWrites(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "shot.png")
	os.WriteFile(png, []byte("\x89PNG\r\n\x1a\n"), 0o644)
	var asked []string
	reply := "# Frontier Council\n\n## ChatGPT Web\nMake the stride feel heavy."
	brother := Tool{Name: "mentor__brother", Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		asked = append(asked, string(raw))
		return reply, nil
	}}
	b := newRunBuilder(t)
	a := &Agent{session: b.s, tools: []Tool{brother}}
	b.user("make a calm landing page")
	b.call("screenshot", map[string]any{"target": "index.html"}, "saved "+png, false)
	at := 0
	for i := 0; i < driftEvery-1; i++ {
		b.call(toolWrite, map[string]any{"path": "f.html"}, "saved", false)
	}
	if note := a.driftCheck(context.Background(), &at); note != "" || len(asked) != 0 {
		t.Fatal("drift check before driftEvery writes")
	}
	b.call(toolWrite, map[string]any{"path": "g.html"}, "saved", false)
	if note := a.driftCheck(context.Background(), &at); !strings.Contains(note, "Make the stride feel heavy.") || !strings.Contains(a.idealNote(), "Make the stride feel heavy.") {
		t.Fatalf("no drift check at 10 writes: %q", note)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], "calm landing page") || !strings.Contains(asked[0], "shot.png") {
		t.Fatalf("brother not asked with the request and screenshot: %v", asked)
	}
	if note := a.driftCheck(context.Background(), &at); note != "" {
		t.Fatal("asked again with no new writes")
	}
	reply = "Drop the carousel, one hero image."
	for i := 0; i < driftEvery; i++ {
		b.call(toolWrite, map[string]any{"path": "f.html"}, "saved", false)
	}
	if note := a.driftCheck(context.Background(), &at); !strings.Contains(note, "one hero image") || strings.Contains(a.idealNote(), "stride") {
		t.Fatalf("change of direction not passed on: %q", note)
	}
}

func TestAVerdictThatCountsNoFailuresIsAPass(t *testing.T) {
	for said, want := range map[string]bool{
		"PASS. 12 passed, 0 FAILED.": true,
		"PASS: no checks failed.":    true,
		"Check 1 PASS\nCheck 2 FAIL": false,
		"No, FAIL.":                  false,
	} {
		if got := judgesPass(said); got != want {
			t.Errorf("%q: pass %v, want %v", said, got, want)
		}
	}
}
