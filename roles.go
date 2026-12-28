package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/session"
)

// Roles: who decides what. The goal is the user's satisfaction, reached as
// fast as possible; code that runs is good enough, a better model can
// refactor it later.
//
//   - Brother (ChatGPT, memory on) acts as the user. It knows the user's
//     taste better than any other model, so it agrees the contract, writes
//     the core logic and the tests, gives the taste verdict on what the user
//     would see, and is asked automatically, every few changes, whether the
//     work still heads where the user wants (drift check).
//   - Judges (Claude + Gemini, fresh chats, no memory) only judge whether the
//     result works: screenshots and outputs against the contract. A visible
//     break or a missing requirement blocks done; taste is not theirs.
//
// Done = judges PASS and brother says it is what the user wants. After
// reviewRounds rounds the turn ends anyway: BLOCKED while a judge still
// fails, DONE WITH NOTES when only taste remains.

// judgeSites are the correctness judges; the brother's model stays out of
// judging so taste and correctness never mix.
var judgeSites = []any{"claude", "gemini"}

const judgeRole = "You are a frontier Visual & Technical Judge reviewing work built by a small, fast generalist executor model (high coding speed, limited specialized visual/domain taste — do NOT anchor to low quality or accept a primitive blockout). Full project context (verbatim user request, CONTRACT.md, and current repo files) is appended below alongside the rendered image(s). If a reference image is attached alongside the render, compare them side-by-side. Give a sharp, actionable audit (5-8 concise bullets max, no filler): (1) what is broken, missing, or violates the user request / CONTRACT.md, (2) the highest-impact visual/material/framing/lighting deductions naming the exact file(s) and numeric fixes needed, and (3) whether the executor should delegate_file a full visual rebuild or apply targeted edits. End with one standalone line: PASS if it genuinely meets the quality bar, FAIL if it does not.\n\n"

const brotherPlanRole = "You are my brother, Lead Specialist, and Art Director (the user on my best day) — you hold the specialized domain mastery (3D modeling/shading, cinematography, camera choreography, lighting, visual design, complex engineering) and the ideal that the small, fast generalist executor lacks. Full context (verbatim user request and current repo files) is attached below. Give a crisp, high-leverage specialist blueprint (structured bullets, no fluff or boilerplate code dumps): (1) concrete visual & functional ideal with exact numeric silhouette/proportion ratios (in metre-scale world units ~0.1-2.0, never raw millimetres that clip near/far planes), spatial layout, hex palette, PBR roughness/metalness, hero camera angle, and high-contrast studio lighting rig — extracted from the reference image if attached, or PREDICTED by you from real-world mastery if no reference image is attached, (2) 3-5 concrete physical micro-details (edge catch-lights/chamfers, surface grain/weave/patina, internal depth/glass reflections, secondary motion) that make it feel real rather than a sterile 3D diagram, (3) explicit division of labor: name the exact 1-3 specialized module file(s) the executor MUST delegate to you via delegate_file (never draft solo) vs deterministic work (CLI setup, tests, TTS/Whisper, captions, metadata, wiring) the executor should run in parallel, (4) top 3 quality-deduction traps that ruin this deliverable if missed, and (5) exact done-check. If a CONTRACT.md is already attached and covers the real goal and bar, reply AGREED (plus up to 3 short bullet tweaks — only reply NOT YET if a major requirement is genuinely missing).\n\n"

const brotherCodeRole = "You are my brother, the stronger senior specialist engineer. A small, fast generalist executor is asking for engineering direction (full user request and repo file context attached below). Give a crisp, high-signal answer: exact root cause or invariants, which file(s) to delegate vs edit solo, top edge cases/traps, and concrete fix steps.\n\n"

const brotherReviewRole = "You are my brother, Lead Specialist, and Art Director (the user's taste and discernment bar). A small, fast generalist executor built this render (current repo files and CONTRACT.md context attached below). Do NOT anchor to low quality or settle for a sterile CG diagram. If a reference image is attached (or in our thread above), compare side-by-side and diagnose what specifically DEDUCTS from photographic/production truth — ranked highest-impact first (silhouette/proportions/orientation -> material truth, grain & specular -> lighting, framing & grounded contact shadow -> micro-details & HUD). Reply NOT YET with the top 3 highest-leverage fixes naming exact file(s), concrete numeric values, and explicitly state whether the executor should call delegate_file on a visual module or batch surgical edits; OR reply YES once the silhouette, proportions, materials, lighting, and craft genuinely read as a real, crafted production result (do not withhold YES over invisible micro-nits).\n\n"

