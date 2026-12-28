package session

import (
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
)

// Helpers shared by the context view, checkpoints and the goal contract.

// ContextTokens converts a size in bytes with the ratio the meter holds now.
// A soft policy unit: no safety margin, unlike the hard input budget.
func ContextTokens(n int) int {
	return int(float64(n) / model.Meter.BytesPerToken(""))
}

// callGist names what a tool call did, from its own arguments: "read
// auth/token.go 1-200", "exec go test ./... → exit 1".
func callGist(u ToolUse, m model.Msg) string {
	switch u.Name {
	case tools.Read:
		paths := ReadPaths(u)
		if len(paths) == 0 {
			return ""
		}
		g := "read " + strings.Join(paths, ", ")
		if off, ok := u.Args["offset"].(float64); ok && len(paths) == 1 {
			if lim, ok := u.Args["limit"].(float64); ok {
				g += fmt.Sprintf(" lines %d-%d", int(off)+1, int(off+lim))
			}
		}
		return letters.Short(g, 160)
	case tools.Search:
		return letters.Short("searched "+letters.Line(ArgString(u.Args, "pattern"), 80)+" in "+orDot(ArgString(u.Args, "path")), 160)
	case tools.Exec:
		g := "ran " + letters.Line(ArgString(u.Args, "command"), 100)
		if code := exitCode(m.Content); code != "" {
			g += " → exit " + code
		}
		return letters.Short(g, 160)
	}
	return ""
}

func orDot(p string) string {
	if p == "" {
		return "."
	}
	return p
}

// exitCode reads the "exit_code: N" line exec puts near the top of a result.
func exitCode(content string) string {
	for _, line := range strings.SplitN(content, "\n", 10) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "exit_code:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// UnresolvedToolFailures are failed results whose exact call has not
// succeeded since. An unrelated successful command is not resolution, so they
// stay in context until it is.
func UnresolvedToolFailures(s *Session) map[string]bool {
	signatures := map[string]string{}
	for _, m := range s.Messages {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				signatures[tc.ID] = tc.Function.Name + "\x00" + tc.Function.Arguments
			}
		}
	}
	succeeded := map[string]bool{}
	protected := map[string]bool{}
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := s.Messages[i]
		if m.Role != "tool" {
			continue
		}
		key := signatures[m.ToolCallID]
		failed := m.ToolFailed
		knownSuccess := !failed
		if m.ToolName == tools.Exec || m.ToolName == tools.BashOutput {
			knownSuccess = false
			for _, line := range strings.SplitN(m.Content, "\n", 10) {
				var code int
				if n, _ := fmt.Sscanf(strings.TrimSpace(line), "exit_code: %d", &code); n == 1 {
					failed = failed || code != 0
					knownSuccess = !failed
					break
				}
			}
		}
		if failed && m.ID != "" && (key == "" || !succeeded[key]) {
			protected[m.ID] = true
		}
		if knownSuccess && key != "" {
			succeeded[key] = true
		}
	}
	return protected
}
