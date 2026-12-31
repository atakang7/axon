package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type dirWS string

func (d dirWS) Dir() string                    { return string(d) }
func (d dirWS) ResolvePath(p string) string    { return filepath.Join(string(d), p) }
func (d dirWS) RecordEdit(path, before string) {}

func TestScreenshotToolServesLocalPageAtBothSizes(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<body style="background:#fdf6ec"><script>console.error("boom")</script></body>`), 0o644)
	out, err := ScreenshotTool(dirWS(dir)).Fn(context.Background(), json.RawMessage(`{"target":"index.html","wait_ms":200,"out":"shots"}`))
	skipWithoutChrome(t, out, err)
	for _, f := range []string{"desktop.png", "phone.png"} {
		if _, err := os.Stat(filepath.Join(dir, "shots", f)); err != nil {
			t.Fatalf("%s missing: %s", f, out)
		}
	}
	if !strings.Contains(out, "boom") {
		t.Fatalf("console error not reported: %s", out)
	}
}

// Each picture is announced while the call still runs, so the chat shows it at
// once, and two calls in the same second never share a file.
func TestScreenshotToolAnnouncesEachShotAsItLands(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>hi</h1>"), 0o644)
	seen := map[string]bool{}
	a := &Agent{onEvent: func(_ context.Context, e Event) {
		_, files := splitImageResult(e.Text)
		for _, f := range files {
			if _, err := os.Stat(f); err != nil || e.Kind != KindToolProgress || e.Tool.ID != "c1" {
				t.Errorf("bad announcement %+v: %v", e, err)
			}
			seen[f] = true
		}
	}}
	tc := ToolCall{ID: "c1"}
	tc.Function.Name = "screenshot"
	for i := 1; i <= 2; i++ {
		out, err := ScreenshotTool(dirWS(dir)).Fn(a.toolContext(context.Background(), tc), json.RawMessage(`{"target":"index.html","wait_ms":50}`))
		if err != nil {
			if strings.Contains(err.Error(), "Chrome") {
				t.Skip(err)
			}
			t.Fatal(err)
		}
		if len(seen) != 2*i {
			t.Fatalf("call %d: %d distinct shots announced, want %d: %s", i, len(seen), 2*i, out)
		}
	}
}

// A page that never paints again (a heavy WebGL scene on software GL, a busy
// loop) used to hang the call until it was killed with no reason; now it
// comes back with "did not paint a frame".
func TestScreenshotToolReportsAPageThatNeverPaints(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	t.Setenv("AXON_SHOT_CAPTURE_MS", "1000")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<h1>x</h1><script>onload=()=>setTimeout(()=>{for(;;){}},50)</script>`), 0o644)
	out, err := ScreenshotTool(dirWS(dir)).Fn(context.Background(), json.RawMessage(`{"target":"index.html","wait_ms":300,"viewports":"desktop:800x600"}`))
	skipWithoutChrome(t, out, err)
	if !strings.Contains(out, "did not paint a frame") {
		t.Fatalf("frozen page not explained: %s", out)
	}
}

// A long wait_ms must fit in the call's time limit (a 25s wait was killed at 30s).
func TestScreenshotBudgetCoversTheWait(t *testing.T) {
	for _, w := range []int{1500, 25000, maxShotWait} {
		if need := time.Duration(w)*time.Millisecond + 6500*time.Millisecond + 8*time.Second + 15*time.Second; shotBudget(w) <= need {
			t.Fatalf("wait %dms: budget %s <= %s", w, shotBudget(w), need)
		}
	}
}

// skipWithoutChrome skips on a machine whose Chrome is missing or will not
// start (a CI release runner), and fails on any other error.
func skipWithoutChrome(t *testing.T, out string, err error) {
	t.Helper()
	if s := out + fmt.Sprint(err); strings.Contains(s, "no Chrome") || strings.Contains(s, "Chrome did not start") {
		t.Skip(s)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestScreenshotToolIsFastOnEveryPageShape(t *testing.T) {
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.js" {
			select {
			case <-time.After(60 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		w.Write([]byte(`<html><body>hi<script src="/slow.js"></script></body></html>`))
	}))
	defer hang.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ok.html"), []byte(`<h1>ok</h1>`), 0o644)
	os.WriteFile(filepath.Join(dir, "bad.html"), []byte(`<img src="nope.png"><script>console.error("boom");undefinedFn()</script>`), 0o644)
	cases := map[string]string{
		"ok":          `{"target":"ok.html","wait_ms":100}`,
		"errors":      `{"target":"bad.html","wait_ms":100}`,
		"hanging":     `{"target":"` + hang.URL + `/","wait_ms":100}`,
		"unreachable": `{"target":"http://127.0.0.1:1/","wait_ms":100}`,
		"missing":     `{"target":"nope.html"}`,
	}
	// A hosted runner needs 10s only to start Chrome; both limits are far under
	// the 60s the hanging page holds its script for.
	limit := 10 * time.Second
	if os.Getenv("CI") != "" {
		limit = 25 * time.Second
	}
	for name, args := range cases {
		s := time.Now()
		out, err := ScreenshotTool(dirWS(dir)).Fn(context.Background(), json.RawMessage(args))
		d := time.Since(s)
		t.Logf("%-11s %5.1fs err=%v out=%.300s", name, d.Seconds(), err, out)
		if d > limit {
			t.Errorf("%s took %v; a tool call must stay under %v or it compounds: %s", name, d, limit, out)
		}
		if name != "missing" && err != nil && strings.Contains(err.Error(), "Chrome did not start") {
			t.Skip(err)
		}
		if name != "missing" && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