// isGeneratedShotPath reports whether p looks like a rendered screenshot/frame
// rather than a user-supplied reference image.
func isGeneratedShotPath(p string) bool {
	norm := "/" + strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")), "/")
	return strings.Contains(norm, "axon-shots") ||
		strings.Contains(norm, "/build/") ||
		strings.Contains(norm, "/renders/") ||
		strings.Contains(norm, "/frames/") ||
		strings.Contains(norm, "/stills/") ||
		strings.Contains(norm, "/shots/") ||
		strings.Contains(norm, "thumb")
}

// ensureRealImageArtifact replaces missing/hallucinated image paths and ensures
// the pending unreviewed screenshot is attached alongside any reference image,
// so council/brother never waste a round replying "No image attached" or only
// seeing a user-supplied reference photo without the rendered screenshot.
func ensureRealImageArtifact(args map[string]any, pendingShot string) bool {
	if pendingShot == "" {
		return sentImage(args)
	}
	raw, _ := args["artifacts"].([]any)
	kept := make([]any, 0, len(raw)+1)
	hasShot := false
	pendingNorm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(pendingShot), "\\", "/"))
	for _, item := range raw {
		p, ok := item.(string)
		if !ok {
			kept = append(kept, item)
			continue
		}
		if isImagePath(p) {
			if fileExists(p) {
				pNorm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
				if pNorm == pendingNorm || isGeneratedShotPath(p) {
					hasShot = true
				}
				kept = append(kept, p)
			}
			// drop non-existent/hallucinated image paths
			continue
		}
		kept = append(kept, p)
	}
	if !hasShot {
		kept = append(kept, pendingShot)
		args["artifacts"] = kept
		return true
	}
	if len(kept) != len(raw) {
		args["artifacts"] = kept
	}
	return true
}

func isImagePath(p string) bool {
	low := strings.ToLower(strings.TrimSpace(p))
	return strings.HasSuffix(low, ".png") || strings.HasSuffix(low, ".jpg") || strings.HasSuffix(low, ".jpeg") || strings.HasSuffix(low, ".webp")
}

// frontierContext builds a compact, high-signal project context pack (verbatim
// user request, CONTRACT.md, and current repo file inventory) so frontier
// models (brother and stateless council judges) never review or plan blind.
func (a *Agent) frontierContext(includeReq, includeContract, includeFiles bool) string {
	if a.session == nil {
		return ""
	}
	var b strings.Builder
	if includeReq {
		for i := len(a.session.Messages) - 1; i >= 0; i-- {
			if a.session.Messages[i].Role == "user" && !session.HarnessNote(a.session.Messages[i].Content) {
				req := strings.TrimSpace(a.session.Messages[i].Content)
				if req != "" {
					if len(req) > 1800 {
						req = req[:1800] + "\n...[truncated]"
					}
					b.WriteString("\n\n---\n## Verbatim User Request\n")
					b.WriteString(req)
				}
				break
			}
		}
	}
	if includeContract && a.session.Cwd != "" {
		cpath := strings.TrimSpace(a.settings.Review.Contract)
		if cpath == "" {
			cpath = "CONTRACT.md"
		}
		abs := a.session.ResolvePath(cpath)
		if data, err := os.ReadFile(abs); err == nil {
			ct := strings.TrimSpace(string(data))
			if ct != "" {
				if len(ct) > 2400 {
					ct = ct[:2400] + "\n...[truncated]"
				}
				b.WriteString("\n\n---\n## Locked CONTRACT.md\n")
				b.WriteString(ct)
			}
		}
	}
	if includeFiles && a.session.Cwd != "" {
		entries, err := os.ReadDir(a.session.Cwd)
		if err == nil && len(entries) > 0 {
			var lines []string
			for _, e := range entries {
				name := e.Name()
				if strings.HasPrefix(name, ".") || name == "node_modules" || name == "__pycache__" {
					continue
				}
				if e.IsDir() {
					sub, _ := os.ReadDir(filepath.Join(a.session.Cwd, name))
					var kids []string
					for _, se := range sub {
						sn := se.Name()
						if strings.HasPrefix(sn, ".") || sn == "__pycache__" {
							continue
						}
						kids = append(kids, sn)
						if len(kids) >= 8 {
							kids = append(kids, "...")
							break
						}
					}
					lines = append(lines, fmt.Sprintf("- %s/ (%s)", name, strings.Join(kids, ", ")))
				} else if info, err := e.Info(); err == nil {
					lines = append(lines, fmt.Sprintf("- %s (%d B)", name, info.Size()))
				}
				if len(lines) >= 24 {
					break
				}
			}
			if len(lines) > 0 {
				b.WriteString("\n\n---\n## Current Repo Files\n")
				b.WriteString(strings.Join(lines, "\n"))
			}
		}
	}
	return b.String()
}

