package axon

import (
	"encoding/json"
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
func (a *Agent) consecutiveBashFailCount() int {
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
func (a *Agent) consecutiveBashProbeCount() int {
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
func (a *Agent) consecutiveBrokenShotCount() int {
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
