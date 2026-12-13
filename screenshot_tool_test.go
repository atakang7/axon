package axon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "no Chrome") || strings.Contains(out, "Chrome did not start") {
		t.Skip(out)
	}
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
