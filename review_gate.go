package axon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Review gate: a change people look at (a page, a game, a UI) is not done
// until a reviewer has seen it. The model cannot see pixels, so its own
// checks pass a black screen (eval web-3d-game, 2026-12-02: a game that never
// rendered a frame shipped with "0 console errors, 86 fps"). When a council
// tool is available, a turn that changed visual files ends only after
// screenshots taken after the last such change went to council, or after a
// note asking for that, at most twice per turn.

var visualExt = map[string]bool{
	".html": true, ".htm": true, ".css": true, ".svg": true, ".vue": true,
	".jsx": true, ".tsx": true, ".svelte": true,
}

var imageExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true}

// isCouncilTool matches the council tool however its MCP server prefixes it.
func isCouncilTool(name string) bool {
	return name == "council" || strings.HasSuffix(name, "__council") || strings.HasSuffix(name, ".council")
}

// visualChange reports whether the open run wrote a visual file (or a script
// next to an index.html) and whether council saw screenshots after that.
func (s *Session) visualChange() (changed, reviewed bool) {
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return false, false
	}
	r := runs[len(runs)-1]
	uses := toolUses(s)
	last := -1
	for i := r.start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(u.name) && isVisualPath(argString(u.args, "path")) {
			last = i
		}
	}
	if last < 0 {
		return false, false
	}
	for i := last + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isCouncilTool(u.name) && sentImage(u.args) {
			return true, true
		}
	}
	return true, false
}

func isVisualPath(p string) bool {
	if p == "" {
		return false
	}
	ext := strings.ToLower(filepath.Ext(p))
	if visualExt[ext] {
		return true
	}
	if ext == ".js" || ext == ".mjs" || ext == ".ts" {
		// a script of a page: an index.html sits in its folder or one above
		dir := filepath.Dir(p)
		for _, d := range []string{dir, filepath.Dir(dir)} {
			if fileExists(filepath.Join(d, "index.html")) {
				return true
			}
		}
	}
	return false
}

func sentImage(args map[string]any) bool {
	list, _ := args["artifacts"].([]any)
	for _, a := range list {
		if p, ok := a.(string); ok && imageExt[strings.ToLower(filepath.Ext(p))] {
			return true
		}
	}
	return false
}

const reviewNote = "[runtime note: you changed what people see, and no reviewer has seen it since. You cannot see pixels: your own checks pass a black screen. Serve it, open it in a real browser exactly as a user would (no debug hooks, no manual render calls), screenshot every state that matters, and call council with those screenshots as artifacts. Ask what is broken or ugly and what a top studio would change; fix what they name and send new screenshots. Do not answer before council has seen the current version. Do not repeat your previous answer.]"

func (a *Agent) hasCouncil() bool {
	for _, t := range a.tools {
		if isCouncilTool(t.Name) {
			return true
		}
	}
	return false
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// errReviewerDown stops a turn whose required reviewer cannot be reached.
func errReviewerDown(why string) error {
	return fmt.Errorf("axon: reviewer unavailable (%s); review.required is set, so work stops here instead of going on unjudged. Start Chrome with the bridge extension connected, then resume", why)
}

var councilNone = regexp.MustCompile(`(?i)\b0/\d+ [^\n]*responded|not connected`)

// councilUnanswered reports a council result no reviewer contributed to.
func councilUnanswered(m Msg) bool {
	return m.ToolFailed || councilNone.MatchString(m.Content)
}

// reviewerReady checks, when review is required, that a council tool exists
// and that the configured probe reaches it.
func (a *Agent) reviewerReady(ctx context.Context) error {
	r := a.settings.Review
	if !r.Required {
		return nil
	}
	if !a.hasCouncil() {
		return errReviewerDown("no council tool is configured")
	}
	if r.Probe == "" || !a.hasTool(r.Probe) {
		return nil
	}
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = "review-probe", r.Probe, "{}"
	if res := a.runTool(ctx, tc); councilUnanswered(res) {
		return errReviewerDown(r.Probe + ": " + oneLine(res.Content, 160))
	}
	return nil
}
