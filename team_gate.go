package axon

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Team gate: the prompt says the agent executes while brother plans and
// council and brother review, but a small model drifts from prose (judge run
// 2026-12-03: it wrote a whole game before asking brother, then tuned it
// from its own look at screenshots). These two refusals make the rules
// structural when a brother tool exists:
//   - brother first: no page, style or other visual file is written in a run
//     until brother has been asked (taste is the user's). Plain code is not
//     gated: on clear tasks brother doubled the time and changed no outcome
//     (eval 2026-12-13: semver 32s -> 58s, tasks-api 97s -> 173s, both PASS);
//   - no self-review: after a screenshot, no file is written until council or
//     brother has been called with what was seen. Looking at an image counts
//     only once the run has made something visual: before that it is a photo
//     the user asked for, not the agent's own work.

// bashWrites catches shell commands that change files, so the gate cannot be
// walked around through bash.
var bashWrites = regexp.MustCompile(`\.write\(|write_text\(|writeFile(Sync)?\(|sed -i|cat\s*>|tee\s|>\s*["']?[\w./\\-]+\.(js|mjs|ts|tsx|jsx|html|css|py|go|json|svg)\b|Set-Content|Out-File`)

func isShotTool(name string) bool {
	for _, s := range []string{"screenshot", "view_image", "take_screenshot"} {
		if name == s || strings.HasSuffix(name, "__"+s) || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

func isViewImage(name string) bool {
	return name == "view_image" || strings.HasSuffix(name, "__view_image") || strings.HasSuffix(name, ".view_image")
}

func (a *Agent) hasBrother() bool {
	for _, t := range a.tools {
		if isBrotherTool(t.Name) {
			return true
		}
	}
	return false
}

// changesFiles reports whether a call writes files.
func changesFiles(name string, input json.RawMessage) bool {
	if isWriteTool(name) {
		return true
	}
	if name != "bash" {
		return false
	}
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	return bashWrites.MatchString(argString(args, "command"))
}

var visualInCommand = regexp.MustCompile(`(?i)\.(html?|css|scss|less|svg|tsx|jsx|vue|svelte|astro)\b`)

// changesVisual reports whether a file change touches what the user will see.
func changesVisual(name string, input json.RawMessage) bool {
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	if name == "bash" {
		return visualInCommand.MatchString(argString(args, "command"))
	}
	return isVisualPath(argString(args, "path"))
}

// teamBlock refuses a file change that skips brother or reviews by itself,
// and in mentor mode refuses peeking at captured screenshots via view_image.
func (a *Agent) teamBlock(name string, input json.RawMessage) string {
	if a.session == nil || !a.hasBrother() {
		return ""
	}
	if name == "view_image" {
		var args map[string]any
		_ = json.Unmarshal(input, &args)
		p := "/" + strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(argString(args, "path"), "\\", "/")), "/")
		isGeneratedRender := strings.Contains(p, "axon-shots") ||
			(a.session.verification().wrote &&
				(strings.Contains(p, "/build/") || strings.Contains(p, "/renders/") || strings.Contains(p, "/frames/") || strings.Contains(p, "/stills/") || strings.Contains(p, "/shots/") || strings.Contains(p, "thumb")))
		if isGeneratedRender {
			if a.watch.brotherDown() {
				return `no self-review: do not self-review rendered frames in mentor mode and brother is currently unavailable — do NOT loop on view_image; finish assembling and verifying the remaining deliverables now.`
			}
			return `no self-review: do not inspect your own rendered screenshots/frames/thumbnails with view_image in mentor mode. Pass the saved PNG path directly in artifacts to council (PASS/FAIL) and brother (YES/NOT YET).`
		}
		// Even for user-supplied reference images, prevent re-viewing the same
		// image or spiraling into repeated crop/view loops while brother already
		// sees the full-resolution image.
		runs := sessionRuns(a.session)
		if len(runs) > 0 {
			uses := toolUses(a.session)
			views := 0
			for _, m := range a.session.Messages[runs[len(runs)-1].start+1:] {
				if m.Role != "tool" || m.ToolFailed || m.ToolName != "view_image" {
					continue
				}
				views++
				prev := "/" + strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(argString(uses[m.ToolCallID].args, "path"), "\\", "/")), "/")
				if prev == p {
					return `already viewed: this image is already in your context; do not re-view or crop it repeatedly — attach it in artifacts to brother for fine visual specs and proceed with implementation.`
				}
			}
			if views >= 2 {
				return `view_image budget reached (2 input images in mentor mode): do not crop or inspect images repeatedly — brother sees the full-resolution reference image; proceed with writing code.`
			}
		}
		return ""
	}
	if a.watch.brotherDown() {
		return ""
	}
	if !changesFiles(name, input) {
		return ""
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return ""
	}
	uses := toolUses(a.session)
	asked, made, lastShot, forwarded := false, false, -1, false
	lastShotPath := ""
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		switch {
		case isBrotherTool(u.name) && !councilUnanswered(m):
			asked = true
			if lastShot < 0 || sentImage(u.args) {
				forwarded = true
			}
		case isCouncilTool(u.name) && !councilUnanswered(m):
			if lastShot < 0 || sentImage(u.args) {
				forwarded = true
			}
		case isShotTool(u.name):
			// A screenshot that reports console/exception/HTTP problems is a
			// runtime crash, not a clean render to review — let the model fix
			// the crash before forwarding a clean screenshot to council/brother.
			if strings.Contains(m.Content, `"problems":`) && !strings.Contains(m.Content, `"problems":[]`) {
				continue
			}
			vp := strings.ToLower(strings.ReplaceAll(argString(u.args, "path"), "\\", "/"))
			if idx := strings.LastIndex(vp, "/"); idx >= 0 {
				vp = vp[idx+1:]
			}
			if isViewImage(u.name) && (!made || strings.Contains(vp, "ref") || strings.Contains(vp, "mockup") || strings.Contains(vp, "target") || strings.Contains(vp, "ideal")) {
				continue
			}
			lastShot, forwarded = i, false
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				lastShotPath = strings.ReplaceAll(p, `\\`, `\`)
				break
			}
		case changesFiles(u.name, json.RawMessage(u.raw)) && changesVisual(u.name, json.RawMessage(u.raw)):
			made = true
		}
	}
	if !asked && changesVisual(name, input) {
		return "brother first: no file may be written before brother locks the quality bar and architecture. Call brother with the user's words verbatim to lock the quality bar, tech stack, module architecture, key traps, and done-check. Then execute fast and cleanly."
	}
	if lastShot >= 0 && !forwarded {
		hint := "Send the screenshots as artifacts"
		if lastShotPath != "" {
			hint = `Call council or brother RIGHT NOW with artifacts: ["` + lastShotPath + `"]`
		}
		return "no self-review: you took a screenshot and are about to change files on your own reading of it. Judging the result is never yours. " + hint + " (council: does it work PASS/FAIL; brother: is it what I want YES/NOT YET), then change ONLY what they name."
	}
	return ""
}

// unreviewedShotPath returns the path of the latest clean screenshot in the
// current run that has not yet been sent to council or brother, or "".
func (a *Agent) unreviewedShotPath() string {
	if a.session == nil {
		return ""
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return ""
	}
	uses := toolUses(a.session)
	lastShot, forwarded := -1, false
	lastPath := ""
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		switch {
		case (isBrotherTool(u.name) || isCouncilTool(u.name)) && !councilUnanswered(m):
			if lastShot >= 0 && sentImage(u.args) {
				forwarded = true
			}
		case isShotTool(u.name):
			if strings.Contains(m.Content, `"problems":`) && !strings.Contains(m.Content, `"problems":[]`) {
				continue
			}
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				p = strings.ReplaceAll(p, `\\`, `\`)
				if fileExists(p) {
					lastShot, forwarded, lastPath = i, false, p
					break
				}
			}
		}
	}
	if lastShot >= 0 && !forwarded {
		return lastPath
	}
	return ""
}
