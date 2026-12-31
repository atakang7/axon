package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExecForegroundUsesPipefailWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShells(), DefaultLimits())

	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":    "false | true",
		"tail_lines": 5,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if strings.Contains(out, "exit_code: 0") {
		t.Fatalf("pipeline failure was hidden by the last command: %s", out)
	}
	if !strings.Contains(out, "exit_code: 1") {
		t.Fatalf("out = %q, want exit_code: 1", out)
	}
}

func TestExecTimeoutIncludesDiagnosticHint(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShells(), DefaultLimits())

	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":         "sleep 5",
		"timeout_seconds": 1,
		"tail_lines":      5,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if !strings.Contains(out, "exit_code: -1") {
		t.Fatalf("out = %q, want exit_code: -1", out)
	}
	if !strings.Contains(out, "| tail") || !strings.Contains(out, "unclosed HTTP/SSE") {
		t.Fatalf("timeout output missing diagnostic hint: %q", out)
	}
}

func TestExecUnwrapsTrailingTailPipeSoPartialOutputSurvivesTimeout(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	ws := newFakeWorkspace(t.TempDir())
	tool := ExecTool(ws, NewBackgroundShells(), DefaultLimits())

	// Without unwrapping "| tail -5", tail buffers stdout until EOF and a timed-out
	// command loses all partial output. With unwrapping, "PARTIAL_LINE" survives.
	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{
		"command":         "(echo PARTIAL_LINE; sleep 5) | tail -5",
		"timeout_seconds": 1,
	}))
	if err != nil {
		t.Fatalf("Fn: %v", err)
	}
	if !strings.Contains(out, "exit_code: -1") {
		t.Fatalf("out = %q, want exit_code: -1", out)
	}
	if !strings.Contains(out, "PARTIAL_LINE") {
		t.Fatalf("partial output was lost on timeout: %q", out)
	}
}

func TestUnwrapTrailingTailPipeEdges(t *testing.T) {
	for _, cmd := range []string{"| tail 5", "a || tail 5", "go test | tail 0", "go test | tail 99999999999999999999"} {
		if got, _, ok := unwrapTrailingTailPipe(cmd); ok || got != cmd {
			t.Errorf("%q unwrapped to %q", cmd, got)
		}
	}
}

func TestParseExecInputDefaults(t *testing.T) {
	dir := t.TempDir()
	ws := plainWS{dir}
	if _, _, err := parseAndValidateExecInput(json.RawMessage(`{`), ws, Limits{}); err == nil {
		t.Error("bad json")
	}
	if _, _, err := parseAndValidateExecInput(json.RawMessage(`{"command":" "}`), ws, Limits{}); err == nil {
		t.Error("empty command")
	}
	p, d, err := parseAndValidateExecInput(json.RawMessage(`{"command":"go test | tail -n 5","dir":"sub","tail_lines":50}`), ws, Limits{})
	def := DefaultLimits()
	if err != nil || d != filepath.Join(dir, "sub") || p.TailLines != 5 || p.TimeoutSeconds != int(def.ExecTimeout.Seconds()) {
		t.Errorf("%+v %s %v", p, d, err)
	}
	p, _, _ = parseAndValidateExecInput(json.RawMessage(`{"command":"x"}`), ws, Limits{})
	if p.TailLines != def.ExecTailLines {
		t.Errorf("tail default %d", p.TailLines)
	}
	p, _, _ = parseAndValidateExecInput(json.RawMessage(`{"command":"x","tail_lines":900,"timeout_seconds":900}`), ws, Limits{ExecMaxTailLines: 10, ExecMaxTimeout: time.Minute})
	if p.TailLines != 10 || p.TimeoutSeconds != 60 {
		t.Errorf("caps: %+v", p)
	}
}

