package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// delegate_file: brother writes a hard file whole and the runtime saves it.
// The model only names the file, so it spends about a hundred tokens on code
// it could not have written. Measured 2026-12-13 with the eval suite's hidden
// tests: cron scheduler 0/7 in 281 s alone, 7/7 in 75 s from brother;
// punycode 117 s alone, 43 s from brother, both 7/7.

const (
	toolDelegate         = "delegate_file"
	delegateTimeout      = 300 * time.Second // a full hero module from a web chat often takes 3-4 min; 190 s cut them off
	delegateBudget       = 6                 // coding runs (generous safety valve; never artificially blocks frontier help)
	visualDelegateBudget = 10                // multi-stage visual/creative runs (hero assets + cinematography/lighting + polish)
	delegateContext      = 60 * 1024         // bytes of files sent along
)

const delegateDescription = `Have brother (a frontier specialist engineer/artist, ~60-130s, free) write ONE focused specialized module (<=350 lines) and save it for you. It runs in the background: the call returns at once, you write the other files (page, styles, wiring, docs) in the same or next reply, and brother's file lands after your next reply. One at a time (brother has one chat tab), and brother is busy until it lands. Good fit: dense algorithmic logic (parser/evaluator, scheduler, rate limiter, diff/merge, codec, RFC/spec corners) and any specialized visual/creative craft (3D modeling/shading, camera choreography/lighting, animation pipelines, graphic/thumbnail composition). Fields: path (primary file), extra_paths (at most 1 tightly coupled core file), test_path (project test file, written too), notes (verified repo facts only), context_files (text embedded, images attached).`

const delegateRole = "You are my brother, the stronger engineer. A small, fast model will save your file as it is and test it. Write the complete final content of %s yourself: correct for the whole request, every edge case (empty/boundary/invalid inputs, spec corners) handled, matching the project's conventions, no new dependencies. Keep %s self-contained — do NOT import sibling modules that do not exist in the files below. When authoring a visual/3D hero module, own the complete visual pipeline together (geometry, materials, studio lighting + high-contrast reflection environment with alternating bright softboxes and dark negative-fill bands, grounded shadows, and hero camera framing) using metre-scale world units (~0.1-2.0 units so cameras, shadow frustums, and PMREM probes never clip default near/far bounds, with physically calibrated r155+ light intensities: DirectionalLight ~1.5-4, SpotLight/PointLight ~2-25 so dark surfaces never blow out white) with physical micro-details (bevels/chamfers catching rim light, surface grain/patina, light interaction, subtle secondary motion) so Pass 1 already reads like a real photographed object rather than a sterile diagram. Keep the code tight and concise (~180-300 lines max per file, no verbose comments or redundant boilerplate) so it streams quickly without timing out. The verbatim request and standard specification always override any speculative assumption in the small model's notes. Put any brief traps note (at most 2 lines) BEFORE the code block, then answer right away with %s pasted in the reply (no files, links, canvas, or text after the closing fence).\n\nRequest, verbatim:\n%s\n"

const routeNote = "[runtime note: ONLY use delegate_file if this asks for single-file dense algorithmic logic (a parser/evaluator, scheduler, calendar/time math, rate limiter/concurrency core, diff/merge, codec, RFC/spec, non-trivial algorithm) OR an intricate procedural 3D geometry/shader builder (Blender/Three.js hero model). If a single file holds that dense core, delegate THAT file as-is instead of splitting it into new files yourself. Do NOT use delegate_file for ordinary CRUD, HTTP endpoints/filtering/pagination, CLI flags, renames, plain HTML/CSS, or multi-file wiring — edit those yourself in one batched reply.]"

const visualRouteNote = "[runtime note: visual contract task — after brother locks CONTRACT.md, do NOT call brother again for extra specs. Write pure math/state helpers and DOM/HUD/input wiring solo in 10-20s, and reserve delegate_file for ONE unified hero visual module (geometry + materials + studio lighting/environment/shadows + camera presets together — NEVER put lighting/PMREM/camera in solo main.js), <=300 lines, NO extra_paths.]"

