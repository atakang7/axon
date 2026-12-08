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
