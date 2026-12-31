package axon

import (
	"encoding/json"
	"fmt"
	"strings"
)

// staleResults maps message index to the stub that replaces a tool result
// whose content a newer message has made redundant. Only the result is
// replaced; its call stays, so call/result pairing is untouched.
//
//   - In closed runs, a result repeated later by the identical call.
//   - In closed runs, a read of a file that was written afterwards: the disk
//     holds the current text and the agent re-reads before editing.
//
// The open run is never touched: its requests share one growing prefix, and
// the provider bills a cached prefix at a fraction of the price. Stubbing an
// older result mid-run changed that prefix on every repeated command, so each
// request after it paid the whole context again. Budget pressure in the open
// run is the checkpoint's job, which rewrites once, not on every request.
// The tail, unresolved failures and parked blocks are left alone.
func staleResults(s *Session) map[int]string {
	uses := toolUses(s)
	failures := unresolvedToolFailures(s)
	openStart := len(s.Messages)
	if runs := sessionRuns(s); len(runs) > 0 {
		openStart = runs[len(runs)-1].start
	}
	stale := map[int]string{}
	newer := map[string]string{}   // repeatKey -> id of the newest result
	written := map[string]string{} // path -> id of the newest write after this point
	for i := len(s.Messages) - 1; i >= 0; i-- {
		m := s.Messages[i]
		if m.Role != "tool" {
			continue
		}
		u, ok := uses[m.ToolCallID]
		if !ok {
			continue
		}
		eligible := i < openStart && i < len(s.Messages)-tailKeep && m.ID != "" && !m.Parked && !failures[m.ID] && !m.ToolFailed
		if key := repeatKey(u); key != "" {
			if id, seen := newer[key]; seen {
				if eligible {
					stale[i] = fmt.Sprintf("[#%s superseded by #%s, the same %s run again]", m.ID, id, u.name)
					continue
				}
			} else if !m.ToolFailed && m.ID != "" {
				newer[key] = m.ID
			}
		}
		switch {
		case isWriteTool(u.name):
			if !m.ToolFailed {
				for _, p := range writePaths(u) {
					written[p] = m.ID
				}
			}
		case u.name == toolRead:
			if !eligible || i >= openStart {
				continue
			}
			paths := readPaths(u)
			var by []string
			for _, p := range paths {
				if id, ok := written[p]; ok {
					by = append(by, id)
				}
			}
			if len(paths) > 0 && len(by) == len(paths) {
				stale[i] = fmt.Sprintf("[#%s read %s; edited later (#%s), so the disk has the current text: read_file it again if you need it]",
					m.ID, strings.Join(paths, ", "), strings.Join(by, ", #"))
			}
		}
	}
	return stale
}

// stubWriteArgs drops the full file body from a write call in a closed run.
// The file on disk is the record; keeping its body in every later request is
// paying for the same bytes twice.
// stubCallArgs is a call whose result is cleared, shown without its bulk:
// a write's body, or the tail of a long command (a heredoc that wrote a
// script, say).
func stubCallArgs(tc ToolCall) ToolCall {
	if tc.Function.Name != toolExec || len(tc.Function.Arguments) < 600 {
		return stubWriteArgs(tc)
	}
	var args map[string]any
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return tc
	}
	if cmd := argString(args, "command"); len(cmd) > 400 {
		args["command"] = truncateRunes(cmd, 300) + fmt.Sprintf(" … [%d characters]", len([]rune(cmd)))
	}
	b, _ := json.Marshal(args)
	tc.Function.Arguments = string(b)
	return tc
}

func stubWriteArgs(tc ToolCall) ToolCall {
	if !isWriteTool(tc.Function.Name) || len(tc.Function.Arguments) < 600 {
		return tc
	}
	var args map[string]any
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return tc
	}
	if edits, ok := args["edits"].([]any); ok {
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				for _, key := range []string{"content", "old_str"} {
					if v := argString(m, key); len(v) > 200 {
						m[key] = fmt.Sprintf("[%d characters]", len([]rune(v)))
					}
				}
			}
		}
	}
	if _, ok := args["content"]; ok {
		content := argString(args, "content")
		args["content"] = fmt.Sprintf("[%d characters written to %s; the file on disk is the source of truth]", len([]rune(content)), argString(args, "path"))
	}
	for _, key := range []string{"old_str", "old_string", "new_string"} {
		if v := argString(args, key); len(v) > 200 {
			args[key] = fmt.Sprintf("[%d characters]", len([]rune(v)))
		}
	}
	// args came from Unmarshal, so it always marshals back
	b, _ := json.Marshal(args)
	tc.Function.Arguments = string(b)
	return tc
}
