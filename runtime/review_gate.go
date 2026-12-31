package axon

import (
	"context"
	"encoding/json"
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
func (s *Session) visualChange(contract string) (changed, reviewed bool) {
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

const reviewNote = "[runtime note: you changed what people see, and no reviewer has seen it since. You cannot see pixels: your own checks pass a black screen. Call the screenshot tool on it (real Chrome, desktop and phone; no debug hooks, no manual render calls), add viewports or wait_ms for every state that matters, and call council with those screenshots as artifacts. Ask what is broken or ugly and what a top studio would change; fix what they name and send new screenshots. Do not answer before council has seen the current version. Do not repeat your previous answer.]"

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

// reviewLimit is how many times a turn is sent back for review: twice when
// review is advice, until it happens (bounded) when review is required.
func (a *Agent) reviewLimit() int {
	if a.settings.Review.Required {
		return 8
	}
	return 2
}

// errUnreviewed ends a required-review run whose result no judge has seen.
var errUnreviewed = fmt.Errorf("axon: the result changed what people see and no judge has seen it; review.required is set, so this run is NOT done. Resume and send screenshots and the contract to council")

// errReviewerDown stops a turn whose required reviewer cannot be reached.
func errReviewerDown(why string) error {
	return fmt.Errorf("axon: reviewer unavailable (%s); review.required is set, so work stops here instead of going on unjudged. Start Chrome with the bridge extension connected, then resume", why)
}

var councilNone = regexp.MustCompile(`(?i)\b0/\d+ [^\n]*responded|not connected`)

// councilUnanswered reports a council result no reviewer contributed to.
// Budget caps and harness refusals are intentional local guards, not a down reviewer.
func councilUnanswered(m Msg) bool {
	if strings.HasPrefix(m.Content, "council budget reached") || strings.HasPrefix(m.Content, "refused:") {
		return false
	}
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

// Contract gate: the expectation is declared before the work, not found on
// the way. The contract file (review.contract) holds the goal, the quality
// bar, the tech stack, the screens and states, and acceptance checks a
// screenshot can prove. One brother (a single frontier chat that stays with
// the run) agrees to it before any other file is written; the judges check
// the end result against it.

// isBrotherTool matches the brother tool however its MCP server prefixes it.
func isBrotherTool(name string) bool {
	return name == "brother" || strings.HasSuffix(name, "__brother") || strings.HasSuffix(name, ".brother")
}

func sameFile(p, contract string) bool {
	return p != "" && strings.EqualFold(filepath.Base(p), filepath.Base(contract))
}

func sentFile(args map[string]any, contract string) bool {
	list, _ := args["artifacts"].([]any)
	for _, a := range list {
		if p, ok := a.(string); ok && sameFile(p, contract) {
			return true
		}
	}
	return false
}

// writtenPaths lists the files one write or edit call touches.
func writtenPaths(input json.RawMessage) []string {
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	top := argString(args, "path")
	var out []string
	if top != "" {
		out = append(out, top)
	}
	edits, _ := args["edits"].([]any)
	for _, e := range edits {
		if obj, ok := e.(map[string]any); ok {
			if p := argString(obj, "path"); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// attachContract hands the contract (the user's locked ideal) to every council
// and brother call, screenshot reviews included, so judges know what we are
// after and only push back when the work drifts from it. Without a configured
// review.contract, a CONTRACT.md on disk is used.
func (a *Agent) attachContract(name string, input json.RawMessage) json.RawMessage {
	if !isCouncilTool(name) && !isBrotherTool(name) {
		return input
	}
	if isBrotherTool(name) {
		input = a.attachLedger(input)
	}
	c := a.settings.Review.Contract
	configured := c != ""
	if !configured {
		c = "CONTRACT.md"
	}
	var args map[string]any
	if json.Unmarshal(input, &args) != nil || args == nil || sentFile(args, c) {
		return input
	}
	p := c
	if !filepath.IsAbs(p) && a.session != nil && a.session.Cwd != "" {
		p = filepath.Join(a.session.Cwd, p)
	}
	if (isBrotherTool(name) || !configured) && !fileExists(p) {
		return input
	}
	list, _ := args["artifacts"].([]any)
	args["artifacts"] = append(list, p)
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// attachLedger puts the run ledger at the top of a brother prompt.
func (a *Agent) attachLedger(input json.RawMessage) json.RawMessage {
	ledger := a.runLedger()
	var args map[string]any
	if ledger == "" || json.Unmarshal(input, &args) != nil || args == nil {
		return input
	}
	p, ok := args["prompt"].(string)
	if !ok {
		return input
	}
	args["prompt"] = ledger + p
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

// Team gate: the prompt says the agent executes while brother plans and
// council and brother review, but a small model drifts from prose (judge run
// 2026-12-03: it wrote a whole game before asking brother, then tuned it
// from its own look at screenshots). These two refusals make the rules
// structural when a brother tool exists:
//   - brother first: no page, style or other visual file is written in a run
//     until brother has been asked (taste is the user's). Plain code is not
//     gated: on clear tasks brother doubled the time and changed no outcome
//     (eval 2026-12-13: semver 32s -> 58s, tasks-api 97s -> 173s, both PASS);
//   - the executor owns the task: it checks its own screenshots and fixes what
//     is plainly broken; brother is called for direction and the final YES
//     (ab3 2026-12-18: forcing a review after every screenshot cost 9 rounds,
//     some for a single number).

// bashWrites catches shell commands that change files, so the gate cannot be
// walked around through bash.
var bashWrites = regexp.MustCompile(`\.write\(|write_text\(|writeFile(Sync)?\(|sed -i|cat\s*>|tee\s|>\s*["']?[\w./\\-]+\.(js|mjs|ts|tsx|jsx|html|css|py|go|json|svg)\b|Set-Content|Out-File`)

func isShotTool(name string) bool {
	for _, s := range []string{"screenshot", "view_image", "take_screenshot"} {
		if name == s || strings.HasSuffix(name, "__"+s) || strings.HasSuffix(name, "."+s) {
			return true
		}
	}
	return false
}

func (a *Agent) hasBrother() bool {
	for _, t := range a.tools {
		if isBrotherTool(t.Name) {
			return true
		}
	}
	return false
}

var visualInCommand = regexp.MustCompile(`(?i)\.(html?|css|scss|less|svg|tsx|jsx|vue|svelte|astro)\b`)

// unreviewedShotPath returns the path of the latest clean screenshot in the
// current run that has not yet been sent to council or brother, or "".
func (a *Agent) unreviewedShotPath() string {
	if a.session == nil {
		return ""
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return ""
	}
	uses := toolUses(a.session)
	lastShot, forwarded := -1, false
	lastPath := ""
	for i := runs[len(runs)-1].start + 1; i < len(a.session.Messages); i++ {
		m := a.session.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		switch {
		case (isBrotherTool(u.name) || isCouncilTool(u.name)) && !councilUnanswered(m):
			if lastShot >= 0 && sentImage(u.args) {
				forwarded = true
			}
		case isShotTool(u.name):
			if strings.Contains(m.Content, `"problems":`) && !strings.Contains(m.Content, `"problems":[]`) {
				continue
			}
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				p = strings.ReplaceAll(p, `\\`, `\`)
				if fileExists(p) {
					lastShot, forwarded, lastPath = i, false, p
					break
				}
			}
		}
	}
	if lastShot >= 0 && !forwarded {
		return lastPath
	}
	return ""
}
