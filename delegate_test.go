package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDelegateFileSavesBrothersCode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cron.py")
	if err := os.WriteFile(path, []byte("old = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Session{Cwd: dir, Messages: []Msg{{Role: "user", Content: "build a cron parser"}}}
	a := &Agent{session: s}
	a.watch.reset()
	var asked string
	reply := "```\nnew = 2\n```\nTrap: leap years"
	brother := Tool{Name: "mentor__brother", Fn: func(_ context.Context, in json.RawMessage) (string, error) {
		asked = string(in)
		return reply, nil
	}}
	tools := a.withDelegate([]Tool{WriteFileTool(s), brother})
	if len(tools) != 3 || tools[2].Name != toolDelegate {
		t.Fatal("delegate_file is not offered")
	}
	out, err := landNow(a, tools[2], `{"path":"cron.py","notes":"test_x failed"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new = 2\n" {
		t.Fatalf("file = %q", got)
	}
	for _, want := range []string{"build a cron parser", "old = 1", "test_x failed"} {
		if !strings.Contains(asked, want) {
			t.Errorf("brother was not told %q", want)
		}
	}
	if !strings.Contains(out, "leap years") {
		t.Errorf("notes lost: %q", out)
	}
	reply = "```\nnew = 3\n```\n```\nassert new == 3\n```"
	if _, err := landNow(a, tools[2], `{"path":"cron.py","test_path":"test_cron.py"}`); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "test_cron.py")); string(got) != "assert new == 3\n" {
		t.Fatalf("test file = %q", got)
	}
	reply = "I cannot do that."
	if out, _ := landNow(a, tools[2], `{"path":"cron.py"}`); !strings.Contains(out, "sent no code") {
		t.Error("a reply without code must be an error")
	}
	if got, _ := os.ReadFile(path); string(got) != "new = 3\n" {
		t.Error("a reply without code must not touch the file")
	}
	if n := len(a.withDelegate([]Tool{WriteFileTool(s)})); n != 1 {
		t.Error("no brother, no delegate_file")
	}
}

func TestDelegatePromptCarriesContract(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CONTRACT.md"), []byte("ideal: walnut, photographed not rendered"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Session{Cwd: dir, Messages: []Msg{{Role: "user", Content: "build the page"}}}
	a := &Agent{session: s}
	got := a.delegatePrompt("model.js", nil, "", nil, "")
	if !strings.Contains(got, "photographed not rendered") {
		t.Fatalf("brother was not handed the contract:\n%s", got)
	}
}

func TestCodeBlocks(t *testing.T) {
	blocks, rest := codeBlocks("hi\n````md\na\n```\nb\n```\nc\n````\nbye\n```\nx\n```")
	if len(blocks) != 2 || blocks[0] != "a\n```\nb\n```\nc\n" || blocks[1] != "x\n" || rest != "hi\nbye" {
		t.Fatalf("blocks %q rest %q", blocks, rest)
	}
	if blocks, _ := codeBlocks("```\ncut off"); len(blocks) != 0 {
		t.Fatalf("an unfinished block is not a file: %q", blocks)
	}
	// ChatGPT Web DOM innerText renders code blocks as bare language headers without backticks.
	dom := "## ChatGPT Web (High · Frontier Verified)\nGo\n\npackage queue\n\nfunc New() {}\n\nGo\n\npackage queue\n\nfunc TestNew() {}\n\nTraps:\n- Always unlock before signaling.\n"
	blocks, rest = codeBlocks(dom)
	if len(blocks) != 2 || !strings.Contains(blocks[0], "func New()") || !strings.Contains(blocks[1], "func TestNew()") {
		t.Fatalf("dom unfenced blocks = %q rest = %q", blocks, rest)
	}
	if !strings.Contains(rest, "Always unlock") {
		t.Fatalf("dom rest lost traps: %q", rest)
	}
	if b, _ := codeBlocks("I cannot do that.\nGo ahead and try."); len(b) != 0 {
		t.Fatalf("plain prose must not parse as code: %q", b)
	}
}

func TestDelegateDueAfterTwoFailedFixes(t *testing.T) {
	s := &Session{Messages: []Msg{{Role: "user", Content: "fix it"}}}
	a := &Agent{session: s, tools: []Tool{{Name: toolDelegate}}}
	a.watch.reset()
	add := func(name, out string) {
		s.Messages = append(s.Messages, Msg{Role: "tool", ToolName: name, Content: out})
	}
	const bad = "exit_code: 1"
	add(toolExec, bad) // the test written first
	add(toolEdit, "edited")
	if a.delegateDue(bad) {
		t.Fatal("one failed fix is not a pattern")
	}
	add(toolExec, bad)
	if a.delegateDue(bad) {
		t.Fatal("re-running without an edit is not a second fix")
	}
	add(toolEdit, "edited")
	if a.delegateDue("exit_code: 0") || !a.delegateDue(bad) {
		t.Fatal("the second failed fix must hand over")
	}
	add(toolDelegate, "brother wrote it")
	add(toolEdit, "edited")
	if a.delegateDue(bad) {
		t.Fatal("one failed edit after brother is not yet a pattern")
	}
	add(toolExec, bad)
	add(toolEdit, "edited")
	if !a.delegateDue(bad) {
		t.Fatal("two failed edits even after an earlier delegate_file must hand back over")
	}
}

func TestSettledBlockStopsCheckingBrothersFile(t *testing.T) {
	b := newRunBuilder(t)
	a := &Agent{session: b.s, tools: []Tool{{Name: toolDelegate}}}
	more := json.RawMessage(`{"command":"python oracle.py"}`)
	run := func(cmd, out string) { b.call(toolExec, map[string]any{"command": cmd}, out, false) }
	b.user("write a cron parser")
	b.call(toolDelegate, map[string]any{"path": "cron.py"}, "brother wrote cron.py", false)
	run("pytest", "exit_code: 1")
	run("pytest", "exit_code: 0")
	if a.settledBlock("council", json.RawMessage(`{"prompt":"is it right?"}`)) == "" {
		t.Fatal("council has nothing to add to a passing file of brother's")
	}
	if a.settledBlock(toolExec, more) == "" {
		t.Fatal("after a passing check on brother's file, further checks are refused")
	}
	if a.settledBlock(toolExec, json.RawMessage(`{"command":"git status"}`)) != "" {
		t.Fatal("looking is always allowed")
	}
	b.call(toolExec, map[string]any{"command": "python oracle.py"}, "[#m9]\n"+a.settledBlock(toolExec, more), true)
	if v := b.s.verification(); v.state != "verified" {
		t.Fatalf("a block-tagged refused command counted as a failed check: %+v", v)
	}
	b.call(toolEdit, map[string]any{"path": "cron.py"}, "edited", false)
	if a.settledBlock(toolExec, more) != "" {
		t.Fatal("a change must be checkable")
	}
	// A heredoc append via bash writes files and must never count as a passing test.
	run("cat >> cron_test.go <<'EOF'\nfunc TestX() {}\nEOF", "exit_code: 0")
	if a.settledBlock(toolExec, json.RawMessage(`{"command":"go test ./..."}`)) != "" {
		t.Fatal("a heredoc append must not block running go test")
	}
}

func TestDelegateDueIgnoresTestEdits(t *testing.T) {
	b := newRunBuilder(t)
	a := &Agent{session: b.s, tools: []Tool{{Name: toolDelegate}}}
	a.watch.reset()
	b.user("add a limiter")
	for i := 0; i < 3; i++ {
		b.call(toolEdit, map[string]any{"path": "tests/test_bucket.py"}, "edited", false)
		b.call(toolExec, map[string]any{"command": "pytest"}, "exit_code: 1", false)
	}
	b.call(toolEdit, map[string]any{"path": "tests/test_bucket.py"}, "edited", false)
	if a.delegateDue("exit_code: 1") {
		t.Fatal("wrong expectations in a test are not hard logic")
	}
}

func TestRouteDueOnlyBetweenReadingAndWriting(t *testing.T) {
	b := newRunBuilder(t)
	a := &Agent{session: b.s, tools: []Tool{{Name: toolDelegate}}}
	b.user("say hi")
	if a.routeDue() {
		t.Fatal("plain talk needs no route")
	}
	b.call(toolRead, map[string]any{"path": "cron.py"}, "1 x", false)
	if !a.routeDue() {
		t.Fatal("files are read: time to choose")
	}
	b.call(toolEdit, map[string]any{"path": "cron.py"}, "edited", false)
	if a.routeDue() {
		t.Fatal("already writing")
	}
}

func TestToolGroupsRunsCouncilAndBrotherInParallel(t *testing.T) {
	c1 := ToolCall{ID: "1"}
	c1.Function.Name = "mentor__council"
	c2 := ToolCall{ID: "2"}
	c2.Function.Name = "mentor__brother"
	groups := toolGroups([]ToolCall{c1, c2})
	if len(groups) != 1 || len(groups[0]) != 2 {
		t.Fatalf("council + brother were not grouped together for parallel execution: %d groups", len(groups))
	}
}

func TestSettledBlockIgnoresZeroTestRuns(t *testing.T) {
	b := newRunBuilder(t)
	a := &Agent{session: b.s, tools: []Tool{{Name: toolDelegate}}}
	b.user("implement diff3")
	b.call(toolDelegate, map[string]any{"path": "diff3.py"}, "brother wrote diff3.py", false)
	b.call(toolExec, map[string]any{"command": "python -m unittest discover"}, "exit_code: 0\nRan 0 tests in 0.000s\nOK", false)
	if msg := a.settledBlock(toolExec, json.RawMessage(`{"command":"python -m unittest tests/test_diff3.py"}`)); msg != "" {
		t.Fatalf("Ran 0 tests must NOT trigger settledBlock, got: %s", msg)
	}
	b.call(toolExec, map[string]any{"command": "python -m unittest tests/test_diff3.py"}, "exit_code: 0\nRan 18 tests in 0.02s\nOK", false)
	if msg := a.settledBlock(toolExec, json.RawMessage(`{"command":"python -m unittest tests/test_diff3.py"}`)); msg == "" {
		t.Fatal("real passing test suite should trigger settledBlock")
	}
}

func TestUnfencedCodeBlocksStripsTrailingProseSentences(t *testing.T) {
	reply := "Go\n\npackage queue\n\nfunc F() {}\n\nShutdown drains ready jobs and cancels retries.\n\nKeep worker.go package-only.\n"
	blocks, rest := codeBlocks(reply)
	if len(blocks) != 1 {
		t.Fatalf("blocks = %d, want 1", len(blocks))
	}
	if strings.Contains(blocks[0], "Shutdown drains") {
		t.Fatalf("trailing prose leaked into code block: %q", blocks[0])
	}
	if !strings.Contains(rest, "Shutdown drains") {
		t.Fatalf("trailing prose missing from rest: %q", rest)
	}

	jsReply := "JavaScript\n\nexport function create() {\n  return {};\n}\n\nPure ESM as required; rendering remains the responsibility of the Three.js module.\n\nsetCloche(true) removes the glass; call with !state.cloche.\n"
	jsBlocks, jsRest := codeBlocks(jsReply)
	if len(jsBlocks) != 1 {
		t.Fatalf("jsBlocks = %d, want 1", len(jsBlocks))
	}
	if strings.Contains(jsBlocks[0], "Pure ESM") || strings.Contains(jsBlocks[0], "setCloche(true)") {
		t.Fatalf("trailing prose with semicolon/identifier leaked into JS block: %q", jsBlocks[0])
	}
	if !strings.Contains(jsRest, "Pure ESM") {
		t.Fatalf("trailing prose missing from jsRest: %q", jsRest)
	}
}

func TestDelegateFileRefusesTestableHelperOnVisualRun(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build a 3D tourbillon clock")
	b.call(toolWrite, map[string]any{"path": "index.html"}, "saved", false)
	a := &Agent{session: b.s}
	a.settings.Review.Contract = "CONTRACT.md"
	dt := a.delegateTool(Tool{Name: "mentor__brother"}, Tool{Name: toolWrite})
	_, err := dt.Fn(context.Background(), json.RawMessage(`{"path":"horology.js","test_path":"test/horology.test.js"}`))
	if err == nil || !strings.Contains(err.Error(), "reserve both delegate_file slots") {
		t.Fatalf("expected refusal for testable helper on visual run, got: %v", err)
	}

	// Hero visual module (e.g. tools/hero.py) with a render test harness (style_test.py)
	// must NOT be refused — test_path is stripped silently so brother writes the hero file.
	dir := t.TempDir()
	b.s.Cwd = dir
	brother := Tool{
		Name: "mentor__brother",
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return "```python\ndef build_hero(): return 1\n```\n", nil
		},
	}
	write := Tool{
		Name: toolWrite,
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return "saved", nil
		},
	}
	dt2 := a.delegateTool(brother, write)
	if _, err := dt2.Fn(context.Background(), json.RawMessage(`{"path":"tools/hero.py","test_path":"tools/style_test.py"}`)); err != nil {
		t.Fatalf("hero visual module with render test harness must be allowed, got: %v", err)
	}
}

