package axon

import (
	"encoding/json"
	"fmt"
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

// resultNudge is the runtime's advice on a result: which judge or tool fits
// now that this one has come back. Solo runs get none; the model decides.
func (a *Agent) resultNudge(name string, input json.RawMessage, out string) string {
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
			return "\n[runtime note: 2 consecutive edits failed syntax/build checks. Stop piecemeal guessing — either fix all mismatched symbols in one clean edit after reading the exact error, or call delegate_file (single file) / brother (multi-file) with the exact error.]"
		}
	case isCouncilTool(name) || isBrotherTool(name):
		return a.reviewNudge(name, out)
	}
	return ""
}

func (a *Agent) screenshotNudge(out string) string {
	switch {
	case strings.Contains(out, `"problems":[]`):
		return "\n[runtime note: screenshot saved with 0 runtime problems. Check it yourself first: did the fixes you were given land, and is anything plainly broken (blank or loading canvas, overlap, cut-off text, wrong framing)? Fix those yourself. Call brother (and council) with this PNG only when you believe it meets CONTRACT.md, or when you are stuck on a taste or direction call.]"
	case a.hasCouncil() && a.consecutiveBrokenShotCount()+1 >= 2:
		return "\n[runtime note: 2+ consecutive screenshots reported runtime/WebGL errors without consulting council. Stop probing via headless Chrome — call council RIGHT NOW with the exact error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
	default:
		return "\n[runtime note: screenshot reported runtime/console problems — fix those errors first, then take a clean screenshot to send to council and brother.]"
	}
}

func (a *Agent) shellNudge(input json.RawMessage, out string) string {
	if a.delegateDue(out) {
		return "\n[runtime note: your own edits have failed the check twice, so this logic is past your limit. Call delegate_file now for the file that holds it (or brother if the bug spans multiple files), with this failing output in notes. Do not try a third fix first.]"
	}
	failed := strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
	if a.hasCouncil() && failed && a.consecutiveBashFailCount()+1 >= 3 && a.councilCount() < a.councilBudget() {
		return "\n[runtime note: 3 consecutive test/command failures without consulting council. Stop guessing locally — call council RIGHT NOW with the exact failing error and the relevant source file in artifacts so frontier reasoners diagnose the root cause immediately.]"
	}
	if n := a.consecutiveBashProbeCount() + 1; (n >= 3 && !a.session.verification().wrote) || (n >= 5 && n%3 == 2) {
		if a.hasCouncil() {
			return fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot/council/brother). Stop probing — ask council for the exact fix if stuck, or call brother for research/spec and write the real deliverables now.]", n)
		}
		return fmt.Sprintf("\n[runtime note: %d shell probes without advancing deliverables (no write_file/screenshot). Stop probing and build/verify the remaining deliverables now.]", n)
	}
	if isShellFileRead(input) {
		return "\n[tip: use read_file(path, offset, limit) or grep/glob instead of bash for reading/searching files — instant and parallel, no cd needed.]"
	}
	return ""
}

func (a *Agent) reviewNudge(name, out string) string {
	note := ""
	if isCouncilTool(name) {
		if n := a.councilCount() + 1; n >= 2 {
			note = fmt.Sprintf("\n[runtime note: council review #%d — batch ALL remaining high-impact fixes into ONE final edit round, take ONE verification screenshot, get final sign-off, and finish cleanly.]", n)
		}
	}
	rejected := strings.Contains(out, "NOT YET")
	if isBrotherTool(name) && brotherStopRe.MatchString(out) && !rejected {
		return note + "\n[runtime: " + brotherStopNote + "]"
	}
	if (rejected || strings.Contains(out, "FAIL")) &&
		a.hasTool(toolDelegate) && !a.watch.brotherDown() &&
		a.judgeCount(func(n string) bool { return n == toolDelegate }) < delegateBudget {
		note += "\n[quality nudge: if the 3D geometry is already built and this rejection is CSS/HUD overlap, camera angle/framing, lighting/shadows, tabletop texture, or material roughness/color -> fix ALL of them in ONE batched edit reply (~10s) and re-screenshot (do NOT rewrite a >300-line file whole via delegate_file or it may time out); ONLY call delegate_file if the rejection cites fundamentally broken or missing 3D geometry.]"
	}
	return note
}
