package axon

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/atakang7/axon/v2/runtime/playbook"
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

// resultNudge is the runtime's advice on a result: which judge or tool fits
// now that this one has come back. Solo runs get none; the model decides.
func (a crew) resultNudge(name string, input json.RawMessage, out string) string {
	if !a.hasBrother() && !a.hasCouncil() {
		return ""
	}
	switch {
	case name == "screenshot":
		return a.screenshotNudge(out)
	case name == toolExec:
		return a.shellNudge(input, out)
	case isWriteTool(name) && name != toolDelegate:
		if a.writeFailDue(out) {
			return playbook.EditsFailing
		}
	case isCouncilTool(name) || isBrotherTool(name):
		return a.reviewNudge(name, out)
	}
	return ""
}

func (a crew) screenshotNudge(out string) string {
	switch {
	case strings.Contains(out, `"problems":[]`):
		return playbook.CleanShot
	case a.hasCouncil() && a.consecutiveBrokenShotCount()+1 >= 2:
		return playbook.ShotsBroken
	default:
		return playbook.ShotBroken
	}
}

func (a crew) shellNudge(input json.RawMessage, out string) string {
	if a.delegateDue(out) {
		return playbook.DelegateNow
	}
	failed := strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
	if a.hasCouncil() && failed && a.consecutiveBashFailCount()+1 >= 3 && a.councilCount() < a.councilBudget() {
		return playbook.CommandsFailing
	}
	if n := a.consecutiveBashProbeCount() + 1; (n >= 3 && !a.session.verification().wrote) || (n >= 5 && n%3 == 2) {
		if a.hasCouncil() {
			return fmt.Sprintf(playbook.ProbingAskCouncil, n)
		}
		return fmt.Sprintf(playbook.Probing, n)
	}
	if isShellFileRead(input) {
		return playbook.ReadToolTip
	}
	return ""
}

func (a crew) reviewNudge(name, out string) string {
	note := ""
	if isCouncilTool(name) {
		if n := a.councilCount() + 1; n >= 2 {
			note = fmt.Sprintf(playbook.BatchFixes, n)
		}
	}
	rejected := strings.Contains(out, "NOT YET")
	if isBrotherTool(name) && brotherStopRe.MatchString(out) && !rejected {
		return note + "\n[runtime: " + playbook.BrotherStop + "]"
	}
	if (rejected || strings.Contains(out, "FAIL")) &&
		a.hasTool(toolDelegate) && !a.watch.brotherDown() &&
		a.judgeCount(func(n string) bool { return n == toolDelegate }) < playbook.DelegateBudget {
		note += playbook.QualityNudge
	}
	return note
}