func TestDelegateFileRefusesOversizedExistingFile(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("x = 1\n", 500)
	if err := os.WriteFile(filepath.Join(dir, "models.py"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	b := newRunBuilder(t)
	b.s.Cwd = dir
	b.user("fix proxy auth bug in requests/models.py")
	a := &Agent{session: b.s}
	dt := a.delegateTool(Tool{Name: "mentor__brother"}, Tool{Name: toolWrite})
	_, err := dt.Fn(context.Background(), json.RawMessage(`{"path":"models.py"}`))
	if err == nil || !strings.Contains(err.Error(), "already has") || !strings.Contains(err.Error(), "surgical diff") {
		t.Fatalf("expected oversized existing-file refusal, got: %v", err)
	}
}

func TestDelegateFileWritesExtraPathsInOneShot(t *testing.T) {
	dir := t.TempDir()
	b := newRunBuilder(t)
	b.s.Cwd = dir
	b.user("build lexer, parser, and tests")
	a := &Agent{session: b.s}
	written := map[string]string{}
	brother := Tool{
		Name: "mentor__brother",
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			return "```python\ndef lex(): return 1\n```\n```python\ndef parse(): return lex()\n```\n```python\ndef test_all(): assert parse() == 1\n```\nAll clean.", nil
		},
	}
	write := Tool{
		Name: toolWrite,
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct{ Path, Content string }
			json.Unmarshal(raw, &p)
			written[p.Path] = p.Content
			return "saved " + p.Path, nil
		},
	}
	dt := a.delegateTool(brother, write)
	out, err := landNow(a, dt, `{"path":"lexer.py","extra_paths":["parser.py"],"test_path":"test_all.py"}`)
	if err != nil {
		t.Fatalf("delegate_file failed: %v", err)
	}
	if len(written) != 3 || !strings.Contains(written["parser.py"], "def parse") || !strings.Contains(written["test_all.py"], "test_all") {
		t.Fatalf("unexpected written files: %+v (out=%s)", written, out)
	}
}

// landNow calls delegate_file and lands its background result, as the loop
// does after the model's next reply.
func landNow(a *Agent, dt Tool, raw string) (string, error) {
	if _, err := dt.Fn(context.Background(), json.RawMessage(raw)); err != nil {
		return "", err
	}
	return a.delegateResult(context.Background(), true), nil
}
