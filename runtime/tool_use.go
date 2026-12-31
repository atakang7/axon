package axon

import (
	"encoding/json"
)

// ---------------------------------------------------------------------------
// Stale cache entries
// ---------------------------------------------------------------------------

type toolUse struct {
	name string
	args map[string]any
	raw  string
}

// toolUses maps each call's id to what it asked for; callers only read it.
// A call is parsed once: every request asks for the whole session several
// times.
func toolUses(s *Session) map[string]toolUse {
	s.usesMu.Lock()
	defer s.usesMu.Unlock()
	uses := make(map[string]toolUse, len(s.uses)+1)
	for _, m := range s.Messages {
		for _, tc := range m.ToolCalls {
			u, ok := s.uses[tc.ID]
			if !ok || u.raw != tc.Function.Arguments {
				u = toolUse{raw: tc.Function.Arguments}
				_ = json.Unmarshal([]byte(u.raw), &u.args)
			}
			u.name = tc.Function.Name
			uses[tc.ID] = u
		}
	}
	s.uses = uses
	return uses
}

func argString(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

// readPaths lists the files one read call covered.
func readPaths(u toolUse) []string {
	if p := argString(u.args, "path"); p != "" {
		return []string{p}
	}
	files, _ := u.args["files"].([]any)
	var out []string
	for _, f := range files {
		if obj, ok := f.(map[string]any); ok {
			if p := argString(obj, "path"); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// writePaths lists the files one write call changed: its path, and the path
// of each of its edits (an edit without one changes the call's path).
func writePaths(u toolUse) []string {
	top := argString(u.args, "path")
	edits, _ := u.args["edits"].([]any)
	if len(edits) == 0 {
		return []string{top}
	}
	var out []string
	seen := map[string]bool{}
	for _, e := range edits {
		p := top
		if obj, ok := e.(map[string]any); ok && argString(obj, "path") != "" {
			p = argString(obj, "path")
		}
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// repeatKey identifies a call whose newer repetition makes an older result
// redundant: the same single-file read with the same range, or the same
// command or search run again.
func repeatKey(u toolUse) string {
	switch u.name {
	case toolRead:
		if argString(u.args, "path") == "" {
			return ""
		}
		return "read\x00" + canonicalJSON(u.args)
	case toolExec:
		if b, _ := u.args["run_in_background"].(bool); b {
			return ""
		}
		return "exec\x00" + argString(u.args, "command") + "\x00" + argString(u.args, "dir")
	case toolSearch:
		return "search\x00" + canonicalJSON(u.args)
	}
	return ""
}

func canonicalJSON(v map[string]any) string {
	b, _ := json.Marshal(v) // map keys are sorted
	return string(b)
}
