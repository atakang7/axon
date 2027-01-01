package axon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/atakang7/axon/v2/runtime/playbook"
)

// delegate_file: brother writes a hard file whole and the runtime saves it.
// The model only names the file, so it spends about a hundred tokens on code
// it could not have written. Measured 2026-12-13 with the eval suite's hidden
// tests: cron scheduler 0/7 in 281 s alone, 7/7 in 75 s from brother;
// punycode 117 s alone, 43 s from brother, both 7/7.

const (
	toolDelegate = "delegate_file"
)

func (a crew) routeNoteText() string {
	if a.settings.Review.Contract != "" || a.visualRun() {
		return a.sayFor(MomentVisualFilesReadBeforeWrite, nil)
	}
	return a.sayFor(MomentFilesReadBeforeWrite, nil)
}

// routeDue reports that the open run has read a file and written none yet:
// the moment to choose who writes. Trigger only after read_file (not bash ls/find)
// so the note lands once the model has actually seen the code.
func (a crew) routeDue() bool {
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
		case m.ToolName == toolRead:
			read = true
		}
	}
	return read
}

// withDelegate adds delegate_file when there is a brother to write and a
// write_file to save with.
func (a crew) withDelegate(tools []Tool) []Tool {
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

// delegator is the delegate_file tool: it asks brother for a file in the
// background and saves the answer.
type delegator struct {
	a        crew
	brother  Tool
	write    Tool
	timedOut map[string]bool // files brother did not finish in time
	inFlight atomic.Bool     // brother is writing, or his file has not landed
}

// delegateRequest is one call's arguments.
type delegateRequest struct {
	Path       string   `json:"path"`
	ExtraPaths []string `json:"extra_paths"`
	Test       string   `json:"test_path"`
	Context    []string `json:"context_files"`
	Notes      string   `json:"notes"`
}

// targets are the source files to write, in the order brother sends them.
func (r delegateRequest) targets() []string {
	return append([]string{r.Path}, r.ExtraPaths...)
}

func (a crew) delegateTool(brother, write Tool) Tool {
	d := &delegator{a: a, brother: brother, write: write, timedOut: map[string]bool{}}
	return Tool{
		Name:        toolDelegate,
		Description: playbook.DelegateDescription,
		Schema: obj("object", props{
			"path":          strSchema(playbook.DelegatePathHelp),
			"extra_paths":   arr(strSchema(playbook.DelegateExtraHelp)),
			"test_path":     strSchema(playbook.DelegateTestHelp),
			"context_files": arr(strSchema(playbook.DelegateContextHelp)),
			"notes":         strSchema(playbook.DelegateNotesHelp),
		}, []string{"path"}),
		Fn: d.run,
	}
}

func (d *delegator) run(ctx context.Context, raw json.RawMessage) (string, error) {
	var req delegateRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return "", err
	}
	if err := d.checkFiles(req); err != nil {
		return "", err
	}
	visual := d.a.visualRun() || playbook.HeroVisualName.MatchString(filepath.Base(req.Path))
	req.ExtraPaths = extraTargets(req, visual)
	if err := d.checkBudget(req); err != nil {
		return "", err
	}
	// On visual/3D runs, pure unit-testable state/math helpers (which pass a
	// real unit-test test_path like *.test.js / test_*.py) must be written solo
	// in ~15s so delegate_file stays focused on hero visual/3D modules. Never
	// apply this guard to pure backend coding tasks just because CONTRACT.md is
	// enabled.
	if visual && strings.TrimSpace(req.Test) != "" {
		if testName.MatchString(filepath.Base(req.Test)) && !playbook.HeroVisualName.MatchString(filepath.Base(req.Path)) {
			return "", fmt.Errorf(playbook.DelegateHelperRefused, req.Path, req.Test, req.Path)
		}
		req.Test = ""
	}
	if err := d.checkBrotherFree(req); err != nil {
		return "", err
	}
	d.a.waitBrotherPending(ctx)
	ask := d.question(req)
	spec := d.a.brotherAnswer(ctx, false) // deliver an answered spec before its slot is reused
	d.start(ctx, req, ask)
	return fmt.Sprintf(playbook.DelegateStarted, strings.Join(req.targets(), ", "), req.Path, spec), nil
}

