package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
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

const judgeRole = "Hey, could you take an honest look at this for me? Context: this was built by a small, fast executor model with raw coding speed but no taste or judgment — do NOT anchor to low quality or assume a bare-bones prototype is acceptable. If a reference image is attached alongside the render, compare them side-by-side and call out every proportion, alignment, material, or lighting mismatch. Keep your reply tight and fast (3 crisp sentences max, no essays): tell me straight what's broken, missing, visually defective, or far below the requested quality bar, and end with one line: PASS if it works and meets the bar, FAIL if it doesn't.\n\n"

const brotherPlanRole = "You are my brother and Art Director (the user on my best day) — you are the SOLE holder and predictor of the ideal. A small, fast executor with zero taste will adopt your mental model verbatim and cannot imagine the ideal on its own. Give crisp, converging orders in under 200 words (no fluff, no boilerplate code dumps): (1) concrete visual ideal & exact numeric silhouette/proportion ratios (in metre-scale world units ~0.1-2.0, never raw millimetres that clip near/far planes) + front/back/left/right spatial layout — if a reference image is attached, extract them directly from it; if NO reference image is attached, PREDICT the unmistakable real-world ideal yourself (exact proportions, hex palette, material roughness/metalness, hero camera angle, and high-contrast studio lighting rig so the executor never has to guess), (2) 3-5 concrete physical micro-details (edge catch-lights/chamfers, surface grain/weave/patina, internal glow/glass reflections, light interaction, secondary micro-motion) that make a stranger say 'this looks real' instead of '3D diagram', (3) top 3 quality-deduction traps that ruin this object if missed, (4) exact stack, files, and done-check. If a CONTRACT.md is attached and covers the real goal and bar, reply AGREED (plus up to 3 short bullet tweaks — only reply NOT YET if a major requirement is genuinely missing).\n\n"

const brotherCodeRole = "You are my brother, the stronger senior engineer. A small, fast executor is asking for engineering direction — give a crisp, high-signal answer in under 120 words (no fluff, no boilerplate): exact root cause or invariants, top edge cases/traps, and concrete fix steps.\n\n"

const brotherReviewRole = "You are my brother and Art Director (the user's taste and discernment bar). A small, fast executor built this screenshot. Do NOT anchor to low quality or settle for a sterile CG diagram. If a reference image is attached (or in our thread above), compare side-by-side and diagnose what specifically DEDUCTS from photographic truth — ranked highest-impact first (silhouette/proportions/left-right orientation -> material truth, grain & specular -> lighting, framing & grounded contact shadow -> micro-details). Reply NOT YET with the top 2-3 highest-leverage structural/material fixes with concrete numbers (under 110 words), OR reply YES once the silhouette, proportions, materials, lighting, and craft genuinely read as a real, crafted object (do not withhold YES over invisible micro-nits).\n\n"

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