func (a *Agent) routeNoteText() string {
	if a.settings.Review.Contract != "" || a.visualRun() {
		return visualRouteNote
	}
	return routeNote
}

// routeDue reports that the open run has read a file and written none yet:
// the moment to choose who writes. Trigger only after read_file (not bash ls/find)
// so the note lands once the model has actually seen the code.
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
		case m.ToolName == toolRead:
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
	timedOut := map[string]bool{}
	var inFlight atomic.Bool
	return Tool{
		Name:        toolDelegate,
		Description: delegateDescription,
		Schema: obj("object", props{
			"path":          strSchema("Primary file brother writes. Replaced whole. On visual/3D tasks, pass the hero visual/3D scene module (write small state/math helpers solo)."),
			"extra_paths":   arr(strSchema("Optional (code-only tasks): at most 1 additional tightly-coupled core file. Do NOT use extra_paths for 3D/visual hero modules — keep 1 focused file per call so brother finishes in ~90-130s without hitting the 165s timeout.")),
			"test_path":     strSchema("The project's test file for it, new or existing. Brother writes it too, existing tests kept. Give it whenever the project has tests or the request wants them."),
			"context_files": arr(strSchema("Paths of existing files brother must see (callers, tests, sibling modules, or reference images like reference.png). Text files are embedded automatically; image paths are attached visually as artifacts.")),
			"notes":         strSchema("Only verified repo facts (callers, interfaces, exact failing output). Never invent or override spec/domain rules — brother sees the verbatim request."),
		}, []string{"path"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Path       string   `json:"path"`
				ExtraPaths []string `json:"extra_paths"`
				Test       string   `json:"test_path"`
				Context    []string `json:"context_files"`
				Notes      string   `json:"notes"`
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
			// Guard against asking brother to rewrite huge existing files (>400 lines)
			// whole — ChatGPT Web hits output-token/time limits on 1,000+ line rewrites.
			// For large existing files, ask brother for the exact root cause / minimal
			// diff and apply it locally with edit.
			const maxExistingDelegateLines = 450
			for _, checkPath := range []string{p.Path, p.Test} {
				if strings.TrimSpace(checkPath) == "" {
					continue
				}
				if data, err := os.ReadFile(a.session.ResolvePath(checkPath)); err == nil {
					if lines := strings.Count(string(data), "\n") + 1; lines > maxExistingDelegateLines {
						return "", fmt.Errorf("refused: %s already has %d lines (max %d for full-file delegate_file rewrite on ChatGPT Web). Call brother for the exact root cause or minimal surgical diff, then apply the small change yourself with edit", checkPath, lines, maxExistingDelegateLines)
					}
				}
			}
			var extras []string
			visualTarget := a.visualRun() || heroVisualName.MatchString(filepath.Base(p.Path))
			if !visualTarget {
				for _, ep := range p.ExtraPaths {
					ep = strings.TrimSpace(ep)
					if ep != "" && ep != p.Path && ep != p.Test && len(extras) < 1 {
						extras = append(extras, ep)
					}
				}
			}
			if a.watch.brotherDown() {
				return "", fmt.Errorf("brother is down this run; write %s yourself", p.Path)
			}
			budget := delegateBudget
			if a.visualRun() || a.settings.Review.Contract != "" {
				budget = visualDelegateBudget
			}
			if a.judgeCount(func(n string) bool { return n == toolDelegate }) >= budget {
				return "", fmt.Errorf("brother already wrote %d files this run; make the remaining change yourself with edit", budget)
			}
			// On visual/3D runs, pure unit-testable state/math helpers
			// (which pass a real unit-test test_path like *.test.js / test_*.py)
			// must be written solo in ~15s so delegate_file stays focused on
			// hero visual/3D modules. Never apply this guard to pure backend
			// coding tasks just because CONTRACT.md is enabled.
			if visualTarget && strings.TrimSpace(p.Test) != "" {
				if testName.MatchString(filepath.Base(p.Test)) && !heroVisualName.MatchString(filepath.Base(p.Path)) {
					return "", fmt.Errorf("refused: on visual/3D tasks, write pure testable state/math helpers (%s + %s) solo in ~15s and reserve both delegate_file slots for the hero visual/3D scene module (Pass 1 build + Pass 2 polish). If %s IS the hero visual/3D module, re-call delegate_file with test_path omitted", p.Path, p.Test, p.Path)
				}
				p.Test = ""
			}
			if timedOut[p.Path] {
				return "", fmt.Errorf("delegate_file already timed out on %s; do NOT retry the same oversized file — split into a smaller module or write %s yourself and review with council + brother", p.Path, p.Path)
			}
			if inFlight.Load() || a.delegatePending() {
				return "", fmt.Errorf("refused: brother is still writing the previous delegate_file in the background (one brother tab). Write the independent files now; its result is added after your next reply")
			}
			if a.brotherInFlight(true) {
				return "", fmt.Errorf("brother is already answering your earlier question in the background; do independent prep work now (e.g. write CONTRACT.md or non-visual scaffolding) and call delegate_file once [brother answered] arrives so its guidance informs the code (batch up to 3 coupled core files via extra_paths)")
			}
			a.waitBrotherPending(ctx)
			var textContext []string
			var imgArtifacts []any
			seenImg := map[string]bool{}
			for _, cf := range p.Context {
				if isImagePath(cf) {
					abs := a.session.ResolvePath(cf)
					if fileExists(abs) && !seenImg[abs] {
						seenImg[abs] = true
						imgArtifacts = append(imgArtifacts, abs)
					}
					continue
				}
				textContext = append(textContext, cf)
			}
			// Auto-attach a repo-root reference image ONLY if brother has not
			// already seen an image in this persistent thread (avoids adding
			// 15-25s of redundant image upload latency near the 165s timeout).
			if len(imgArtifacts) == 0 && (a.visualRun() || a.settings.Review.Contract != "") && !a.brotherSawImage() {
				for _, ref := range []string{"reference.png", "reference.jpg", "reference.jpeg", "reference.webp"} {
					abs := a.session.ResolvePath(ref)
					if fileExists(abs) {
						imgArtifacts = append(imgArtifacts, abs)
						break
					}
				}
			}
			askMap := map[string]any{"prompt": a.delegatePrompt(p.Path, extras, p.Test, textContext, p.Notes)}
			if len(imgArtifacts) > 0 {
				askMap["artifacts"] = imgArtifacts
			}
			ask, _ := json.Marshal(askMap)
			// Brother takes minutes on a hero file. The call runs in the
			// background and the model writes the independent files meanwhile;
			// the files land and the result is added after its next reply.
			spec := a.brotherAnswer(ctx, false) // deliver an answered spec before its slot is reused
			bctx := context.WithoutCancel(ctx)
			path, test := p.Path, p.Test
			land := func(fctx context.Context, reply string, failed bool) (string, error) {
				return a.landDelegate(fctx, write, timedOut, path, extras, test, reply, failed)
			}
			inFlight.Store(true)
			a.startDelegate(func() (string, error) {
				cctx, cancel := context.WithTimeout(bctx, delegateTimeout)
				defer cancel()
				return brother.Fn(cctx, ask)
			}, func(fctx context.Context, reply string, failed bool) string {
				defer inFlight.Store(false)
				out, err := land(fctx, reply, failed)
				if err != nil {
					return err.Error()
				}
				return out
			})
			return fmt.Sprintf("brother is writing %s in the background (2-5 min). Do NOT write or edit %s yourself. Now write the other files the request needs that do not depend on its internals (page, styles, wiring, docs, small helpers) in one batched reply; its exports will match the names the request and CONTRACT.md give. When it lands, its result is added after your next reply.%s", strings.Join(append([]string{p.Path}, extras...), ", "), p.Path, spec), nil
		},
	}
}

