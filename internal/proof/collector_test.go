package proof

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestCollector_GitDiffLiveURLDualViewportShotsAndDigest(t *testing.T) {
	ws := t.TempDir()
	shotsRoot := t.TempDir()

	// Initialize a real git repo with a committed baseline + uncommitted edit!
	if _, err := exec.LookPath("git"); err == nil {
		run := func(args ...string) {
			c := exec.Command("git", args...)
			c.Dir = ws
			_ = c.Run()
		}
		run("init", "-b", "main")
		run("config", "user.email", "test@axon.local")
		run("config", "user.name", "Axon Test")
		_ = os.WriteFile(filepath.Join(ws, "index.html"), []byte("<h1>v1</h1>\n"), 0o644)
		run("add", "index.html")
		run("commit", "-m", "init")
		// Now modify index.html like a runner just built v2!
		_ = os.WriteFile(filepath.Join(ws, "index.html"), []byte("<h1>Hero v2</h1><p>Render-style cards</p>\n"), 0o644)
	}

	// Start a live local preview HTTP server to verify auto-URL detection + screenshot capture.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>Hero v2</body></html>"))
	}))
	defer srv.Close()

	fakeCapture := func(_ context.Context, targetURL, outDir string) ([]ShotResult, error) {
		if !strings.HasPrefix(targetURL, "http://127.0.0.1:") {
			t.Errorf("unexpected screenshot targetURL: %q", targetURL)
		}
		d := filepath.Join(outDir, "desktop.png")
		m := filepath.Join(outDir, "phone.png")
		_ = os.WriteFile(d, []byte("fake-desktop-png"), 0o644)
		_ = os.WriteFile(m, []byte("fake-mobile-png"), 0o644)
		return []ShotResult{
			{Label: "Desktop (1280×800)", PNGPath: d},
			{Label: "Mobile (390×844)", PNGPath: m},
		}, nil
	}

	col := NewCollector(shotsRoot, fakeCapture)
	col.ProbePorts = false

	reply := "## Summary\n## Render-style Hero & Episode Grid Ready\n- Swapped hero typography and added 8 episode cards\n- Verified all 11 pages PASS with 0 broken links\n- Live preview running at " + srv.URL + "/index.html\n\nShould we keep the indigo accent or switch to emerald?"

	card := col.Collect(context.Background(), control.AgentState{
		ID:      "zperson:w1",
		Name:    "vlog",
		Runner:  "claude",
		Project: "vlog",
		Cwd:     ws,
		Machine: "zperson",
	}, control.Turn{Prompt: "Build vlog hero", Reply: reply})

	if card.Headline != "Render-style Hero & Episode Grid Ready" {
		t.Fatalf("unexpected Headline: %q", card.Headline)
	}
	if card.Kind != control.CardDecision || !strings.Contains(card.Question, "indigo accent") {
		t.Fatalf("expected decision card with question, got kind=%s q=%q", card.Kind, card.Question)
	}
	if len(card.CoreBullets) < 2 || card.VerifyStatus != "pass" {
		t.Fatalf("unexpected bullets/verify: bullets=%v verify=%s", card.CoreBullets, card.VerifyStatus)
	}
	if card.LiveURL != srv.URL+"/index.html" {
		t.Fatalf("LiveURL = %q, want %q", card.LiveURL, srv.URL+"/index.html")
	}

	// Must contain 1 URL + 2 viewport PNGs (Desktop + Mobile) + modified file!
	imgCount := 0
	for _, a := range card.Artifacts {
		if a.Type == "image" {
			imgCount++
		}
	}
	if imgCount != 2 {
		t.Fatalf("expected 2 viewport screenshots (Desktop + Mobile), got %d in %+v", imgCount, card.Artifacts)
	}
	if _, err := exec.LookPath("git"); err == nil {
		if card.Branch != "main" || !strings.Contains(card.DiffText, "Hero v2") {
			t.Fatalf("git delta not captured: branch=%q diff=%q", card.Branch, card.DiffText)
		}
	}
}