// routeBrother injects the Two-Door framing into brother calls:
// - Turn 1 / planning (no files written yet, even if a reference image is attached): fast, high-signal quality-bar lock.
// - Visual review (image artifacts after files were written or a screenshot was captured): anti-anchoring taste judgment against the locked quality bar.
func (a *Agent) routeBrother(name string, input json.RawMessage) json.RawMessage {
	if !isBrotherTool(name) {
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
	hasBuilt := pendingShot != "" || (a.session != nil && a.session.verification().wrote)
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
		args["prompt"] = brotherReviewRole + p
	} else if a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != "" || sentImage(args) {
		args["prompt"] = brotherPlanRole + p
	} else {
		args["prompt"] = brotherCodeRole + p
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
		args["prompt"] = judgeRole + p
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
	judgeFail  = regexp.MustCompile(`\bFAIL(ED|S)?\b`)
	judgePassW = regexp.MustCompile(`(?i)\bpass(ed|es)?\b`)
	notYet     = regexp.MustCompile(`(?i)\bNOT YET\b|\bnot what I want\b`)
	tasteGood  = regexp.MustCompile(`\bYES\b|(?i:\bthis is what I want\b)|\bAPPROVED\b`)
)

func (s *Session) reviewState() reviewState {
	var st reviewState
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return st
	}
	r := runs[len(runs)-1]
	uses := toolUses(s)
	last := -1
	for i := r.start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(u.name) {
			for _, p := range writtenPaths(json.RawMessage(u.raw)) {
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
		if isShotTool(u.name) {
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				p = strings.ReplaceAll(p, `\\`, `\`)
				if fileExists(p) {
					st.freshShot = p
					break
				}
			}
		}
		if councilUnanswered(m) || !sentImage(u.args) {
			continue
		}
		switch {
		case isBrotherTool(u.name):
			st.tasted = true
			st.tasteSaid = m.Content
			st.tasteYes = tasteGood.MatchString(m.Content) && !notYet.MatchString(m.Content)
		case isCouncilTool(u.name):
			st.judged = true
			st.judgeSaid = m.Content
			st.judgePass = !judgeFail.MatchString(m.Content) && judgePassW.MatchString(m.Content)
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
		b.WriteString(" The judges said it does not work yet; fix exactly what they named:\n" + oneLine(st.judgeSaid, 1200) + "\nthen send new screenshots to council.")
	}
	if hasBrother {
		switch {
		case !st.tasted:
			b.WriteString(" Send the screenshots to brother and ask, like you would a friend, whether this is honestly what they want and what they would change (YES or NOT YET first).")
		case !st.tasteYes:
			b.WriteString(" Your brother (the user's taste) said it is not what the user wants yet:\n" + oneLine(st.tasteSaid, 1200) + "\nchange that, then show brother new screenshots.")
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
func (s *Session) latestShots(n int) []string {
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return nil
	}
	r := runs[len(runs)-1]
	var out []string
	for i := len(s.Messages) - 1; i > r.start && len(out) < n; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		for _, p := range shotPath.FindAllString(m.Content, -1) {
			p = strings.ReplaceAll(p, `\\`, `\`)
			if len(out) < n && fileExists(p) && !hasString(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// runWrites lists the paths the open run wrote, in order, and how many
// successful write calls it made.
func (s *Session) runWrites() ([]string, int) {
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return nil, 0
	}
	r := runs[len(runs)-1]
	uses := toolUses(s)
	var paths []string
	n := 0
	for i := r.start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(u.name) {
			n++
			for _, p := range writtenPaths(json.RawMessage(u.raw)) {
				if !hasString(paths, p) {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths, n
}

// writesSinceBrother returns how many successful file writes happened after
// the last answered brother call in the open run (or a large number if none).
func (s *Session) writesSinceBrother() int {
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return 1 << 20
	}
	uses := toolUses(s)
	writes := 0
	for i := len(s.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		if isBrotherTool(u.name) && !councilUnanswered(m) {
			return writes
		}
		if isWriteTool(u.name) {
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
	if brother == "" || a.session == nil || !a.session.reviewState().changed {
		return ""
	}
	paths, n := a.session.runWrites()
	if n-*lastAt < driftEvery {
		return ""
	}
	// If brother already gave feedback within the last 2 writes (e.g. just
	// reviewed a screenshot), skip redundant driftCheck and advance lastAt.
	if a.session.writesSinceBrother() <= 2 {
		*lastAt = n
		return ""
	}
	*lastAt = n
	runs := sessionRuns(a.session)
	ask := ""
	if len(runs) > 0 {
		ask = a.session.Messages[runs[len(runs)-1].start].Content
	}
	if len(paths) > 15 {
		paths = paths[len(paths)-15:]
	}
	artifacts := a.session.latestShots(2)
	prompt := "Hey, quick pause, this isn't a review. Here's what I asked for:\n" + oneLine(ask, 1500) +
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
	return oneLine(strings.Join(keep, " "), 600)
}

// idealNote is the pinned ideal, shown on every request of the run.
func (a *Agent) idealNote() string {
	if a.ideal == "" {
		return ""
	}
	return "[pinned ideal from your brother (the user); every change drives toward it, nothing else: " + a.ideal + "]"
}
