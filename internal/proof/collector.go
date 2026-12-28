// Package proof implements Axon's system-owned "No Proof, Not Ready" Output
// Block Collector. Instead of relying on agent prompts to remember screenshots
// or format summaries, Collector runs automatically after any runner (Axon,
// Claude Code, Codex, Antigravity) finishes a turn and packages:
//   - Real git branch, changed-file stat, and bounded unified diff
//   - Auto-detected live local preview URL (or static HTML entrypoint)
//   - Dual-viewport Desktop (1280x800) + Mobile (390x844) PNG screenshots
//   - Distilled 1-line Headline, 3 Core Bullets, optional Question, and Verify badge
package proof

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/proctree"
)

// ShotResult describes one captured viewport screenshot.
type ShotResult struct {
	Label   string // e.g. "Desktop (1280×800)", "Mobile (390×844)"
	PNGPath string
}

// Screenshotter captures Desktop + Mobile viewport PNGs of targetURL into outDir.
type Screenshotter func(ctx context.Context, targetURL, outDir string) ([]ShotResult, error)

// Collector packages verified post-turn WorkCards across all runners and OSes.
type Collector struct {
	ShotsDir   string
	Capture    Screenshotter
	ProbePorts bool
	RunChecks  bool // run the project's own tests after a change
}

var (
	localURLRe = regexp.MustCompile(`https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0):(\d{2,5})(?:/[^\s)"'<>]*)?`)
	mdHeaderRe = regexp.MustCompile(`^#{1,4}\s+(.+)$`)
	bulletRe   = regexp.MustCompile(`^(?:[-*•]|\d+\.)\s+(.+)$`)
)

// NewCollector creates a cross-platform Proof Collector writing screenshots to shotsDir.
func NewCollector(shotsDir string, capture Screenshotter) *Collector {
	if shotsDir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			shotsDir = filepath.Join(home, ".config", "axon", "proof-shots")
		} else {
			shotsDir = filepath.Join(os.TempDir(), "axon-proof-shots")
		}
	}
	return &Collector{
		ShotsDir:   shotsDir,
		Capture:    capture,
		ProbePorts: true,
		RunChecks:  true,
	}
}

// Hook returns a control.ProofHook ready to plug into control.Manager.SetProofHook.
func (c *Collector) Hook() control.ProofHook {
	return func(ctx context.Context, st control.AgentState, t control.Turn) *control.WorkCard {
		card := c.Collect(ctx, st, t)
		return &card
	}
}

// Collect inspects workspace git state, live preview ports/HTML, screenshots,
// and runner output to produce a canonical visual-first WorkCard.
func (c *Collector) Collect(ctx context.Context, st control.AgentState, t control.Turn) control.WorkCard {
	reply := t.Reply
	if t.Look {
		return answer(st, t)
	}
	dir := strings.TrimSpace(st.Cwd)
	branch, diffStat, diffText, changedFiles := collectGitDelta(ctx, dir)
	if t.Known { // exactly this turn's work, not all that was never committed
		diffStat, diffText, changedFiles = t.DiffStat, t.DiffText, t.Files
	}
	headline, bullets, question := DistillDigest(st.Name, t.Prompt, reply, changedFiles)

	var artifacts []control.Artifact
	liveURL := detectLiveURL(reply, dir, false)
	named := liveURL != ""
	if !named && c.ProbePorts {
		// Something on a usual port may be another project: worth showing, no proof.
		liveURL = detectLiveURL("", dir, true)
	}
	shotTarget := liveURL
	var pictures []ShotResult

	// If no live server is listening, check for a static built HTML entrypoint
	// so static sites STILL get automatic Desktop + Mobile visual proof!
	var tempSrv *http.Server
	if shotTarget == "" && dir != "" {
		if htmlEntry := findStaticHTMLEntry(dir); htmlEntry != "" {
			if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
				root := filepath.Dir(htmlEntry)
				base := filepath.Base(htmlEntry)
				tempSrv = &http.Server{Handler: http.FileServer(http.Dir(root))}
				go tempSrv.Serve(ln)
				shotTarget = "http://" + ln.Addr().String() + "/" + base
			}
		}
	}
	if tempSrv != nil {
		defer tempSrv.Close()
	}

	if liveURL != "" {
		artifacts = append(artifacts, control.Artifact{
			Type:    "url",
			Href:    liveURL,
			Caption: "Open Live Preview",
		})
	}

	if shotTarget != "" && c.Capture != nil {
		outDir := filepath.Join(c.ShotsDir, fmt.Sprintf("%s-%d", sanitizeID(st.ID), time.Now().UnixMilli()))
		if err := os.MkdirAll(outDir, 0o755); err == nil {
			sctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			shots, serr := c.Capture(sctx, shotTarget, outDir)
			cancel()
			if serr == nil {
				pictures = shots
				for _, sh := range shots {
					if fi, err := os.Stat(sh.PNGPath); err == nil && fi.Size() > 0 {
						artifacts = append(artifacts, control.Artifact{
							Type:    "image",
							Path:    sh.PNGPath,
							Caption: sh.Label,
						})
					}
				}
			}
		}
	}

	page := verdict{}
	if shotTarget != "" && (named || liveURL == "") {
		page = checkPage(ctx, shotTarget, pictures)
	}
	result := c.check(ctx, dir, t, page)

	for i, f := range changedFiles {
		if i >= 4 {
			break
		}
		full := f
		if dir != "" && !filepath.IsAbs(f) {
			full = filepath.Join(dir, f)
		}
		artifacts = append(artifacts, control.Artifact{
			Type:    "file",
			Path:    full,
			Caption: f,
		})
	}

	kind := control.CardReview
	if question != "" {
		kind = control.CardDecision
	} else if len(changedFiles) == 0 && liveURL == "" {
		kind = control.CardDone
	}

	runner := st.Runner
	if runner == "" {
		runner = "axon"
	}

	return control.WorkCard{
		AgentID:      st.ID,
		Runner:       runner,
		Project:      st.Project,
		Cwd:          dir,
		Branch:       branch,
		Machine:      st.Machine,
		Kind:         kind,
		Headline:     headline,
		Summary:      clipClean(reply, 420),
		CoreBullets:  bullets,
		LiveURL:      liveURL,
		DiffStat:     diffStat,
		DiffText:     diffText,
		VerifyStatus: result.status,
		Checked:      result.checked,
		Artifacts:    artifacts,
		Question:     question,
	}
}

