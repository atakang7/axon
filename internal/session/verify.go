package session

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/tools"
)

var (
	bgMovedShellRE  = regexp.MustCompile(`still running as (bash_\d+)`)
	bgShellIDLineRE = regexp.MustCompile(`(?m)^shell_id:\s*(bash_\d+)`)
	bgExitStatusRE  = regexp.MustCompile(`(?m)^status:\s*[a-zA-Z ]+\(exit\s+(-?\d+)\)`)
)

func bgCheckShellID(content string) string {
	if m := bgMovedShellRE.FindStringSubmatch(content); m != nil {
		return m[1]
	}
	if strings.Contains(content, "status: running") {
		if m := bgShellIDLineRE.FindStringSubmatch(content); m != nil {
			return m[1]
		}
	}
	return ""
}

func bgOutputExitCode(content string) (int, bool) {
	m := bgExitStatusRE.FindStringSubmatch(content)
	if m == nil {
		return -1, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return -1, false
	}
	return n, true
}

// Verification is the one behaviour the loop itself enforces: a turn that
// changed files ends only after something checked them, or after one note
// asking for that. It is computed from the log, never taken from the
// model's word, and replaces the goal tool's criteria ceremony, which cost
// up to half the requests of a task (eval, 2026-10-28). See BEHAVIORS.md.

// trivialCommands only look; running them after a change checks nothing.
var trivialCommands = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "grep": true, "rg": true, "find": true,
	"echo": true, "printf": true, "pwd": true, "wc": true, "which": true, "type": true, "tree": true,
	"stat": true, "file": true, "du": true, "cd": true, "sed": true, "awk": true, "sort": true,
	"diff": true, "true": true, "sleep": true, "date": true, "env": true, "export": true,
	"rm": true, "rmdir": true, "mkdir": true, "mv": true, "cp": true, "touch": true, "kill": true,
}

// IsCheckCommand reports whether command does more than look: it builds,
// tests or runs something.
func IsCheckCommand(command string) bool {
	for _, seg := range strings.FieldsFunc(command, func(r rune) bool { return r == '&' || r == ';' || r == '|' || r == '\n' }) {
		f := strings.Fields(seg)
		if len(f) == 0 {
			continue
		}
		name := f[0]
		if name == "git" {
			continue
		}
		if !trivialCommands[name] {
			return true
		}
	}
	return false
}

type verification struct {
	Wrote    bool   // the open run changed files
	State    string // "verified", "failed" or "unverified"
	evidence string // block id of the deciding check
	command  string
}

// verification looks at the open run: its last file change and the last
// check that ran after it.
func (s *Session) Verification() verification {
	runs := Runs(s)
	if len(runs) == 0 {
		return verification{}
	}
	r := runs[len(runs)-1]
	uses := ToolUses(s)
	last := -1
	for i := r.Start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		if m.Role == "tool" && !m.ToolFailed && IsWriteTool(uses[m.ToolCallID].Name) {
			last = i
		}
	}
	if last < 0 {
		return verification{}
	}
	v := verification{Wrote: true, State: "unverified"}
	bgChecks := map[string]string{}
	for i := last + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role != "tool" {
			continue
		}
		if u.Name == "screenshot" {
			v.evidence, v.command = m.ID, "screenshot "+ArgString(u.Args, "target")
			if !m.ToolFailed && strings.Contains(m.Content, `"problems":[]`) {
				v.State = "verified"
			} else {
				v.State = "failed"
			}
			continue
		}
		if u.Name == tools.BashOutput {
			sid := ArgString(u.Args, "shell_id")
			if sid == "" {
				if sm := bgShellIDLineRE.FindStringSubmatch(m.Content); sm != nil {
					sid = sm[1]
				}
			}
			if cmd, ok := bgChecks[sid]; ok {
				if code, exited := bgOutputExitCode(m.Content); exited {
					v.evidence, v.command = m.ID, cmd
					if !m.ToolFailed && code == 0 {
						v.State = "verified"
					} else {
						v.State = "failed"
					}
					delete(bgChecks, sid)
				}
			}
			continue
		}
		if u.Name == tools.KillShell {
			sid := ArgString(u.Args, "shell_id")
			if cmd, ok := bgChecks[sid]; ok {
				v.evidence, v.command = m.ID, cmd
				v.State = "failed"
				delete(bgChecks, sid)
			}
			continue
		}
		// A refused command never ran, so it says nothing about the change.
		if u.Name != tools.Exec || strings.HasPrefix(StripBlockID(m.Content), "refused:") {
			continue
		}
		cmd := ArgString(u.Args, "command")
		if !IsCheckCommand(cmd) {
			continue
		}
		// A check moved to (or started in) the background is still running, not failed.
		if !m.ToolFailed && ExecExitCode(m.Content) == -1 {
			if sid := bgCheckShellID(m.Content); sid != "" {
				bgChecks[sid] = cmd
				continue
			}
		}
		v.evidence, v.command = m.ID, cmd
		if !m.ToolFailed && ExecExitCode(m.Content) == 0 {
			v.State = "verified"
		} else {
			v.State = "failed"
		}
	}
	return v
}

// verifyNote is the note for a turn about to end with its change unchecked,
// or "" when there is nothing to say.
func (v verification) Note() string {
	switch {
	case !v.Wrote || v.State == "verified":
		return ""
	case v.State == "failed":
		return fmt.Sprintf("[runtime note: the last check after your change failed (#%s, `%s`). still failing.]", v.evidence, letters.Line(v.command, 120))
	default:
		return "[runtime note: files changed since the last check ran.]"
	}
}

// stateBlock is sent at the end of every request: the plan and whether the
// current change is checked. Empty when there is neither.
func (s *Session) StateBlock() string {
	var parts []string
	if len(s.Todos) > 0 {
		parts = append(parts, "[plan]\n"+s.todoLines())
	}
	if v := s.Verification(); v.Wrote {
		line := "[change] files changed in this request; "
		switch v.State {
		case "verified":
			line += fmt.Sprintf("checked after the last change by `%s` (#%s): passed", letters.Line(v.command, 80), v.evidence)
		case "failed":
			line += fmt.Sprintf("the last check `%s` (#%s) failed", letters.Line(v.command, 80), v.evidence)
		default:
			line += "not checked since the last change"
		}
		parts = append(parts, line)
	}
	return strings.Join(parts, "\n")
}