// checkFiles refuses files brother should not write whole.
func (d *delegator) checkFiles(req delegateRequest) error {
	if strings.TrimSpace(req.Path) == "" {
		return fmt.Errorf("path is required")
	}
	if testName.MatchString(filepath.Base(req.Path)) {
		return fmt.Errorf("%s is a test file: write tests yourself, or name the file under test in path and this one in test_path", req.Path)
	}
	for _, path := range []string{req.Path, req.Test} {
		if strings.TrimSpace(path) == "" {
			continue
		}
		data, err := os.ReadFile(d.a.session.ResolvePath(path))
		if err != nil {
			continue // a new file
		}
		if lines := strings.Count(string(data), "\n") + 1; lines > playbook.MaxExistingDelegateLines {
			return fmt.Errorf(playbook.DelegateTooLong, path, lines, playbook.MaxExistingDelegateLines)
		}
	}
	return nil
}

// extraTargets is the one extra file a call may add. A visual module is always
// written alone, so brother finishes in time.
func extraTargets(req delegateRequest, visual bool) []string {
	if visual {
		return nil
	}
	for _, path := range req.ExtraPaths {
		path = strings.TrimSpace(path)
		if path != "" && path != req.Path && path != req.Test {
			return []string{path}
		}
	}
	return nil
}

// checkBudget refuses when brother is down or has written enough this run.
func (d *delegator) checkBudget(req delegateRequest) error {
	if d.a.watch.brotherDown() {
		return fmt.Errorf(playbook.DelegateDown, req.Path)
	}
	budget := d.a.delegateBudget()
	if d.wantsPicture() {
		budget = cmp.Or(d.a.settings.Brother.DelegateMaxCalls, playbook.VisualDelegateBudget)
	}
	if d.a.judgeCount(func(n string) bool { return n == toolDelegate }) >= budget {
		return fmt.Errorf(playbook.DelegateSpent, budget)
	}
	return nil
}

// checkBrotherFree refuses while brother is busy: he has one chat tab.
func (d *delegator) checkBrotherFree(req delegateRequest) error {
	if d.timedOut[req.Path] {
		return fmt.Errorf(playbook.DelegateTimedOut, req.Path, req.Path)
	}
	if d.inFlight.Load() || d.a.delegatePending() {
		return fmt.Errorf(playbook.DelegateBusy)
	}
	if d.a.brotherInFlight(true) {
		return fmt.Errorf(playbook.DelegateWaits)
	}
	return nil
}

// wantsPicture reports a run judged by its look: a visual one, or one with a
// contract.
func (d *delegator) wantsPicture() bool {
	return d.a.visualRun() || d.a.settings.Review.Contract != ""
}

// question is brother's prompt, with the text context embedded and the images
// attached.
func (d *delegator) question(req delegateRequest) json.RawMessage {
	var text, images []string
	for _, path := range req.Context {
		if !isImagePath(path) {
			text = append(text, path)
			continue
		}
		abs := d.a.session.ResolvePath(path)
		if fileExists(abs) && !slices.Contains(images, abs) {
			images = append(images, abs)
		}
	}
	// A reference image in the repo root goes along only if brother has not
	// already seen an image in this thread: another upload costs 15-25 s.
	if len(images) == 0 && d.wantsPicture() && !d.a.brotherSawImage() {
		for _, name := range []string{"reference.png", "reference.jpg", "reference.jpeg", "reference.webp"} {
			if abs := d.a.session.ResolvePath(name); fileExists(abs) {
				images = append(images, abs)
				break
			}
		}
	}
	args := map[string]any{"prompt": d.a.delegatePrompt(req.Path, req.ExtraPaths, req.Test, text, req.Notes)}
	if len(images) > 0 {
		args["artifacts"] = images
	}
	ask, _ := json.Marshal(args)
	return ask
}

// start asks brother in the background: he takes minutes on a hero file. The
// model writes the independent files meanwhile; his file lands and the result
// is added after its next reply.
func (d *delegator) start(ctx context.Context, req delegateRequest, ask json.RawMessage) {
	background := context.WithoutCancel(ctx)
	d.inFlight.Store(true)
	d.a.startDelegate(func() (string, error) {
		ctx, cancel := context.WithTimeout(background, playbook.DelegateTimeout)
		defer cancel()
		return d.brother.Fn(ctx, ask)
	}, func(ctx context.Context, reply string, failed bool) string {
		defer d.inFlight.Store(false)
		out, err := d.land(ctx, req, reply, failed)
		if err != nil {
			return err.Error()
		}
		return out
	})
}