func TestExecToolEdges(t *testing.T) {
	dir := t.TempDir()
	shells := NewBackgroundShellsAt(t.TempDir())
	t.Cleanup(shells.KillAll)
	lim := DefaultLimits()
	exec := ExecTool(plainWS{dir}, shells, lim)
	run := func(args string) (string, error) {
		return exec.Fn(context.Background(), json.RawMessage(args))
	}
	if _, err := run(`{`); err == nil {
		t.Error("bad json")
	}
	if _, err := run(`{"command":"echo x","dir":"missing"}`); err == nil {
		t.Error("a missing directory cannot start")
	}
	if _, err := run(`{"command":"echo x","dir":"missing","run_in_background":true}`); err == nil {
		t.Error("a missing directory cannot start in the background")
	}
	if out, _ := run(`{"command":"echo here","dir":"."}`); !strings.Contains(out, "dir: ") {
		t.Errorf("an explicit dir is shown: %s", out)
	}
	// binary output is not shown
	os.WriteFile(filepath.Join(dir, "b.bin"), []byte{0, 1, 2, 3}, 0o644)
	if out, _ := run(`{"command":"cat b.bin"}`); !strings.Contains(out, "[binary output") {
		t.Errorf("binary: %s", out)
	}
	// more error lines than are kept
	if out, _ := run(`{"command":"for i in $(seq 1 60); do echo error $i; done; seq 1 50","tail_lines":5}`); !strings.Contains(out, "[more error lines hidden]") {
		t.Errorf("rescued errors are capped: %s", out)
	}
	if out, _ := run(`{"command":"exit 141"}`); !strings.Contains(out, "SIGPIPE") {
		t.Errorf("sigpipe: %s", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	if out, _ := exec.Fn(ctx, json.RawMessage(`{"command":"sleep 20"}`)); !strings.Contains(out, "cancelled") {
		t.Errorf("cancel: %s", out)
	}
	// a tiny output budget truncates
	small := ExecTool(plainWS{dir}, shells, Limits{ExecOutputBytes: 64})
	if out, _ := small.Fn(context.Background(), json.RawMessage(`{"command":"seq 1 200"}`)); !strings.Contains(out, "earlier lines hidden") {
		t.Errorf("budget: %s", out)
	}
}

func TestTailBufRescue(t *testing.T) {
	b := &tailBuf{limit: 16}
	b.Write([]byte(strings.Repeat("x", 40))) // no newline in what scrolls out
	b.Write([]byte("\nfatal: one\nok\n" + strings.Repeat("n\n", 20)))
	for i := 0; i < 40; i++ {
		b.Write([]byte("panic: again\n"))
	}
	b.Write([]byte("at the end there is no newline, error"))
	_, dropped, errs, more := b.snapshot()
	if dropped == 0 || len(errs) != maxRescuedLines || !more || !strings.Contains(errs[0], "fatal: one") {
		t.Errorf("dropped %d errs %d more %v: %v", dropped, len(errs), more, errs[:2])
	}
	if looksBinary("") || !looksBinary("\x01\x02\x03ab") || looksBinary("plain\ttext\n") {
		t.Error("looksBinary")
	}
}

func TestBashOutputAndKillEdges(t *testing.T) {
	shells := NewBackgroundShellsAt(t.TempDir())
	t.Cleanup(shells.KillAll)
	lim := DefaultLimits()
	out, kill := BashOutputTool(shells, lim), KillShellTool(shells, lim)
	ctx := context.Background()
	for _, tool := range []Tool{out, kill} {
		if _, err := tool.Fn(ctx, json.RawMessage(`{`)); err == nil {
			t.Error("bad json")
		}
		if _, err := tool.Fn(ctx, json.RawMessage(`{"shell_id":"bash_99"}`)); err == nil {
			t.Error("unknown shell")
		}
	}
	sh, err := shells.start("echo done", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := out.Fn(ctx, json.RawMessage(`{"shell_id":"`+sh.ID+`","wait_seconds":10}`)); err != nil || !strings.Contains(got, "done") {
		t.Errorf("%s %v", got, err)
	}
	os.Remove(sh.LogPath)
	if _, err := out.Fn(ctx, json.RawMessage(`{"shell_id":"`+sh.ID+`"}`)); err == nil {
		t.Error("a missing log cannot be read")
	}
}

func TestForegroundAbandonedAfterTimeout(t *testing.T) {
	p := &execInput{Command: "sleep 10", TimeoutSeconds: 1, TailLines: 10}
	out, err := runForegroundProcess(context.Background(), p, t.TempDir(), 1<<10, time.Nanosecond)
	if err != nil || !strings.Contains(out, "escaped child") {
		t.Errorf("%s %v", out, err)
	}
	b := &tailBuf{limit: 4}
	b.Write([]byte("format it\nwhat at all\n" + strings.Repeat("z", 10)))
	if _, _, errs, _ := b.snapshot(); len(errs) != 0 {
		t.Errorf("keyword without an error shape is not rescued: %v", errs)
	}
}

func TestRejectSuspiciousSaveShrinkExemptsContract(t *testing.T) {
	long := strings.Repeat("line\n", 40)
	short := "short contract\n"
	if err := rejectSuspiciousSaveShrink("/tmp/repo/CONTRACT.md", long, short); err != nil {
		t.Fatalf("expected CONTRACT.md shrink to be allowed, got: %v", err)
	}
	if err := rejectSuspiciousSaveShrink("/tmp/repo/main.go", long, short); err == nil {
		t.Fatalf("expected non-contract code file shrink to be rejected")
	}
}

func TestLooksLikeShellFilePatch(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"sed -i 's/foo/bar/g' main.py", true},
		{"cat > blender/dbg.py <<'EOF'\nprint(1)\nEOF", true},
		{"python - <<'EOF'\nopen('a.py','w').write('x')\nEOF", true},
		{"python3 - <<EOF\nprint(1)\nEOF", true},
		{"go test ./...", false},
		{"python -m unittest discover -s tests", false},
	}
	for _, tc := range cases {
		if got := looksLikeShellFilePatch(tc.cmd); got != tc.want {
			t.Errorf("looksLikeShellFilePatch(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestBashOutputNextSilentHangBreaker(t *testing.T) {
	sh := &bgShell{ID: "bash_3"}
	if got := sh.recordPoll(false); got != 1 {
		t.Fatalf("first empty poll = %d, want 1", got)
	}
	if got := sh.recordPoll(false); got != 2 {
		t.Fatalf("second empty poll = %d, want 2", got)
	}
	msg := bashOutputNext(sh, "running", "", 30, false, "", 2)
	if !strings.Contains(msg, "kill_shell(bash_3)") || !strings.Contains(msg, "2 consecutive polls") {
		t.Fatalf("expected silent-hang breaker note, got: %q", msg)
	}
	if got := sh.recordPoll(true); got != 0 {
		t.Fatalf("poll with output should reset counter, got %d", got)
	}
}

func TestIsShellFileRead(t *testing.T) {
	for cmd, want := range map[string]bool{
		`cd repo && git status --short && grep -rn "GetUsr" . --include="*"`: true,
		`grep -n foo a.go`:          true,
		`find . -name "*.go"`:       true,
		`cat cron.py`:               true,
		`go test ./... | grep FAIL`: false,
		`python -m pytest -q`:       false,
		`git diff | cat`:            false,
	} {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		if got := isShellFileRead(in); got != want {
			t.Errorf("%q = %v, want %v", cmd, got, want)
		}
	}
}

func TestLongCommandMovesToBackground(t *testing.T) {
	t.Setenv("AXON_DATA_DIR", t.TempDir())
	old := autoBackground
	autoBackground = 300 * time.Millisecond
	defer func() { autoBackground = old }()
	shells := NewBackgroundShells()
	defer shells.KillAll()
	ws := t.TempDir()
	bash := BashTool(newFakeWorkspace(ws), shells, testLimits())
	start := time.Now()
	out, err := bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "echo serving on http://localhost:7861; sleep 1; echo ready; sleep 1"}))
	if err != nil {
		t.Fatal(err)
	}
	// The command itself takes over 2 s; a busy CI machine needs a second to
	// start the shell.
	if time.Since(start) > 2*time.Second || !strings.Contains(out, "moved to background") || !strings.Contains(out, ":7861") {
		t.Fatalf("not backgrounded fast (%v):\n%s", time.Since(start), out)
	}
	out2, err := BashOutputTool(shells, testLimits()).Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": "bash_1", "until": "ready"}))
	if err != nil || !strings.Contains(out2, "ready") || !strings.Contains(out2, "matched") {
		t.Fatalf("until: %v\n%s", err, out2)
	}
	out3, _ := BashOutputTool(shells, testLimits()).Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": "bash_1", "wait_seconds": 5}))
	if !strings.Contains(out3, "exit 0") || strings.Contains(out3, "next:") {
		t.Fatalf("exit:\n%s", out3)
	}
	// A slow machine can need over 300 ms just to start a shell: use the real limit.
	autoBackground = old
	out4, _ := bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "echo quick"}))
	if strings.Contains(out4, "background") || !strings.Contains(out4, "quick") {
		t.Fatalf("quick:\n%s", out4)
	}
}