// landDelegate saves brother's delegate_file reply.
func (a *Agent) landDelegate(ctx context.Context, write Tool, timedOut map[string]bool, path string, extras []string, test, reply string, failed bool) (string, error) {
	p := struct {
		Path string
		Test string
	}{path, test}
	{
		{
			if failed {
				if strings.Contains(reply, "context deadline exceeded") {
					timedOut[p.Path] = true
				}
				return "", fmt.Errorf("brother did not answer (%s); write %s yourself", reply, p.Path)
			}
			blocks, rest := codeBlocks(reply)
			targets := append([]string{p.Path}, extras...)
			wctx := withAllowShrink(ctx)
			if len(extras) > 0 {
				if len(blocks) < len(targets) {
					return "", fmt.Errorf("brother sent %d code block(s) for %d requested files (%s); write remaining files yourself. Reply: %s", len(blocks), len(targets), strings.Join(targets, ", "), short(reply, 600))
				}
				var outs []string
				for i, tp := range targets {
					in, _ := json.Marshal(map[string]string{"path": tp, "content": blocks[i]})
					ictx := wctx
					if i < len(targets)-1 || (p.Test != "" && len(blocks) > len(targets)) {
						ictx = withDeferCheck(wctx)
					}
					res, err := write.Fn(ictx, in)
					if err != nil {
						return "", fmt.Errorf("writing %s: %w", tp, err)
					}
					outs = append(outs, fmt.Sprintf("brother wrote %s (%d lines).\n%s%s", tp, strings.Count(blocks[i], "\n"), res, exportSummary(blocks[i])))
				}
				left := "put one test per behaviour the request names into the project's test file, do whatever else the request asks (docs, callers), run the tests once, report."
				if p.Test != "" && len(blocks) > len(targets) {
					testCode := blocks[len(targets)]
					in, _ := json.Marshal(map[string]string{"path": p.Test, "content": testCode})
					tested, err := write.Fn(wctx, in)
					if err != nil {
						return "", fmt.Errorf("%s written, but tests %s failed: %w", strings.Join(targets, ", "), p.Test, err)
					}
					outs = append(outs, fmt.Sprintf("brother wrote its tests, %s (%d lines).\n%s", p.Test, strings.Count(testCode, "\n"), tested))
					left = "run the tests ONCE; if they pass, do NOT read or edit brother's files — only wire any callers/exports or docs the request names, then report."
				}
				return fmt.Sprintf("%s\nBrother's notes: %s\nHe is stronger than you at this logic, so do not re-read, review, research or cross-check it, and do not ask council about it (if a later delegate_file needs its exports, pass its path in context_files — brother sees it automatically). Left to do: %s Fix a small miss with edit; for a deeper one call delegate_file again with the failing output in notes.", strings.Join(outs, "\n"), short(brotherSentence(rest), 600), left), nil
			}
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
			out, err := write.Fn(wctx, in)
			if err != nil {
				return "", err
			}
			left := "put one test per behaviour the request names into the project's test file, do whatever else the request asks (docs, callers), run the tests once, report."
			if test != "" {
				in, _ := json.Marshal(map[string]string{"path": p.Test, "content": test})
				tested, err := write.Fn(wctx, in)
				if err != nil {
					return "", fmt.Errorf("%s is written, but its tests are not: %w", p.Path, err)
				}
				out += fmt.Sprintf("\nbrother wrote its tests, %s (%d lines).\n%s", p.Test, strings.Count(test, "\n"), tested)
				left = fmt.Sprintf("run the tests ONCE; if they pass, do NOT read or edit %s — only wire any callers/exports or docs the request names, then report.", p.Path)
			}
			return fmt.Sprintf("brother wrote %s (%d lines).\n%s%s\nBrother's notes: %s\nHe is stronger than you at this logic, so do not re-read, review, research or cross-check it, and do not ask council about it. Left to do: %s Fix a small miss with edit; for a deeper one call delegate_file again with the failing output in notes.", p.Path, strings.Count(code, "\n"), out, exportSummary(code), short(brotherSentence(rest), 600), left), nil
		}
	}
}

