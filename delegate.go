package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// delegate_file: brother writes a hard file whole and the runtime saves it.
// The model only names the file, so it spends about a hundred tokens on code
// it could not have written. Measured 2026-12-13 with the eval suite's hidden
// tests: cron scheduler 0/7 in 281 s alone, 7/7 in 75 s from brother;
// punycode 117 s alone, 43 s from brother, both 7/7.

const (
	toolDelegate    = "delegate_file"
	delegateTimeout = 150 * time.Second
	delegateBudget  = 4         // answers per run
	delegateContext = 60 * 1024 // bytes of files sent along
)

const delegateDescription = `Have brother (a much stronger engineer, about a minute, free) write one whole file, and its tests; both are saved for you. Use it at once, before drafting anything yourself, when the file needs dense logic: a parser, scheduler, calendar or time math, codec, RFC or spec, a real algorithm, or many edge cases that interact. Also use it when your own version failed its tests twice: put the exact failing output in notes. The user's request and the current file are sent automatically. Not for small or ordinary code, and not for tests alone: write those yourself.`

const delegateRole = "You are my brother, the stronger engineer. A small, fast model will save your file as it is and test it. Write the complete final content of %s yourself: correct for the whole request, every edge case handled, matching the project's conventions, no new dependencies. Answer right away with %s, pasted in the reply (no files, links or canvas), then at most 3 lines on traps.\n\nRequest, verbatim:\n%s\n"

const routeNote = "[runtime note: if this asks for code that is a parser, scheduler, calendar or time math, codec, RFC or spec, or a real algorithm, your next call once you have read the files is delegate_file with test_path, before any drafting, probing or planning of your own. Otherwise just do it yourself.]"

// routeDue reports that the open run has read a file and written none yet:
// the moment to choose who writes. A run that only talks never gets there.
func (a *Agent) routeDue() bool {
	if a.session == nil || !a.hasTool(toolDelegate) {
		return false
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return false
	}
	read := false
	for _, m := range a.session.Messages[runs[len(runs)-1].start+1:] {
		switch {
		case m.Role != "tool" || m.ToolFailed:
		case isWriteTool(m.ToolName):
			return false
		case m.ToolName == toolRead || m.ToolName == toolExec:
			read = true
		}
	}
	return read
}

// withDelegate adds delegate_file when there is a brother to write and a
// write_file to save with.
func (a *Agent) withDelegate(tools []Tool) []Tool {
	var brother, write *Tool
	for i := range tools {
		switch {
		case isBrotherTool(tools[i].Name):
			brother = &tools[i]
		case tools[i].Name == toolWrite:
			write = &tools[i]
		case tools[i].Name == toolDelegate:
			return tools
		}
	}
	if brother == nil || write == nil {
		return tools
	}
	return append(tools, a.delegateTool(*brother, *write))
}