// land saves brother's reply.
func (d *delegator) land(ctx context.Context, req delegateRequest, reply string, failed bool) (string, error) {
	if failed {
		if strings.Contains(reply, "context deadline exceeded") {
			d.timedOut[req.Path] = true
		}
		return "", fmt.Errorf(playbook.DelegateNoAnswer, reply, req.Path)
	}
	ctx = withAllowShrink(ctx)
	blocks, rest := codeBlocks(reply)
	if len(req.ExtraPaths) > 0 {
		return d.landSeveral(ctx, req, blocks, rest, reply)
	}
	return d.landOne(ctx, req, blocks, rest, reply)
}

func (d *delegator) save(ctx context.Context, path, content string) (string, error) {
	in, _ := json.Marshal(map[string]string{"path": path, "content": content})
	return d.write.Fn(ctx, in)
}

func (d *delegator) landSeveral(ctx context.Context, req delegateRequest, blocks []string, rest, reply string) (string, error) {
	targets := req.targets()
	if len(blocks) < len(targets) {
		return "", fmt.Errorf(playbook.DelegateMissingBlocks, len(blocks), len(targets), strings.Join(targets, ", "), short(reply, 600))
	}
	hasTests := req.Test != "" && len(blocks) > len(targets)
	var saved []string
	for i, path := range targets {
		saveCtx := ctx
		if i < len(targets)-1 || hasTests { // the last file checks them all
			saveCtx = withDeferCheck(ctx)
		}
		out, err := d.save(saveCtx, path, blocks[i])
		if err != nil {
			return "", fmt.Errorf("writing %s: %w", path, err)
		}
		saved = append(saved, fmt.Sprintf("brother wrote %s (%d lines).\n%s%s", path, strings.Count(blocks[i], "\n"), out, exportSummary(blocks[i])))
	}
	left := playbook.LeftToTest
	if hasTests {
		tests := blocks[len(targets)]
		out, err := d.save(ctx, req.Test, tests)
		if err != nil {
			return "", fmt.Errorf("%s written, but tests %s failed: %w", strings.Join(targets, ", "), req.Test, err)
		}
		saved = append(saved, fmt.Sprintf("brother wrote its tests, %s (%d lines).\n%s", req.Test, strings.Count(tests, "\n"), out))
		left = fmt.Sprintf(playbook.LeftToWire, "brother's files")
	}
	return fmt.Sprintf(playbook.DelegateLandedSeveral, strings.Join(saved, "\n"), short(brotherSentence(rest), 600), left), nil
}

func (d *delegator) landOne(ctx context.Context, req delegateRequest, blocks []string, rest, reply string) (string, error) {
	code, tests := "", ""
	if req.Test != "" && len(blocks) >= 2 {
		code, tests = blocks[0], blocks[1]
	} else {
		for _, b := range blocks { // a stray snippet is shorter than the file
			if len(b) > len(code) {
				code = b
			}
		}
	}
	if code == "" {
		return "", fmt.Errorf(playbook.DelegateNoCode, req.Path, short(reply, 600))
	}
	out, err := d.save(ctx, req.Path, code)
	if err != nil {
		return "", err
	}
	left := playbook.LeftToTest
	if tests != "" {
		tested, err := d.save(ctx, req.Test, tests)
		if err != nil {
			return "", fmt.Errorf("%s is written, but its tests are not: %w", req.Path, err)
		}
		out += fmt.Sprintf("\nbrother wrote its tests, %s (%d lines).\n%s", req.Test, strings.Count(tests, "\n"), tested)
		left = fmt.Sprintf(playbook.LeftToWire, req.Path)
	}
	return fmt.Sprintf(playbook.DelegateLanded, req.Path, strings.Count(code, "\n"), out, exportSummary(code), short(brotherSentence(rest), 600), left), nil
}