// delegateDue reports that the model is guessing: this failing check is the
// second one in the run that came after an edit of its own to the code, and
// brother has not written anything yet. Correcting a wrong expectation in a
// test says nothing about the logic, so test files do not count. A failing test before the first edit is just the
// test being written first.
func (a *Agent) delegateDue(out string) bool {
	if !failedCheck(out) || a.session == nil || !a.hasTool(toolDelegate) || a.watch.brotherDown() || a.visualRun() || a.settings.Review.Contract != "" {
		return false
	}
	if a.judgeCount(func(n string) bool { return n == toolDelegate }) >= delegateBudget {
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

func isRealTestCommand(cmd string) bool {
	return !bashWrites.MatchString(cmd) && !strings.Contains(cmd, "<<") && realTestCmd.MatchString(cmd)
}

// settledBlock ends the checking of a file brother wrote: once a real test
// suite passed with nothing changed since, further check commands are refused.
// File-writing bash commands (cat >>, sed -i, heredocs) reset the state and
// never count as passing checks.
func (a *Agent) settledBlock(name string, input json.RawMessage) string {
	var args map[string]any
	council := isCouncilTool(name)
	if a.session == nil || !a.hasTool(toolDelegate) || json.Unmarshal(input, &args) != nil {
		return ""
	}
	cmd := argString(args, "command")
	if !council && (name != toolExec || changesFiles(name, input) || strings.Contains(cmd, "<<") || !isCheckCommand(cmd)) {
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
		case changesFiles(u.name, json.RawMessage(u.raw)) && !m.ToolFailed:
			delegated = delegated || u.name == toolDelegate
			checks, passed = 0, false
		case u.name == toolExec && !m.ToolFailed && isRealTestCommand(argString(u.args, "command")):
			if execExitCode(m.Content) == 0 && !zeroTestOut.MatchString(m.Content) {
				passed = true
				checks++
			}
		}
	}
	if delegated && council && passed {
		return "refused: brother is stronger than council and the checks on his file passed. Finish any part of the request still open (docs, callers), then report."
	}
	if council || !delegated || checks < 1 {
		return ""
	}
	return "refused: the tests on brother's file already passed and nothing has changed since, so another check proves nothing. Do NOT read or edit brother's file; finish any remaining non-code ask (docs, callers) and report now."
}

// writeFailDue reports that the model has hit 2+ consecutive build/syntax
// check: FAILED results on non-test edits without delegating.
func (a *Agent) writeFailDue(out string) bool {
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
var heroVisualName = regexp.MustCompile(`(?i)(scene|hero|model|render|engine|studio|stage|blender|blib|3d|visual|mesh|camera|shader|shot)`)

func failedCheck(out string) bool {
	return strings.Contains(out, "exit_code:") && !strings.Contains(out, "exit_code: 0")
}

func (a *Agent) delegatePrompt(path string, extra []string, test string, files []string, notes string) string {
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
	fmt.Fprintf(&b, delegateRole, targetNames, targetNames, shape, request)
	if strings.TrimSpace(notes) != "" {
		b.WriteString("\nNotes from the small model:\n" + notes + "\n")
	}
	left := delegateContext
	seen := map[string]bool{}
	// The locked ideal travels with every delegation: brother judges and writes
	// against the user's target, not only the small model's summary of it.
	contract := strings.TrimSpace(a.settings.Review.Contract)
	if contract == "" {
		contract = "CONTRACT.md"
	}
	allContext := append(append(append([]string{}, allTargets...), contract), files...)
	for i, f := range allContext {
		if isImagePath(f) {
			continue
		}
		abs := a.session.ResolvePath(f)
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
func (a *Agent) brotherSawImage() bool {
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
		if isBrotherTool(u.name) && sentImage(u.args) {
			return true
		}
	}
	return false
}

var fenceLine = regexp.MustCompile("^(`{3,})[^`]*$")

// codeBlocks returns the finished fenced blocks of a reply, in order, and the
// text around them. A block ends only at a fence at least as long as the one
// that opened it, so code that itself contains fences survives. When no fenced
// blocks are present, it falls back to extracting ChatGPT Web DOM-rendered
// code blocks ("Go\n\npackage ..."), which lack backticks when read via innerText.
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
	if len(blocks) > 0 {
		return blocks, strings.TrimSpace(strings.Join(around, "\n"))
	}
	return unfencedCodeBlocks(reply)
}

var domLangHeader = map[string]bool{
	"go": true, "golang": true, "python": true, "py": true,
	"javascript": true, "js": true, "typescript": true, "ts": true,
	"tsx": true, "jsx": true, "rust": true, "rs": true, "java": true,
	"c": true, "cpp": true, "c++": true, "csharp": true, "c#": true,
	"html": true, "css": true, "sql": true, "json": true, "yaml": true,
	"yml": true, "toml": true, "bash": true, "sh": true, "shell": true,
	"ruby": true, "php": true, "swift": true, "kotlin": true,
}

var trapLineRe = regexp.MustCompile(`(?i)^(traps?|notes?|caveats?|gotchas?|summary)\s*:|^[-*]\s+[A-Z]|^\d+\.\s+[A-Z]`)
var codeLeadRe = regexp.MustCompile(`^(const|let|var|function|class|export|import|return|if|else|for|while|switch|try|catch|finally|throw|new|type|func|package|def|from|async|await|public|private|protected|static|struct|enum|interface|module|default|case)\b`)
var proseSentenceRe = regexp.MustCompile(`^([A-Z][a-z'_-]+|[a-z][a-zA-Z0-9_]*\([^)]*\))\s+[a-zA-Z]`)

func isTrailingProse(raw, trimmed string) bool {
	if trimmed == "" || strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
		return false
	}
	if trapLineRe.MatchString(trimmed) {
		return true
	}
	if codeLeadRe.MatchString(trimmed) || !proseSentenceRe.MatchString(trimmed) {
		return false
	}
	if len(strings.Fields(trimmed)) < 3 || strings.ContainsAny(trimmed, "={}") || strings.Contains(trimmed, "->") || strings.Contains(trimmed, "=>") {
		return false
	}
	if strings.Contains(trimmed, ";") && !strings.HasSuffix(trimmed, ".") && !strings.HasSuffix(trimmed, "!") {
		return false
	}
	return true
}

// unfencedCodeBlocks recovers code blocks from ChatGPT Web DOM innerText,
// where each block starts with a bare language label line (e.g. "Go", "Python")
// followed by a blank line (or "Copy code") and the code itself.
func unfencedCodeBlocks(reply string) (blocks []string, rest string) {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	var around []string
	var cur []string
	inBlock := false
	flush := func() {
		if !inBlock {
			return
		}
		// Trim trailing blank lines and any trailing prose/traps section.
		for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" {
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n")+"\n")
		}
		cur = nil
		inBlock = false
	}
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		low := strings.ToLower(trimmed)
		if domLangHeader[low] {
			// A DOM code header is followed by a blank line or "Copy code", then code.
			j := i + 1
			for j < len(lines) && (strings.TrimSpace(lines[j]) == "" || strings.EqualFold(strings.TrimSpace(lines[j]), "copy code") || strings.EqualFold(strings.TrimSpace(lines[j]), "copy")) {
				j++
			}
			if j > i+1 && j < len(lines) {
				flush()
				inBlock = true
				i = j - 1
				continue
			}
		}
		if inBlock {
			// Trailing prose/traps after a blank line ends the code block.
			if len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" && isTrailingProse(lines[i], trimmed) {
				flush()
				around = append(around, lines[i])
				continue
			}
			cur = append(cur, lines[i])
		} else {
			around = append(around, lines[i])
		}
	}
	flush()
	if len(blocks) == 0 {
		return nil, strings.TrimSpace(reply)
	}
	return blocks, strings.TrimSpace(strings.Join(around, "\n"))
}
