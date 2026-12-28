package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/tool"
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
	out, err := ScreenshotTool(dirWS(dir), t.TempDir()).Fn(context.Background(), json.RawMessage(`{"target":"index.html","wait_ms":200,"out":"shots"}`))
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
	ctx := WithProgress(context.Background(), func(step string) {
		_, f, _ := strings.Cut(step, tool.PictureSaved)
		f, _, _ = strings.Cut(f, "]")
		if _, err := os.Stat(f); err != nil {
			t.Errorf("bad announcement %q: %v", step, err)
		}
		seen[f] = true
	})
	for i := 1; i <= 2; i++ {
		out, err := ScreenshotTool(dirWS(dir), t.TempDir()).Fn(ctx, json.RawMessage(`{"target":"index.html","wait_ms":50}`))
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
	out, err := ScreenshotTool(dirWS(dir), t.TempDir()).Fn(context.Background(), json.RawMessage(`{"target":"index.html","wait_ms":300,"viewports":"desktop:800x600"}`))
	skipWithoutChrome(t, out, err)
	if !strings.Contains(out, "did not paint a frame") {
		t.Fatalf("frozen page not explained: %s", out)
	}
}

// Chrome can lose a frame for a tab behind another one (seen on a Mac): the
// page is fine, so it is asked again, and never blamed.
func TestScreenshotToolAsksAgainWhenChromeLosesAFrame(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	t.Setenv("AXON_SHOT_CAPTURE_MS", "3000")
	kept := shotScript
	t.Cleanup(func() { shotScript = kept })
	shoot := func(lost string) string {
		script := strings.Replace(string(kept), "const capture = () => ", "let asked = 0; const capture = () => ++asked <= "+lost+" ? new Promise(() => {}) : ", 1)
		if script == string(kept) {
			t.Fatal("the capture moved: this test no longer loses a frame")
		}
		shotScript = []byte(script)
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "index.html"), []byte(`<h1>x</h1>`), 0o644)
		out, err := ScreenshotTool(dirWS(dir), t.TempDir()).Fn(context.Background(), json.RawMessage(`{"target":"index.html","wait_ms":50,"viewports":"desktop:800x600"}`))
		skipWithoutChrome(t, out, err)
		return out
	}
	if out := shoot("1"); strings.Contains(out, "no screenshot") {
		t.Errorf("one lost frame cost the picture: %s", out)
	}
	if out := shoot("2"); !strings.Contains(out, "not the page's fault") {
		t.Errorf("a page that answers was blamed: %s", out)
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

// Many calls at once share one script; none may see half of it.
func TestTheScriptIsNeverSeenHalfWritten(t *testing.T) {
	for range 20 {
		dir := filepath.Join(t.TempDir(), "shots")
		var all sync.WaitGroup
		for range 16 {
			all.Add(1)
			go func() {
				defer all.Done()
				p, err := putScript(dir)
				if err != nil {
					t.Error(err)
					return
				}
				if b, err := os.ReadFile(p); err != nil || !bytes.Equal(b, shotScript) {
					t.Errorf("%d of %d bytes, %v", len(b), len(shotScript), err)
				}
			}()
		}
		all.Wait()
	}
}

// A Chrome that ends at once is told at once, with how it ended.
func TestAChromeThatEndsIsNotWaitedFor(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	self, err := os.Executable() // it does not know Chrome's flags, so it ends
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_CHROME", self)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>x</h1>"), 0o644)
	began := time.Now()
	_, err = ScreenshotTool(dirWS(dir), t.TempDir()).Fn(context.Background(), json.RawMessage(`{"target":"index.html"}`))
	if err == nil || !strings.Contains(err.Error(), "exit code 2") {
		t.Errorf("%v", err)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("waited %s", took)
	}
}
