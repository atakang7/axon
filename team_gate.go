package axon

import (
	"strings"

	"github.com/atakang7/axon/v2/internal/session"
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
//   - the executor owns the task: it checks its own screenshots and fixes what
//     is plainly broken; brother is called for direction and the final YES
//     (ab3 2026-12-18: forcing a review after every screenshot cost 9 rounds,
//     some for a single number).

func isShotTool(name string) bool {
	for _, s := range []string{"screenshot", "view_image", "take_screenshot"} {
		if name == s || strings.HasSuffix(name, "__"+s) || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

func (a *Agent) hasBrother() bool {
	for _, t := range a.tools {
		if isBrotherTool(t.Name) {
			return true
		}
	}
	return false
}

// unreviewedShotPath returns the path of the latest clean screenshot in the
// current run that has not yet been sent to council or brother, or "".
func (a *Agent) unreviewedShotPath() string {
	if a.session == nil {
		return ""
	}
	runs := session.Runs(a.session)
	if len(runs) == 0 {
		return ""
	}
	uses := session.ToolUses(a.session)
	lastShot, forwarded := -1, false
	lastPath := ""
	for i := runs[len(runs)-1].Start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		switch {
		case (isBrotherTool(u.Name) || isCouncilTool(u.Name)) && !councilUnanswered(m):
			if lastShot >= 0 && sentImage(u.Args) {
				forwarded = true
			}
		case isShotTool(u.Name):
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