// delegateDue reports that the model is guessing: this failing check is the
// second one in the run that came after an edit of its own to the code, and
// brother has not written anything yet. Correcting a wrong expectation in a
// test says nothing about the logic, so test files do not count. A failing test before the first edit is just the
// test being written first.
func (a crew) delegateDue(out string) bool {
	if !failedCheck(out) || a.session == nil || !a.hasTool(toolDelegate) || a.watch.brotherDown() || a.visualRun() || a.settings.Review.Contract != "" {
		return false
	}
	if a.judgeCount(func(n string) bool { return n == toolDelegate }) >= a.delegateBudget() {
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
			fails, edited = 0, false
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

var realTestCmd = regexp.MustCompile(`(?i)\b(go\s+test|pytest|unittest|npm\s+test|pnpm\s+test|yarn\s+test|bun\s+test|cargo\s+test|jest|vitest|mvn\s+.*test|gradle.*test|rspec)\b`)
var zeroTestOut = regexp.MustCompile(`(?i)(\bRan 0 tests\b|\bcollected 0 items\b|\bno test files\b|\b0 passed\b|\b0 tests?\s+ran\b)`)

// writeFailDue reports that the model has hit 2+ consecutive build/syntax
// check: FAILED results on non-test edits without delegating.
func (a crew) writeFailDue(out string) bool {
	if !strings.Contains(out, "check: FAILED") || a.session == nil || !a.hasTool(toolDelegate) || a.watch.brotherDown() {
		return false
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return false
	}
	uses := toolUses(a.session)
	streak := 1 // current call failed
	for i := len(a.session.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := a.session.Messages[i]
		if m.Role != "tool" {
			continue
		}
		if m.ToolName == toolDelegate || isBrotherTool(m.ToolName) {
			break
		}
		if !isWriteTool(m.ToolName) {
			continue
		}
		if testName.MatchString(filepath.Base(argString(uses[m.ToolCallID].args, "path"))) {
			continue
		}
		if strings.Contains(m.Content, "check: FAILED") {
			streak++
		} else {
			break
		}
	}
	return streak >= 2
}

var testName = regexp.MustCompile(`(?i)^test_|_test\.|\.(test|spec)\.`)

func failedCheck(out string) bool {
	return strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
}

func (a crew) delegatePrompt(path string, extra []string, test string, files []string, notes string) string {
	request := ""
	for i := len(a.session.Messages) - 1; i >= 0; i-- {
		if a.session.Messages[i].Role == "user" {
			request = a.session.Messages[i].Content
			break
		}
	}
	var b strings.Builder
	targets := append([]string{path}, extra...)
	allTargets := append([]string{}, targets...)
	if test != "" {
		allTargets = append(allTargets, test)
	}
	shape := "ONE code block holding the full file"
	if len(extra) > 0 {
		shape = fmt.Sprintf("exactly %d code blocks in this exact order: %s (existing tests kept if a test file is included)", len(allTargets), strings.Join(allTargets, ", "))
	} else if test != "" {
		shape = "exactly TWO code blocks: first the full " + path + ", then the full test file " + test + " (existing tests kept, at most 100 new lines: one short test per behaviour and edge case the request names, expected values you are certain of)"
	}
	targetNames := strings.Join(targets, " + ")
	fmt.Fprintf(&b, playbook.DelegateRole, targetNames, targetNames, shape, request)
	if strings.TrimSpace(notes) != "" {
		b.WriteString("\nNotes from the small model:\n" + notes + "\n")
	}
	left := playbook.DelegateContext
	seen := map[string]bool{}
	// The locked ideal travels with every delegation: brother judges and writes
	// against the user's target, not only the small model's summary of it.
	contract := strings.TrimSpace(a.settings.Review.Contract)
	if contract == "" {
		contract = playbook.Contract
	}
	allContext := append(append(append([]string{}, allTargets...), contract), files...)
	for i, f := range allContext {
		if isImagePath(f) {
			continue
		}
		abs := a.session.ResolvePath(f)
		if allowPath(a.session, abs, false) != nil {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil || seen[abs] {
			continue
		}
		seen[abs] = true
		label := "File"
		if i < len(allTargets) {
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

var exportSigLine = regexp.MustCompile(`^(export\s+(default\s+)?(async\s+)?(function|class|const|let|var|\{)|func\s+[A-Z]|func\s+\([^)]+\)\s+[A-Z]|def\s+[a-zA-Z]|class\s+[a-zA-Z]|return\s+\{)`)

// exportSummary returns a compact list of exported/top-level signatures from a
// delegated file so the executor can wire callers immediately without extra
// grep/read_file turns.
func exportSummary(code string) string {
	var sigs []string
	for _, raw := range strings.Split(strings.ReplaceAll(code, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || len(line) > 160 {
			continue
		}
		if exportSigLine.MatchString(line) {
			sigs = append(sigs, "  "+line)
			if len(sigs) >= 10 {
				break
			}
		}
	}
	if len(sigs) == 0 {
		return ""
	}
	return "\nExports/API (wire directly without re-reading):\n" + strings.Join(sigs, "\n")
}

// brotherSawImage reports whether brother already received an image artifact in
// the current run (its persistent web chat thread retains earlier attachments).
func (a crew) brotherSawImage() bool {
	if a.session == nil {
		return false
	}
	runs := sessionRuns(a.session)
	if len(runs) == 0 {
		return false
	}
	uses := toolUses(a.session)
	for _, m := range a.session.Messages[runs[len(runs)-1].start+1:] {
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		if isBrotherTool(u.name) && showedImage(m, u) {
			return true
		}
	}
	return false
}
