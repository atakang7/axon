package axon

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// isShellFileRead reports whether a bash call is just reading/searching files
// via sed -n / head / cat / grep -n instead of the built-in read_file/grep tools.
func isShellFileRead(input json.RawMessage) bool {
	var args map[string]any
	if json.Unmarshal(input, &args) != nil {
		return false
	}
	cmd := strings.TrimSpace(argString(args, "command"))
	if strings.Contains(cmd, "go test") || strings.Contains(cmd, "npm test") || strings.Contains(cmd, "pytest") {
		return false
	}
	return strings.Contains(cmd, "sed -n ") || shellFileSearch.MatchString(cmd)
}

// shellFileSearch spots grep/find/cat used as a first command on files, where
// the grep, glob and read_file tools are faster (a grep -r walks .git too).
var shellFileSearch = regexp.MustCompile(`(?:^|[;&|]\s*)(?:grep\s+(?:-\w+\s+)*-\w*[rRn]|find\s+\.|cat\s+[\w./-]+\s*$)`)

// consecutiveBashFailCount counts failing bash calls in the current run since
// the last passing bash call or council/brother consultation.
func (a crew) consecutiveBashFailCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == toolExec {
			if strings.Contains(m.Content, "exit_code: 0") {
				break
			}
			if strings.Contains(m.Content, "exit_code:") {
				n++
			}
		}
	}
	return n
}

// consecutiveBashProbeCount counts bash calls since the last write_file,
// screenshot, or council/brother consultation, catching infinite local
// micro-tuning tunnels even when each probe exits 0.
func (a crew) consecutiveBashProbeCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isWriteTool(m.ToolName) || m.ToolName == "screenshot" || isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == toolExec {
			n++
		}
	}
	return n
}

// consecutiveBrokenShotCount counts failing screenshot calls (non-empty problems)
// in the current run since the last clean screenshot or council/brother call.
func (a crew) consecutiveBrokenShotCount() int {
	if a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	n := 0
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if isCouncilTool(m.ToolName) || isBrotherTool(m.ToolName) {
			break
		}
		if m.ToolName == "screenshot" {
			if strings.Contains(m.Content, `"problems":[]`) {
				break
			}
			if strings.Contains(m.Content, `"problems":`) {
				n++
			}
		}
	}
	return n
}

// consecutiveEditFailCount counts consecutive failing syntax/build check writes
// in the current run (independent of brother/council, so solo agents can also
// attach a nudge to "edit failed twice").
func (a crew) consecutiveEditFailCount(out string) int {
	if !strings.Contains(out, "check: FAILED") || a.session == nil {
		return 0
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return 0
	}
	uses := toolUses(a.session)
	streak := 1
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if m.ToolName == toolDelegate || isBrotherTool(m.ToolName) {
			break
		}
		if !isWriteTool(m.ToolName) {
			continue
		}
		if testName.MatchString(filepath.Base(argString(uses[m.ToolCallID].args, "path"))) {
			continue
		}
		if !strings.Contains(m.Content, "check: FAILED") {
			break
		}
		streak++
	}
	return streak
}

// resultNudge notices which moment(s) just happened on a tool result and asks
// the agent's manifest-configured nudges what (if anything) to say. An agent
// without nudges gets nothing.
func (a crew) resultNudge(name string, input json.RawMessage, out string) string {
	if a.silent() {
		return ""
	}
	switch {
	case name == "screenshot":
		return a.screenshotNudge(out)
	case name == toolExec:
		return a.shellNudge(input, out)
	case isWriteTool(name) && name != toolDelegate:
		var note string
		if a.writeFailDue(out) {
			note += a.sayForResult(MomentEditFailedTwiceWithBrother, nil)
		}
		if a.consecutiveEditFailCount(out) >= 2 {
			note += a.sayForResult(MomentEditFailedTwice, nil)
		}
		note += onNewLine(a.sayAt(MomentEvent{Moment: MomentAfterFileWrite, Args: input}, nil))
		return note
	case isCouncilTool(name) || isBrotherTool(name):
		return a.reviewNudge(name, out)
	}
	return ""
}

func (a crew) screenshotNudge(out string) string {
	hasReview := a.hasBrother() || a.hasCouncil()
	switch {
	case strings.Contains(out, `"problems":[]`):
		var note string
		if hasReview {
			note += a.sayForResult(MomentCleanScreenshotWithReview, nil)
		}
		note += a.sayForResult(MomentCleanScreenshot, nil)
		return note
	case a.hasCouncil() && a.consecutiveBrokenShotCount()+1 >= 2:
		return a.sayForResult(MomentScreenshotsBrokenTwice, nil)
	default:
		var note string
		if hasReview {
			note += a.sayForResult(MomentScreenshotBrokenWithReview, nil)
		}
		note += a.sayForResult(MomentScreenshotBroken, nil)
		return note
	}
}

func (a crew) shellNudge(input json.RawMessage, out string) string {
	if a.delegateDue(out) {
		if s := a.sayForResult(MomentEditsFailedCheckTwice, nil); s != "" {
			return s
		}
	}
	failed := strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
	if a.hasCouncil() && failed && a.consecutiveBashFailCount()+1 >= 3 && a.councilCount() < a.councilBudget() {
		if s := a.sayForResult(MomentCommandsFailedThree, nil); s != "" {
			return s
		}
	}
	if n := a.consecutiveBashProbeCount() + 1; (n >= 3 && !a.session.verification().wrote) || (n >= 5 && n%3 == 2) {
		vars := map[string]string{"count": fmtInt(n)}
		if a.hasCouncil() {
			if s := a.sayForResult(MomentShellProbingWithCouncil, vars); s != "" {
				return s
			}
		} else if a.hasBrother() {
			if s := a.sayForResult(MomentShellProbingWithBrother, vars); s != "" {
				return s
			}
		}
		if s := a.sayForResult(MomentShellProbing, vars); s != "" {
			return s
		}
	}
	if isShellFileRead(input) {
		var note string
		if a.hasBrother() || a.hasCouncil() {
			note += a.sayForResult(MomentShellUsedForReadingWithReview, nil)
		}
		return note + a.sayForResult(MomentShellUsedForReading, nil)
	}
	return ""
}

func (a crew) reviewNudge(name, out string) string {
	note := ""
	if isCouncilTool(name) {
		if n := a.councilCount() + 1; n >= 2 {
			note = a.sayForResult(MomentCouncilReviewedTwice, map[string]string{"count": fmtInt(n)})
		}
	}
	rejected := strings.Contains(out, "NOT YET")
	if isBrotherTool(name) && brotherStopRe.MatchString(out) && !rejected {
		if s := a.sayForResult(MomentBrotherSaidStop, nil); s != "" {
			return note + s
		}
		return note
	}
	if (rejected || strings.Contains(out, "FAIL")) &&
		a.hasTool(toolDelegate) && !a.watch.brotherDown() &&
		a.judgeCount(func(n string) bool { return n == toolDelegate }) < a.delegateBudget() {
		note += a.sayForResult(MomentReviewRejected, nil)
	}
	return note
}

// adviceAfter is what to add to a result: the next step it calls for, what was
// expected of it, and what a listening tool has to say.
func (a *Agent) adviceAfter(name string, input json.RawMessage, out string) string {
	return a.crew().resultNudge(name, input, out) + a.watch.liveNote() + a.sayFor(MomentAfterToolCall, nil)
}