// routeBrother injects the Two-Door framing into brother calls:
// - Turn 1 / planning (no files written yet, even if a reference image is attached): fast, high-signal quality-bar lock.
// - Visual review (image artifacts after files were written or a screenshot was captured): anti-anchoring taste judgment against the locked quality bar.
func (a *Agent) routeBrother(name string, input json.RawMessage) json.RawMessage {
	// A new_chat job is self-contained: its prompt goes as written.
	if !isBrotherTool(name) || newChatCall(input) {
		return input
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	p, _ := args["prompt"].(string)
	if strings.HasPrefix(p, "You are my brother") || strings.HasPrefix(p, "Hey, quick pause") {
		return input
	}
	pendingShot := a.unreviewedShotPath()
	hasBuilt := pendingShot != "" || (a.session != nil && a.session.Verification().Wrote)
	if sentImage(args) && hasBuilt {
		ensureRealImageArtifact(args, pendingShot)
		// Brother runs in a persistent ChatGPT Web thread whose multi-file
		// uploader drops attachments when 2+ PNGs are sent at once. Always cap
		// generated shots to AT MOST ONE fresh desktop hero PNG (keeping an
		// unseen user-supplied reference image only on Round 1). Council (fresh
		// tabs) still receives every viewport screenshot.
		if raw, ok := args["artifacts"].([]any); ok && len(raw) > 1 {
			var hero any
			var unseenRef any
			sawImg := a.brotherSawImage()
			for _, item := range raw {
				ps, ok := item.(string)
				if !ok || !isImagePath(ps) {
					continue
				}
				if !isGeneratedShotPath(ps) {
					if !sawImg && unseenRef == nil {
						unseenRef = item
					}
					continue
				}
				if hero == nil || strings.Contains(strings.ToLower(ps), "desktop") {
					hero = item
				}
			}
			var capped []any
			if unseenRef != nil {
				capped = append(capped, unseenRef)
			}
			if hero != nil {
				capped = append(capped, hero)
			}
			if len(capped) > 0 {
				args["artifacts"] = capped
			}
		}
		args["prompt"] = brotherReviewRole + p + a.frontierContext(true, true, true)
	} else if a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != "" || sentImage(args) {
		args["prompt"] = brotherPlanRole + p + a.frontierContext(true, true, true)
	} else {
		args["prompt"] = brotherCodeRole + p + a.frontierContext(true, false, true)
	}
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// routeCouncil sends a council review that carries screenshots to the
// correctness judges only, with the judge role, in fresh chats. If a clean
// screenshot is pending review and the caller forgot to attach it (or passed a
// non-existent image path), attach the real saved PNG automatically.
func (a *Agent) routeCouncil(name string, input json.RawMessage) json.RawMessage {
	if !isCouncilTool(name) {
		return input
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	if !ensureRealImageArtifact(args, a.unreviewedShotPath()) {
		return input
	}
	args["judges"] = judgeSites
	args["continue_thread"] = false
	if p, _ := args["prompt"].(string); !strings.HasPrefix(p, judgeRole[:30]) {
		args["prompt"] = judgeRole + p + a.frontierContext(true, true, true)
	}
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// reviewState is what the reviewers said about the open run's last visual
// change.
type reviewState struct {
	changed   bool   // the run wrote something people see
	freshShot string // newest screenshot path taken after the last visual write
	judged    bool   // judges saw screenshots after the last such write
	judgePass bool   // and no judge said FAIL
	judgeSaid string
	tasted    bool // the brother saw screenshots after the last such write
	tasteYes  bool // and said this is what the user wants
	tasteSaid string
}

var (
	judgeFail = regexp.MustCompile(`\bFAIL(ED|S)?\b`)
	// "0 failed" and "no checks failed" are not failures.
	noFail     = regexp.MustCompile(`(?i)\b(0|no|none|zero|without)\s+((tests?|checks?|items?|criteria)\s+)?(FAIL(ED|S|URES?)?|REJECT(ED|IONS?)?)\b`)
	judgePassW = regexp.MustCompile(`(?i)\bpass(ed|es)?\b`)
	notYet     = regexp.MustCompile(`(?i)\bNOT YET\b|\bnot what I want\b`)
	tasteGood  = regexp.MustCompile(`\bYES\b|(?i:\bthis is what I want\b)|\bAPPROVED\b`)
)

// judgesPass says whether a council reply passes the work: it says pass and no
// check failed.
func judgesPass(said string) bool {
	return !judgeFail.MatchString(noFail.ReplaceAllString(said, "")) && judgePassW.MatchString(said)
}

func reviewOf(s *Session) reviewState {
	var st reviewState
	runs := session.Runs(s)
	if len(runs) == 0 {
		return st
	}
	r := runs[len(runs)-1]
	uses := session.ToolUses(s)
	last := -1
	for i := r.Start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && session.IsWriteTool(u.Name) {
			for _, p := range writtenPaths(json.RawMessage(u.Raw)) {
				if isVisualPath(p) {
					last = i
				}
			}
		}
	}
	if last < 0 {
		return st
	}
	st.changed = true
	for i := last + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		if isShotTool(u.Name) {
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				p = strings.ReplaceAll(p, `\\`, `\`)
				if fileExists(p) {
					st.freshShot = p
					break
				}
			}
		}
		if councilUnanswered(m) || !sentImage(u.Args) {
			continue
		}
		switch {
		case isBrotherTool(u.Name):
			st.tasted = true
			st.tasteSaid = m.Content
			st.tasteYes = tasteGood.MatchString(m.Content) && !notYet.MatchString(m.Content)
		case isCouncilTool(u.Name):
			st.judged = true
			st.judgeSaid = m.Content
			st.judgePass = judgesPass(m.Content)
		}
	}
	return st
}

// done reports whether the run's visual result passed both reviews.
func (st reviewState) done(hasBrother bool) bool {
	if !st.changed {
		return true
	}
	return st.judged && st.judgePass && (!hasBrother || (st.tasted && st.tasteYes))
}

// reviewRounds bounds how often a turn is sent back to satisfy the reviewers.
const reviewRounds = 3

// nextReviewNote is the runtime note for what is still missing.
func (st reviewState) nextReviewNote(contract string, hasBrother bool) string {
	var b strings.Builder
	needsFix := (st.judged && !st.judgePass) || (hasBrother && st.tasted && !st.tasteYes)
	if st.freshShot != "" && !needsFix {
		b.WriteString("[runtime note: NOT DONE YET — do NOT take another screenshot or reply to the user yet. A fresh screenshot already exists at " + st.freshShot + ".")
		if !st.judged {
			b.WriteString(" Call council RIGHT NOW with artifacts: [" + fmt.Sprintf("%q", st.freshShot) + "] (Claude and Gemini judge whether it works: PASS or FAIL).")
		}
		if hasBrother && !st.tasted {
			b.WriteString(" Call brother RIGHT NOW with artifacts: [" + fmt.Sprintf("%q", st.freshShot) + "] and ask whether this is honestly what they want (YES or NOT YET first).")
		}
		if contract != "" {
			b.WriteString(" Attach " + contract + " too.")
		}
		b.WriteString("]")
		return b.String()
	}
	b.WriteString("[runtime note: what people see changed and it is not done yet. Take fresh screenshots of every state that matters with the screenshot tool.")
	switch {
	case !st.judged:
		b.WriteString(" Send them to council (Claude and Gemini judge whether it works; they answer PASS or FAIL).")
	case !st.judgePass:
		b.WriteString(" The judges said it does not work yet; fix exactly what they named:\n" + letters.Line(st.judgeSaid, 1200) + "\nthen send new screenshots to council.")
	}
	if hasBrother {
		switch {
		case !st.tasted:
			b.WriteString(" Send the screenshots to brother and ask, like you would a friend, whether this is honestly what they want and what they would change (YES or NOT YET first).")
		case !st.tasteYes:
			b.WriteString(" Your brother (the user's taste) said it is not what the user wants yet:\n" + letters.Line(st.tasteSaid, 1200) + "\nchange that, then show brother new screenshots.")
		}
	}
	if contract != "" {
		b.WriteString(" Attach " + contract + " to both.")
	}
	b.WriteString(" Code quality does not matter; what the user sees does.]")
	return b.String()
}

// reviewOutcome labels a turn that ran out of review rounds.
func (st reviewState) reviewOutcome() string {
	if !st.judged || !st.judgePass {
		return "BLOCKED: the judges still find it broken after " + fmt.Sprint(reviewRounds) + " rounds"
	}
	return "DONE WITH NOTES: it works; your brother still has taste notes"
}

// Drift check: every driftEvery file writes in a run, the runtime itself asks
// the brother, with the latest screenshots, whether the work still heads
// where the user wants. The model does not choose whether to ask.

const driftEvery = 16

var shotPath = regexp.MustCompile(`(?i)(?:[A-Z]:[\\/]|/)[^\s"'<>|*?]+\.(?:png|jpe?g|webp)`)

// latestShots finds the newest screenshot paths the run produced or sent.
func latestShots(s *Session, n int) []string {
	runs := session.Runs(s)
	if len(runs) == 0 {
		return nil
	}
	r := runs[len(runs)-1]
	var out []string
	for i := len(s.Messages) - 1; i > r.Start && len(out) < n; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		for _, p := range shotPath.FindAllString(m.Content, -1) {
			p = strings.ReplaceAll(p, `\\`, `\`)
			if len(out) < n && fileExists(p) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// runWrites lists the paths the open run wrote, in order, and how many
// successful write calls it made.
func runWrites(s *Session) ([]string, int) {
	runs := session.Runs(s)
	if len(runs) == 0 {
		return nil, 0
	}
	r := runs[len(runs)-1]
	uses := session.ToolUses(s)
	var paths []string
	n := 0
	for i := r.Start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && session.IsWriteTool(u.Name) {
			n++
			for _, p := range writtenPaths(json.RawMessage(u.Raw)) {
				if !slices.Contains(paths, p) {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths, n
}

// writesSinceBrother returns how many successful file writes happened after
// the last answered brother call in the open run (or a large number if none).
func writesSinceBrother(s *Session) int {
	runs := session.Runs(s)
	if len(runs) == 0 {
		return 1 << 20
	}
	uses := session.ToolUses(s)
	writes := 0
	for i := len(s.Messages) - 1; i > runs[len(runs)-1].Start; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		if isBrotherTool(u.Name) && !councilUnanswered(m) {
			return writes
		}
		if session.IsWriteTool(u.Name) {
			writes++
		}
	}
	return 1 << 20
}

// driftCheck is the ideal amplifier: when due, the runtime itself asks the
// brother, in its one chat for the task and with the newest screenshots, to
// step back and name the one and only ideal the work must drive toward now.
// Its single sentence becomes the pinned ideal shown on every request until
// the next check replaces it. Returns the note to show the model ("" when
// not due or not reachable). lastAt is the write count at the previous check.
func (a *Agent) driftCheck(ctx context.Context, lastAt *int) string {
	brother := a.brotherTool()
	// Only work people look at drifts in taste; plain code has its tests, and
	// the question there only widens the task and holds brother's chat.
	if brother == "" || a.session == nil || !reviewOf(a.session).changed {
		return ""
	}
	paths, n := runWrites(a.session)
	if n-*lastAt < driftEvery {
		return ""
	}
	// If brother already gave feedback within the last 2 writes (e.g. just
	// reviewed a screenshot), skip redundant driftCheck and advance lastAt.
	if writesSinceBrother(a.session) <= 2 {
		*lastAt = n
		return ""
	}
	*lastAt = n
	runs := session.Runs(a.session)
	ask := ""
	if len(runs) > 0 {
		ask = a.session.Messages[runs[len(runs)-1].Start].Content
	}
	if len(paths) > 15 {
		paths = paths[len(paths)-15:]
	}
	artifacts := latestShots(a.session, 2)
	prompt := "Hey, quick pause, this isn't a review. Here's what I asked for:\n" + letters.Line(ask, 1500) +
		"\n\nWhere we are: we've touched " + strings.Join(paths, ", ") + ", and the newest screenshots are attached." +
		"\nTake a breath and think about it as me at my best. Forget what's already built and what's easy: what's the one thing this should be driving toward right now, the thing that would make it genuinely brilliant? Just give me that in one sentence."
	raw, _ := json.Marshal(map[string]any{"prompt": prompt, "artifacts": artifacts})
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = "ideal-check", brother, string(raw)
	res := a.runTool(ctx, tc)
	if councilUnanswered(res) {
		return ""
	}
	ideal := brotherSentence(res.Content)
	if ideal == "" {
		return ""
	}
	a.ideal = ideal
	return "[runtime note: your brother (the user) set the ideal to drive now. Drop whatever does not serve it and push every change toward it:\n" + ideal + "]"
}

// brotherSentence strips the council wrapper (headers, notes) from a brother
// reply and keeps its text on one line.
func brotherSentence(content string) string {
	var keep []string
	for _, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "*(") || strings.HasPrefix(t, "[") {
			continue
		}
		keep = append(keep, t)
	}
	return letters.Line(strings.Join(keep, " "), 600)
}

// idealNote is the pinned ideal, shown on every request of the run.
func (a *Agent) idealNote() string {
	if a.ideal == "" {
		return ""
	}
	return "[pinned ideal from your brother (the user); every change drives toward it, nothing else: " + a.ideal + "]"
}