// toolHarness drives execTool the way the loop does: the call is recorded,
// run, and its result appended, so the per-run counters see it.
type toolHarness struct {
	t   *testing.T
	a   *Agent
	n   int
	out map[string]string
	err map[string]error
}

func newToolHarness(t *testing.T, names ...string) *toolHarness {
	dir := t.TempDir()
	a, err := New(Config{
		Model:        funcModel{fn: func(context.Context, Request) (*Msg, error) { return &Msg{Role: "assistant", Content: "ok"}, nil }},
		SystemPrompt: "test",
		Cwd:          dir,
		Session:      LoadOrCreateSessionAt(filepath.Join(dir, "s.json")),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &toolHarness{t: t, a: a, out: map[string]string{}, err: map[string]error{}}
	var tools []Tool
	for _, name := range names {
		name := name
		tools = append(tools, Tool{Name: name, Schema: map[string]any{"type": "object"}, Fn: func(context.Context, json.RawMessage) (string, error) {
			return h.out[name], h.err[name]
		}})
	}
	a.setTools(tools)
	a.session.Append(Msg{Role: "user", Content: "do the work"})
	return h
}

func (h *toolHarness) call(name, args string) Msg {
	h.n++
	return h.callID(fmt.Sprintf("t%d", h.n), name, args)
}

func (h *toolHarness) callID(id, name, args string) Msg {
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, args
	h.a.session.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc}})
	m, _ := h.a.execTool(context.Background(), tc)
	h.a.session.Append(m)
	return m
}