// answer is what a question brought. There is nothing to look at or to check.
func answer(st control.AgentState, t control.Turn) control.WorkCard {
	var said []string
	for _, line := range strings.Split(t.Reply, "\n") {
		if m := bulletRe.FindStringSubmatch(line); m != nil {
			line = m[1]
		}
		if line = cleanInlineMD(strings.TrimLeft(line, "# ")); line != "" {
			said = append(said, line)
		}
	}
	headline, bullets, question := DistillDigest(st.Name, t.Prompt, t.Reply, nil)
	kind := control.CardDone
	if question != "" {
		kind = control.CardDecision
	}
	return control.WorkCard{AgentID: st.ID, Runner: st.Runner, Project: st.Project, Cwd: st.Cwd, Machine: st.Machine,
		Kind: kind, Look: true, Headline: headline, Summary: clipClean(strings.Join(said, " "), 420), CoreBullets: bullets, Question: question}
}

// DistillDigest extracts a crisp 1-line headline, up to 3 core bullets, and any
// decision question from raw runner output.
func DistillDigest(workerName, prompt, reply string, changedFiles []string) (headline string, bullets []string, question string) {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		if m := mdHeaderRe.FindStringSubmatch(line); m != nil {
			cand := cleanInlineMD(m[1])
			if headline == "" && !isGenericHeader(cand) {
				headline = cand
			}
			continue
		}
		if m := bulletRe.FindStringSubmatch(line); m != nil {
			if len(bullets) < 3 {
				b := clipClean(cleanInlineMD(m[1]), 140)
				if b != "" {
					bullets = append(bullets, b)
				}
			}
			continue
		}
		if strings.HasSuffix(line, "?") && len(line) <= 180 {
			question = cleanInlineMD(line)
		}
		if headline == "" && !strings.HasSuffix(line, "?") {
			headline = clipClean(cleanInlineMD(line), 90)
		}
	}

	if headline == "" {
		base := strings.TrimSpace(workerName)
		if base == "" {
			base = "Task"
		}
		if len(changedFiles) > 0 {
			headline = fmt.Sprintf("%s — updated %d file(s)", base, len(changedFiles))
		} else if p := clipClean(prompt, 72); p != "" {
			headline = fmt.Sprintf("%s — %s", base, p)
		} else {
			headline = base + " — step complete"
		}
	}
	if len(headline) > 95 {
		headline = strings.ToValidUTF8(headline[:92], "") + "…"
	}
	if len(bullets) == 0 && len(changedFiles) > 0 {
		shown := changedFiles
		if len(shown) > 3 {
			shown = shown[:3]
		}
		bullets = append(bullets, "Modified: "+strings.Join(shown, ", "))
	}
	return headline, bullets, question
}