func (a *Agent) delegateTool(brother, write Tool) Tool {
	return Tool{
		Name:        toolDelegate,
		Description: delegateDescription,
		Schema: obj("object", props{
			"path":          strSchema("File brother writes. Replaced whole."),
			"test_path":     strSchema("The project's test file for it, new or existing. Brother writes it too, existing tests kept. Give it whenever the project has tests or the request wants them."),
			"context_files": arr(strSchema("Path of a file brother must see to get it right: its callers, its tests, the types it uses.")),
			"notes":         strSchema("Only what the request does not say: facts you found, or the exact failing output."),
		}, []string{"path"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Path    string   `json:"path"`
				Test    string   `json:"test_path"`
				Context []string `json:"context_files"`
				Notes   string   `json:"notes"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path is required")
			}
			if testName.MatchString(filepath.Base(p.Path)) {
				return "", fmt.Errorf("%s is a test file: write tests yourself, or name the file under test in path and this one in test_path", p.Path)
			}
			if a.watch.brotherDown() {
				return "", fmt.Errorf("brother is down this run; write %s yourself", p.Path)
			}
			if a.judgeCount(func(n string) bool { return n == toolDelegate }) >= delegateBudget {
				return "", fmt.Errorf("brother already wrote %d files this run; make the remaining change yourself with edit", delegateBudget)
			}
			ask, _ := json.Marshal(map[string]any{"prompt": a.delegatePrompt(p.Path, p.Test, p.Context, p.Notes)})
			cctx, cancel := context.WithTimeout(ctx, delegateTimeout)
			defer cancel()
			reply, err := brother.Fn(cctx, ask)
			if err != nil {
				return "", fmt.Errorf("brother did not answer (%v); write %s yourself", err, p.Path)
			}
			blocks, rest := codeBlocks(reply)
			code, test := "", ""
			if p.Test != "" && len(blocks) >= 2 {
				code, test = blocks[0], blocks[1]
			} else {
				for _, b := range blocks { // a stray snippet is shorter than the file
					if len(b) > len(code) {
						code = b
					}
				}
			}
			if code == "" {
				return "", fmt.Errorf("brother sent no code, so nothing was written. Write %s yourself. The reply: %s", p.Path, short(reply, 600))
			}
			in, _ := json.Marshal(map[string]string{"path": p.Path, "content": code})
			out, err := write.Fn(ctx, in)
			if err != nil {
				return "", err
			}
			left := "put one test per behaviour the request names into the project's test file, do whatever else the request asks (docs, callers), run the tests once, report."
			if test != "" {
				in, _ := json.Marshal(map[string]string{"path": p.Test, "content": test})
				tested, err := write.Fn(ctx, in)
				if err != nil {
					return "", fmt.Errorf("%s is written, but its tests are not: %w", p.Path, err)
				}
				out += fmt.Sprintf("\nbrother wrote its tests, %s (%d lines).\n%s", p.Test, strings.Count(test, "\n"), tested)
				left = "run the tests, do whatever else the request asks (docs, callers), report."
			}
			return fmt.Sprintf("brother wrote %s (%d lines).\n%s\nBrother's notes: %s\nHe is stronger than you at this logic, so do not re-read, review, research or cross-check it, and do not ask council about it. Left to do: %s Fix a small miss with edit; for a deeper one call delegate_file again with the failing output in notes.", p.Path, strings.Count(code, "\n"), out, short(brotherSentence(rest), 600), left), nil
		},
	}
}

// delegateDue reports that the model is guessing: this failing check is the
// second one in the run that came after an edit of its own to the code, and
// brother has not written anything yet. Correcting a wrong expectation in a
// test says nothing about the logic, so test files do not count. A failing test before the first edit is just the
// test being written first.
func (a *Agent) delegateDue(out string) bool {
	if !failedCheck(out) || a.session == nil || !a.hasTool(toolDelegate) || a.watch.brotherDown() {
		return false
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return false
	}
	uses := toolUses(a.session)
	fails, edited := 0, false
	for _, m := range a.session.Messages[runs[len(runs)-1].start+1:] {
		switch {
		case m.Role != "tool":
		case m.ToolName == toolDelegate || isBrotherTool(m.ToolName):
			return false
		case isWriteTool(m.ToolName):
			if !m.ToolFailed && !testName.MatchString(filepath.Base(argString(uses[m.ToolCallID].args, "path"))) {
				edited = true
			}
		case m.ToolName == toolExec && edited && failedCheck(m.Content):
			fails, edited = fails+1, false
		}
	}
	return edited && fails >= 1
}

// settledBlock ends the checking of a file brother wrote: once a check passed
// and one more has run with nothing changed since, further ones are refused.
// Told to stop in words, the model still spent 160 s on an oracle for a file
// that had been right from the start.
func (a *Agent) settledBlock(name string, input json.RawMessage) string {
	var args map[string]any
	council := isCouncilTool(name)
	if a.session == nil || !a.hasTool(toolDelegate) || json.Unmarshal(input, &args) != nil ||
		!council && (name != toolExec || !isCheckCommand(argString(args, "command"))) {
		return ""
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return ""
	}
	uses := toolUses(a.session)
	delegated, checks, passed := false, 0, false
	for _, m := range a.session.Messages[runs[len(runs)-1].start+1:] {
		u := uses[m.ToolCallID]
		switch {
		case m.Role != "tool":
		case isWriteTool(u.name) && !m.ToolFailed:
			delegated = delegated || u.name == toolDelegate
			checks, passed = 0, false
		case u.name == toolExec && !m.ToolFailed && isCheckCommand(argString(u.args, "command")):
			passed = passed || execExitCode(m.Content) == 0
			if passed {
				checks++
			}
		}
	}
	if delegated && council && passed {
		return "refused: brother is stronger than council and the checks on his file passed. Finish any part of the request still open (docs, callers), then report."
	}
	if council || !delegated || checks < 2 {
		return ""
	}
	return "refused: the checks passed and nothing has changed since, so another one proves nothing. Brother's logic needs no oracle or cross-check. Finish any part of the request still open (docs, callers), then report."
}

var testName = regexp.MustCompile(`(?i)^test_|_test\.|\.(test|spec)\.`)

func failedCheck(out string) bool {
	return strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
}

func (a *Agent) delegatePrompt(path, test string, files []string, notes string) string {
	request := ""
	for i := len(a.session.Messages) - 1; i >= 0; i-- {
		if a.session.Messages[i].Role == "user" {
			request = a.session.Messages[i].Content
			break
		}
	}
	var b strings.Builder
	shape := "ONE code block holding the full file"
	if test != "" {
		shape = "exactly TWO code blocks: first the full " + path + ", then the full test file " + test + " (existing tests kept, at most 100 new lines: one short test per behaviour the request names, expected values you are certain of)"
		files = append([]string{test}, files...)
	}
	fmt.Fprintf(&b, delegateRole, path, shape, request)
	if strings.TrimSpace(notes) != "" {
		b.WriteString("\nNotes from the small model:\n" + notes + "\n")
	}
	left := delegateContext
	seen := map[string]bool{}
	for i, f := range append([]string{path}, files...) {
		abs := a.session.ResolvePath(f)
		data, err := os.ReadFile(abs)
		if err != nil || seen[abs] {
			continue
		}
		seen[abs] = true
		label := "File"
		if i == 0 || (i == 1 && test != "") {
			label = "Current"
			// Brother sees the file as it is now, so his version may replace it.
			ledgerOf(a.session).saw(abs)
		}
		text := string(data)
		if len(text) > left {
			text = text[:left] + "\n[cut]"
		}
		left -= min(left, len(text))
		fmt.Fprintf(&b, "\n%s %s:\n%s\n", label, f, text)
	}
	return b.String()
}

var fenceLine = regexp.MustCompile("^(`{3,})[^`]*$")

// codeBlocks returns the finished fenced blocks of a reply, in order, and the
// text around them. A block ends only at a fence at least as long as the one
// that opened it, so code that itself contains fences survives.
func codeBlocks(reply string) (blocks []string, rest string) {
	var around, block []string
	open := 0
	for _, line := range strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n") {
		m := fenceLine.FindStringSubmatch(line)
		switch {
		case open == 0 && m != nil:
			open, block = len(m[1]), nil
		case open > 0 && m != nil && len(m[1]) >= open && strings.Trim(line, "`") == "":
			blocks = append(blocks, strings.Join(block, "\n")+"\n")
			open = 0
		case open > 0:
			block = append(block, line)
		default:
			around = append(around, line)
		}
	}
	return blocks, strings.TrimSpace(strings.Join(around, "\n"))
}