func (h *toolHarness) expect(m Msg, want string) {
	h.t.Helper()
	if !strings.Contains(m.Content, want) {
		h.t.Errorf("want %q in:\n%s", want, m.Content)
	}
}

func TestExecToolNotesWithCouncil(t *testing.T) {
	h := newToolHarness(t, "screenshot", toolExec, "council")
	h.a.nudges = []Nudge{
		{When: MomentCommandsFailedThree, Say: "[runtime note: 3 consecutive test/command failures without consulting council.]"},
		{When: MomentShellProbingWithCouncil, Say: "[runtime note: {count} shell probes — ask council for the exact fix.]"},
		{When: MomentScreenshotBrokenWithReview, Say: "[runtime note: screenshot reported runtime/console problems — fix those errors first.]"},
		{When: MomentScreenshotsBrokenTwice, Say: "[runtime note: 2+ consecutive screenshots reported runtime/WebGL errors.]"},
		{When: MomentCleanScreenshotWithReview, Say: "[runtime note: screenshot saved with 0 runtime problems. Check it yourself first.]"},
	}
	h.out[toolExec] = "exit_code: 1\nFAIL"
	h.call(toolExec, `{"command":"go test ./a"}`)
	h.call(toolExec, `{"command":"go test ./b"}`)
	h.expect(h.call(toolExec, `{"command":"go test ./c"}`), "3 consecutive test/command failures")

	h.out["council"] = "PASS looks right"
	h.call("council", `{"prompt":"review","artifacts":["shot.png"]}`)
	last := h.a.session.Messages[len(h.a.session.Messages)-2:]
	if args := last[0].ToolCalls[0].Function.Arguments; args != `{"prompt":"review","artifacts":["shot.png"]}` {
		t.Errorf("the model's own council call was rewritten in the log: %s", args)
	}
	if !last[1].SentImage {
		t.Error("the council result does not note that an image was sent")
	}

	h.out[toolExec] = "exit_code: 0\nok"
	for i := 1; i < 8; i++ {
		h.call(toolExec, fmt.Sprintf(`{"command":"echo %d"}`, i))
	}
	h.expect(h.call(toolExec, `{"command":"echo 8"}`), "ask council for the exact fix")

	h.out["screenshot"] = `{"problems":["TypeError"]}`
	h.expect(h.call("screenshot", `{"target":"b1"}`), "fix those errors first")
	h.expect(h.call("screenshot", `{"target":"b2"}`), "2+ consecutive screenshots")
	h.out["screenshot"] = "{\"problems\":[]}\n[image attached above — do not call view_image on it]"
	m := h.call("screenshot", `{"target":"ok"}`)
	h.expect(m, "Check it yourself first")

	for i := 0; i < 9; i++ {
		h.call("council", fmt.Sprintf(`{"prompt":"again-%d"}`, i))
	}
	h.expect(h.call("council", `{"prompt":"over"}`), "council budget reached (10 reviews")
}