func collectGitDelta(ctx context.Context, dir string) (branch, stat, diff string, files []string) {
	if dir == "" {
		return "", "", "", nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return "", "", "", nil
	}
	gctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	branch = runGitCmd(gctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	statusOut := runGitCmd(gctx, dir, "status", "--porcelain")
	for _, line := range strings.Split(statusOut, "\n") {
		if len(line) > 3 {
			f := strings.TrimSpace(line[3:])
			if idx := strings.Index(f, " -> "); idx >= 0 {
				f = f[idx+4:]
			}
			if f != "" {
				files = append(files, f)
			}
		}
	}
	stat = runGitCmd(gctx, dir, "diff", "--stat", "HEAD")
	if stat == "" && len(files) > 0 {
		stat = fmt.Sprintf("%d untracked/modified file(s)", len(files))
	}
	diff = runGitCmd(gctx, dir, "diff", "HEAD")
	if len(diff) > 12000 {
		diff = strings.ToValidUTF8(diff[:12000], "") + "\n…(diff truncated)"
	}
	return branch, stat, diff, files
}

// daemonPort is the port this computer's daemon was told to use, if any.
func daemonPort() string {
	_, port, _ := net.SplitHostPort(os.Getenv("AXON_ENV_LISTEN"))
	return port
}

func detectLiveURL(reply, dir string, probePorts bool) string {
	// 1. Check any explicit localhost/127.0.0.1 URL mentioned in the runner's reply.
	matches := localURLRe.FindAllStringSubmatch(reply, 4)
	for _, m := range matches {
		port := m[1]
		if port == "19336" || port == "19335" || port == daemonPort() {
			continue // skip Axon daemon & Chrome hub ports
		}
		full := strings.Replace(m[0], "0.0.0.0", "127.0.0.1", 1)
		if tcpAlive("127.0.0.1:" + port) {
			return full
		}
	}
	// 2. If workspace is a web app and probePorts is enabled, check common dev ports.
	if probePorts && dir != "" && looksLikeWebWorkspace(dir) {
		for _, port := range []string{"4322", "4321", "3000", "5173", "8080"} {
			if tcpAlive("127.0.0.1:" + port) {
				return "http://127.0.0.1:" + port + "/"
			}
		}
	}
	return ""
}

func looksLikeWebWorkspace(dir string) bool {
	for _, marker := range []string{"index.html", "dist/index.html", "public/index.html", "vite.config.ts", "vite.config.js", "next.config.js", "next.config.mjs"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(marker))); err == nil {
			return true
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		low := strings.ToLower(string(b))
		return strings.Contains(low, "vite") || strings.Contains(low, "next") || strings.Contains(low, "react") || strings.Contains(low, "astro") || strings.Contains(low, "serve")
	}
	return false
}

func findStaticHTMLEntry(dir string) string {
	for _, rel := range []string{"dist/index.html", "build/index.html", "out/index.html", "public/index.html", "index.html"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func tcpAlive(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 350*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func runGitCmd(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), " \r\n") // the left side is porcelain status columns
}

func cleanInlineMD(s string) string {
	r := strings.NewReplacer("**", "", "__", "", "`", "")
	return strings.TrimSpace(r.Replace(s))
}

func isGenericHeader(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "summary", "what i built", "changes", "overview", "result", "done", "status":
		return true
	}
	return false
}

func sanitizeID(s string) string {
	return strings.NewReplacer(":", "-", "/", "-", "\\", "-", " ", "-").Replace(s)
}

func clipClean(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= maxLen {
		return s
	}
	return strings.ToValidUTF8(s[:maxLen], "") + "…"
}

// NodeShotScreenshotter wraps Axon's embedded cross-platform shot.cjs script
// (works identically on Windows, macOS, and Linux via Chrome/Chromium/Edge CDP)
// to capture Desktop (1280x800) + Mobile (390x844) PNGs.
func NodeShotScreenshotter(shotScript []byte) Screenshotter {
	return func(ctx context.Context, targetURL, outDir string) ([]ShotResult, error) {
		if len(shotScript) == 0 {
			return nil, fmt.Errorf("shot.cjs script not provided")
		}
		if _, err := exec.LookPath("node"); err != nil {
			return nil, err
		}
		scriptPath := filepath.Join(os.TempDir(), "axon-proof-shot.cjs")
		if have, err := os.ReadFile(scriptPath); err != nil || !bytes.Equal(have, shotScript) {
			if werr := atomicfile.Write(scriptPath, shotScript, 0o644); werr != nil {
				return nil, werr
			}
		}
		cmd := proctree.Command(ctx, "node", scriptPath, targetURL, outDir, "1200", "desktop:1280x800", "phone:390x844:mobile")
		said, _ := cmd.CombinedOutput()

		var out []ShotResult
		for _, pair := range []struct{ file, label string }{
			{"desktop.png", "Desktop (1280×800)"},
			{"phone.png", "Mobile (390×844)"},
		} {
			p := filepath.Join(outDir, pair.file)
			if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
				out = append(out, ShotResult{Label: pair.label, PNGPath: p})
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no screenshots produced for %s: %s", targetURL, clipClean(strings.TrimSpace(string(said)), 300))
		}
		return out, nil
	}
}
