package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const bashOutputDescription = `bash_output(shell_id, until?, wait_seconds?) → new output`

func BashOutputTool(shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolBashOutput,
		Description: bashOutputDescription,
		Schema: obj("object", props{
			"shell_id":     strSchema("Background shell handle, e.g. bash_1."),
			"wait_seconds": intSchema("Default 20, up to 300. Returns early when the shell exits or until matches. 0 reads without waiting."),
			"until":        strSchema("Optional regex. Return as soon as new output matches it."),
			"tail_lines":   intSchema("Optional. Keep only the last N lines of the new delta."),
			"max_bytes":    intSchema("Optional. Cap returned bytes (tail kept). Default ~32 KiB."),
		}, []string{"shell_id"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				ShellID   string `json:"shell_id"`
				TailLines int    `json:"tail_lines"`
				MaxBytes  int    `json:"max_bytes"`
				Wait      *int   `json:"wait_seconds"`
				Until     string `json:"until"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			sh, ok := shells.get(p.ShellID)
			if !ok {
				return "", fmt.Errorf("unknown shell_id: %s", p.ShellID)
			}
			wait := 20
			if p.Wait != nil {
				wait = max(0, min(*p.Wait, 300))
			}
			var until *regexp.Regexp
			if p.Until != "" {
				re, err := regexp.Compile(p.Until)
				if err != nil {
					return "", fmt.Errorf("until is not a valid regex: %v", err)
				}
				until = re
			}
			matched := false
			if wait > 0 {
				matched = sh.waitFor(ctx, time.Duration(wait)*time.Second, until)
			}
			cap := p.MaxBytes
			if cap <= 0 {
				cap = lim.BashOutputMaxBytes
			}
			out, byteTrunc, err := sh.readNew(cap)
			if err != nil {
				return "", err
			}
			lineTrunc := 0
			if p.TailLines > 0 && out != "" {
				out, lineTrunc = tailN(out, p.TailLines)
			}
			var b strings.Builder
			status := sh.status()
			fmt.Fprintf(&b, "shell_id: %s\nstatus: %s\n", sh.ID, status)
			if byteTrunc {
				b.WriteString("[earlier delta bytes dropped at max_bytes — log offset still advanced]\n")
			}
			if lineTrunc > 0 {
				fmt.Fprintf(&b, "[%d earlier delta lines dropped at tail_lines]\n", lineTrunc)
			}
			if out == "" {
				b.WriteString("(no new output)\n")
			} else {
				b.WriteString("---\n")
				b.WriteString(out)
				if !strings.HasSuffix(out, "\n") {
					b.WriteString("\n")
				}
			}
			emptyPolls := 0
			if status == "running" && wait > 0 {
				emptyPolls = sh.recordPoll(out != "")
			}
			b.WriteString(bashOutputNext(sh, status, out, wait, matched, p.Until, emptyPolls))
			return b.String(), nil
		},
	}
}

// bashOutputNext tells the agent what to do when the wait ended without the
// shell finishing.
func bashOutputNext(sh *bgShell, status, out string, wait int, matched bool, until string, emptyPolls int) string {
	switch {
	case matched:
		return "next: output matched " + strconv.Quote(until) + "; the shell is still running.\n"
	case status != "running":
		if strings.HasSuffix(status, "(exit 0)") {
			return ""
		}
		return "next: it failed; read the lines above for the cause before rerunning.\n"
	case wait == 0:
		return ""
	}
	if out == "" && emptyPolls >= 2 {
		return fmt.Sprintf("next: STILL RUNNING with 0 new output across %d consecutive polls — if it is writing files to disk rather than stdout, stop busy-polling bash_output/ls and finish all independent deliverables/scripts first; if it is truly hung/blocked, call kill_shell(%s) and isolate a minimal repro.\n", emptyPolls, sh.ID)
	}
	n := "next: still running after " + strconv.Itoa(wait) + " s. " + portNote(out)
	if out == "" {
		n += "It printed nothing in that time; if it should have, it may be waiting on input, a lock or the network. "
	}
	if wait < 30 {
		n += "Do other independent work (write remaining files/scripts) while " + sh.ID + " runs instead of polling; call bash_output(" + sh.ID + ", wait_seconds=30) only when you need its output, "
	} else {
		n += "Do other independent work while " + sh.ID + " runs, or call bash_output(" + sh.ID + ") only when you need its output, "
	}
	return n + "or kill_shell(" + sh.ID + ") to stop it.\n"
}

const killShellDescription = `kill_shell(shell_id) → stopped`

func KillShellTool(shells *BackgroundShells, lim Limits) Tool {
	return Tool{
		Name:        toolKillShell,
		Description: killShellDescription,
		Schema: obj("object", props{
			"shell_id": strSchema("Background shell handle, e.g. bash_1."),
		}, []string{"shell_id"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				ShellID string `json:"shell_id"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			sh, ok := shells.get(p.ShellID)
			if !ok {
				return "", fmt.Errorf("unknown shell_id: %s", p.ShellID)
			}
			if err := sh.kill(lim.ExecKillGrace); err != nil {
				return "", err
			}
			return fmt.Sprintf("shell_id: %s\nstatus: %s\n", sh.ID, sh.status()), nil
		},
	}
}
