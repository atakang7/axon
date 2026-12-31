package axon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/runtime/playbook"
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
// playbook.ReviewRounds rounds the turn ends anyway: BLOCKED while a judge still
// fails, DONE WITH NOTES when only taste remains.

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
func (a crew) frontierContext(includeReq, includeContract, includeFiles bool) string {
	if a.session == nil {
		return ""
	}
	var b strings.Builder
	if includeReq {
		for i := len(a.session.Messages) - 1; i >= 0; i-- {
			if a.session.Messages[i].Role == "user" && !harnessNote(a.session.Messages[i].Content) {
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
			cpath = playbook.Contract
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
func (a crew) routeBrother(name string, input json.RawMessage) json.RawMessage {
	// A new_chat job is self-contained: its prompt goes as written.
	if !isBrotherTool(name) || newChatCall(input) {
		return input
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	p, _ := args["prompt"].(string)
	if strings.HasPrefix(p, playbook.BrotherMark) || strings.HasPrefix(p, playbook.DriftMark) {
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
		args["prompt"] = playbook.BrotherReviewRole + p + a.frontierContext(true, true, true)
	} else if a.visualRun() || strings.TrimSpace(a.settings.Review.Contract) != "" || sentImage(args) {
		args["prompt"] = playbook.BrotherPlanRole + p + a.frontierContext(true, true, true)
	} else {
		args["prompt"] = playbook.BrotherCodeRole + p + a.frontierContext(true, false, true)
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
func (a crew) routeCouncil(name string, input json.RawMessage) json.RawMessage {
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
	args["judges"] = playbook.JudgeSites
	args["continue_thread"] = false
	if p, _ := args["prompt"].(string); !strings.HasPrefix(p, playbook.JudgeRole[:30]) {
		args["prompt"] = playbook.JudgeRole + p + a.frontierContext(true, true, true)
	}
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// driftCheck is the ideal amplifier: when due, the runtime itself asks the
// brother, in its one chat for the task and with the newest screenshots, to
// step back and name the one and only ideal the work must drive toward now.
// Its single sentence becomes the pinned ideal shown on every request until
// the next check replaces it. Returns the note to show the model ("" when
// not due or not reachable). lastAt is the write count at the previous check.
func (a crew) driftCheck(ctx context.Context, lastAt *int) string {
	brother := a.brotherTool()
	// Only work people look at drifts in taste; plain code has its tests, and
	// the question there only widens the task and holds brother's chat.
	if brother == "" || a.session == nil || !a.reviews().reviewState().changed {
		return ""
	}
	paths, n := a.reviews().runWrites()
	if n-*lastAt < cmp.Or(a.settings.Brother.DriftEvery, playbook.DriftEvery) {
		return ""
	}
	// If brother already gave feedback within the last 2 writes (e.g. just
	// reviewed a screenshot), skip redundant driftCheck and advance lastAt.
	if a.reviews().writesSinceBrother() <= 2 {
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
	artifacts := a.reviews().latestShots(2)
	prompt := playbook.DriftAsk + oneLine(ask, 1500) +
		"\n\nWhere we are: we've touched " + strings.Join(paths, ", ") + playbook.DriftShots +
		playbook.DriftQuestion
	raw, _ := json.Marshal(map[string]any{"prompt": prompt, "artifacts": artifacts})
	res := a.runTool(ctx, ownCall(fromIdealCheck, "ideal-check", brother, string(raw)))
	if councilUnanswered(res) {
		return ""
	}
	ideal := brotherSentence(res.Content)
	if ideal == "" {
		return ""
	}
	a.ideal = ideal
	return playbook.IdealSetNote + ideal + "]"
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
func (a crew) idealNote() string {
	if a.ideal == "" {
		return ""
	}
	return playbook.PinnedIdealNote + a.ideal + "]"
}