func TestExecToolVisualRunWidensTheCouncilBudget(t *testing.T) {
	h := newToolHarness(t, "council", toolWrite)
	h.a.nudges = []Nudge{
		{When: MomentCouncilReviewedTwice, Say: "[runtime note: council review #{count} — batch ALL remaining fixes.]"},
	}
	h.out[toolWrite], h.out["council"] = "written", "PASS"
	h.call(toolWrite, `{"path":"index.html","content":"<h1>x</h1>"}`)
	if h.a.crew().councilBudget() != 16 || h.a.crew().brotherBudget() != 20 {
		t.Fatalf("visual budgets = %d/%d", h.a.crew().councilBudget(), h.a.crew().brotherBudget())
	}
	h.call("council", `{"prompt":"one"}`)
	h.call("council", `{"prompt":"two"}`)
	h.expect(h.call("council", `{"prompt":"three"}`), "council review #3")
}

func TestAgentSettersAndCounters(t *testing.T) {
	h := newToolHarness(t, "council")
	a := h.a
	if !a.hasTool("council") || a.hasTool("brother") {
		t.Error("hasTool")
	}
	a.SetPrunerModel(nil)
	a.SetPruneMode("bogus")
	a.SetPruneMode(PruneLow)
	if a.settings.Pruner.Mode != PruneLow {
		t.Error("valid prune mode not applied")
	}
	a.SetContextLimit(-1)
	a.SetContextLimit(5)
	if *a.settings.Model.ContextLimit != 5 {
		t.Error("context limit not applied")
	}
	m := funcModel{fn: func(context.Context, Request) (*Msg, error) { return nil, nil }}
	a.SetExplorerModel(m)
	if len(a.explorers) != 1 {
		t.Error("explorer not set")
	}
	a.SetExplorerModel(nil)
	if len(a.explorers) != 0 {
		t.Error("explorer not removed")
	}
	for _, x := range []*Agent{{}, {session: &Session{}}} {
		if x.crew().consecutiveBashFailCount()+x.crew().consecutiveBashProbeCount()+x.crew().consecutiveBrokenShotCount()+x.crew().councilCount()+x.crew().judgeCount(isBrotherTool) != 0 || x.crew().visualRun() {
			t.Error("no session or no run counts nothing")
		}
	}
	if isShellFileRead(json.RawMessage(`{`)) || isShellFileRead(json.RawMessage(`{"command":"go test ./... | grep -n x"}`)) {
		t.Error("isShellFileRead")
	}
	// A judge consultation ends the streaks.
	h.out["council"] = "PASS"
	h.a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 1"})
	h.a.session.Append(Msg{Role: "tool", ToolName: "screenshot", Content: `{"problems":["x"]}`})
	h.call("council", `{"prompt":"p"}`)
	if a.crew().consecutiveBashFailCount() != 0 || a.crew().consecutiveBrokenShotCount() != 0 {
		t.Error("council should reset the streaks")
	}
	h.a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "no code"})
	h.a.session.Append(Msg{Role: "tool", ToolName: "screenshot", Content: "no problems field"})
	if a.crew().consecutiveBashFailCount() != 0 || a.crew().consecutiveBrokenShotCount() != 0 {
		t.Error("results without a verdict are not failures")
	}
}
