package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/ui"
)

// runArgs runs the CLI in-process with args as the command line.
func runArgs(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	oldArgs, oldFlags := os.Args, flag.CommandLine
	t.Cleanup(func() { os.Args, flag.CommandLine = oldArgs, oldFlags })
	os.Args = append([]string{"axon"}, args...)
	flag.CommandLine = flag.NewFlagSet("axon", flag.ContinueOnError)
	flag.CommandLine.SetOutput(os.Stderr)
	stdout, stderr = captureStdout(t, func() { err = run() })
	return stdout, stderr, err
}

// emptyStdin points os.Stdin at an empty file for the test.
func emptyStdin(t *testing.T) {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

func TestRunDispatchesSubcommands(t *testing.T) {
	newCLIEnv(t)
	for _, sub := range []string{"context", "world", "memory", "costmap", "update", "stats", "timemap"} {
		if _, _, err := runArgs(t, sub, "-no-such-flag"); err == nil {
			t.Errorf("%s with a bad flag must fail", sub)
		}
	}
}

func TestRunFlagValidation(t *testing.T) {
	newCLIEnv(t)
	out, _, err := runArgs(t, "-version")
	if err != nil || !strings.HasPrefix(out, "axon dev") {
		t.Errorf("-version = %q, %v", out, err)
	}
	if out, _, err := runArgs(t, "version"); err != nil || !strings.HasPrefix(out, "axon dev") {
		t.Errorf("version = %q, %v", out, err)
	}
	if out, _, err := runArgs(t, "help"); err != nil || !strings.Contains(out, "timemap") || !strings.Contains(out, "-prompt") {
		t.Errorf("help = %q, %v", out, err)
	}
	if _, _, err := runArgs(t, "updaet"); err == nil || !strings.Contains(err.Error(), "updaet") {
		t.Errorf("a mistyped command = %v", err)
	}
	for _, args := range [][]string{
		{"-stdio", "-acp"}, {"-stdio", "-prompt", "x"}, {"-acp", "-prompt", "x"}, {"-context-limit", "-5"},
	} {
		if _, _, err := runArgs(t, args...); err == nil {
			t.Errorf("%v must fail", args)
		}
	}
}

func TestRunConfigErrors(t *testing.T) {
	e := newCLIEnv(t)
	if _, _, err := runArgs(t, "-config", filepath.Join(e.root, "missing.yaml"), "-prompt", "x"); err == nil {
		t.Error("missing explicit config must fail")
	}
	if _, _, err := runArgs(t, "-mode", "bogus", "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Errorf("bad mode = %v", err)
	}

	e.writeAgent(t, "provider: fake\nmodel: m1\npruner: {provider: nope, model: p}\n")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "pruner") {
		t.Errorf("bad pruner = %v", err)
	}

	e.writePrefs(t, `{"provider":"nope","model":"m1","browser":false,"mentor":false}`)
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil {
		t.Error("unknown provider must fail")
	}

	e.writeAgent(t, "")
	_ = os.Remove(filepath.Join(e.userDir, "models.json"))
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "add provider: and model:") {
		t.Errorf("no model = %v", err)
	}

	e.writeFile(t, filepath.Join(e.userDir, "axon.yaml"), "provider: fake\nmodel: m1\nbogus_field: 1\n")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || strings.Contains(err.Error(), "axon setup") {
		t.Errorf("invalid axon config = %v", err)
	}
	_ = os.Remove(filepath.Join(e.userDir, "axon.yaml"))
	t.Setenv("LLM_PROVIDER", "fake")
	t.Setenv("LLM_MODEL", "m1")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "axon setup") {
		t.Errorf("missing axon config = %v", err)
	}
}

func TestRunOncePrintsTheAnswer(t *testing.T) {
	e := newCLIEnv(t)
	e.writeAgent(t,
		"provider: fake\nmodel: m1\ncontext_limit: 50000\npruner: {model: m2, models: [old]}\n")
	e.writePrefs(t, `{"provider":"fake","model":"m2","reasoning_effort":"high","browser":false,"mentor":false}`)
	out, stderr, err := runArgs(t, "-prompt", "hello", "-mode", "agile")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, stderr)
	}
	if !strings.Contains(out, "ok") {
		t.Errorf("stdout = %q", out)
	}
	if !strings.Contains(stderr, "trace:") || !strings.Contains(stderr, "ignored") {
		t.Errorf("stderr = %q", stderr)
	}
	if _, _, err := runArgs(t, "-prompt", "hello", "-context-limit", "0"); err != nil {
		t.Errorf("-context-limit 0: %v", err)
	}
}

// "Never use tabs", said once in one terminal, holds in every later one and for
// voice and phone, which read the same file.
func TestWhatIsSaidInATerminalIsKnownEverywhere(t *testing.T) {
	e := newCLIEnv(t)
	var later string
	told := false
	e.llm.reply = func(_ int, body map[string]any) []string {
		if body["tools"] == nil { // naming the session
			return []string{textChunk("ok"), usageChunk(10, 2)}
		}
		if !told {
			told = true
			return []string{toolChunk("c1", "update_dossier", `{"category":"preferences_and_rules","key":"indent","value":"never tabs"}`), usageChunk(10, 2)}
		}
		b, _ := json.Marshal(body["messages"])
		later = string(b)
		return []string{textChunk("ok"), usageChunk(10, 2)}
	}
	for _, say := range []string{"never use tabs", "write a function"} {
		if _, _, err := runArgs(t, "-prompt", say); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(later, "- indent: never tabs") {
		t.Error("the next terminal did not know")
	}
	if got := persona.LoadDossier(known(), voiceDir()).FormatPrompt(); !strings.Contains(got, "never tabs") {
		t.Errorf("voice does not know: %s", got)
	}
}

// A terminal that is already at work hears what is told to voice or the phone,
// and is told nothing when nothing was said.
func TestAnOpenTerminalHearsWhatIsSaidElsewhere(t *testing.T) {
	e := newCLIEnv(t)
	persona.LoadDossier(known(), voiceDir()).Upsert("preferences", "font", "Inter")
	var seen []string
	e.llm.reply = func(_ int, body map[string]any) []string {
		if body["tools"] == nil {
			return []string{textChunk("ok"), usageChunk(10, 2)}
		}
		b, _ := json.Marshal(body["messages"])
		seen = append(seen, string(b))
		if len(seen) == 1 {
			elsewhere := persona.LoadDossier(known(), voiceDir())
			elsewhere.Upsert("preferences", "indent", "never tabs")
			elsewhere.Remove("preferences", "font")
			return []string{toolChunk("c1", "bash", `{"command":"true"}`), usageChunk(10, 2)}
		}
		return []string{textChunk("ok"), usageChunk(10, 2)}
	}
	if _, _, err := runArgs(t, "-prompt", "write a function"); err != nil {
		t.Fatal(err)
	}
	if len(seen) < 2 {
		t.Fatalf("%d requests", len(seen))
	}
	if strings.Contains(seen[0], "since you started") {
		t.Error("told of news when there was none")
	}
	if !strings.Contains(seen[1], "- indent: never tabs") || !strings.Contains(seen[1], "- font: no longer true") {
		t.Errorf("it did not hear: %s", seen[1][max(0, len(seen[1])-600):])
	}
}

func TestRunRoutesOpenRouterModels(t *testing.T) {
	e := newCLIEnv(t)
	e.writeAxon(t, e.llm.srv.URL+"/openrouter.ai")
	var sent map[string]any
	e.llm.reply = func(_ int, body map[string]any) []string {
		sent = body
		return []string{textChunk("ok"), usageChunk(1, 1)}
	}
	e.writePrefs(t, `{"model":"m1","route":"tag-a","browser":false,"mentor":false}`)
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("run: %v\n%s", err, stderr)
	}
	if p, _ := sent["provider"].(map[string]any); p == nil {
		t.Errorf("route not forwarded: %v", sent)
	}
}

func TestRunOnceReportsModelFailureAndIgnoresInterrupt(t *testing.T) {
	e := newCLIEnv(t)
	e.llm.srv.Config.Handler = nil
	e.llm.srv.Close()
	if _, _, err := runArgs(t, "-prompt", "hi"); err == nil {
		t.Error("an unreachable model must fail the run")
	}

	old := onceContext
	t.Cleanup(func() { onceContext = old })
	onceContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, func() {}
	}
	if _, _, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Errorf("an interrupted run is not an error: %v", err)
	}
}

func TestRunTraceDisabledWhenCacheUnwritable(t *testing.T) {
	e := newCLIEnv(t)
	blocker := filepath.Join(e.root, "cachefile")
	t.Setenv("LOCALAPPDATA", blocker)
	t.Setenv("XDG_CACHE_HOME", blocker)
	cache, err := os.UserCacheDir() // on a Mac it is always under HOME
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cache), 0o755); err != nil {
		t.Fatal(err)
	}
	e.writeFile(t, cache, "")
	_, stderr, err := runArgs(t, "-prompt", "hi")
	if err != nil || !strings.Contains(stderr, "trace log disabled") {
		t.Errorf("stderr = %q, err = %v", stderr, err)
	}
}

func TestRunEditorAndACPModesExitOnEOF(t *testing.T) {
	newCLIEnv(t)
	emptyStdin(t)
	out, _, err := runArgs(t, "-stdio")
	if err != nil || !strings.Contains(out, `"type":"ready"`) {
		t.Errorf("-stdio = %q, %v", out, err)
	}
	if _, _, err := runArgs(t, "-acp"); err != nil {
		t.Errorf("-acp: %v", err)
	}
}

func TestRunInteractiveWiresTheUI(t *testing.T) {
	e := newCLIEnv(t)
	old := runUI
	t.Cleanup(func() { runUI = old })
	var got ui.Options
	runUI = func(ctx context.Context, b *ui.Bridge, o ui.Options) error {
		got = o
		o.OnModelChanged("fake", "m2")
		o.OnPrunerChanged("fake", "m1")
		o.OnExplorerChanged("fake", "m1")
		return nil
	}
	if _, stderr, err := runArgs(t); err != nil {
		t.Fatalf("interactive: %v\n%s", err, stderr)
	}
	if got.OnBusy == nil {
		t.Error("the terminal never says it is busy")
	}
	if got.Agent == nil || got.ModelName != "m1" {
		t.Errorf("options = %+v", got)
	}
	data, _ := os.ReadFile(filepath.Join(e.userDir, "axon.yaml"))
	if !strings.Contains(string(data), "model: m2") || !strings.Contains(string(data), "explorer") {
		t.Errorf("choices not saved:\n%s", data)
	}

	runUI = func(context.Context, *ui.Bridge, ui.Options) error { return errors.New("tty") }
	if _, _, err := runArgs(t); err == nil {
		t.Error("UI error must surface")
	}
}

func TestNewAgentAttachesDiscoveredAndConfiguredBridges(t *testing.T) {
	e := newCLIEnv(t)
	e.installFakeBrowser(t)
	e.writePrefs(t, `{"browser":true,"mentor":true,"maximizer":true}`)
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("discovered bridges: %v\n%s", err, stderr)
	}

	node := filepath.Join(e.bin, "node")
	if _, err := os.Stat(node + ".exe"); err == nil {
		node += ".exe"
	}
	e.writeAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n"+
		"  b: {command: '"+node+"', args: [chrome-devtools, --mode=browser]}\n"+
		"  m: {command: '"+node+"', args: [mentor-bridge.cjs, --mode=mentor]}\n")
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("configured bridges: %v\n%s", err, stderr)
	}

	e.writeAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n  x: {command: '"+filepath.Join(e.root, "nope")+"'}\n")
	if _, _, err := runArgs(t, "-prompt", "hi"); err == nil {
		t.Error("an MCP server that cannot start must fail")
	}
}

func TestMainExitsNonZeroOnError(t *testing.T) {
	newCLIEnv(t)
	oldExit, oldArgs, oldFlags := exit, os.Args, flag.CommandLine
	t.Cleanup(func() { exit, os.Args, flag.CommandLine = oldExit, oldArgs, oldFlags })
	code := -1
	exit = func(c int) { code = c }
	os.Args = []string{"axon", "-stdio", "-acp"}
	flag.CommandLine = flag.NewFlagSet("axon", flag.ContinueOnError)
	captureStdout(t, main)
	if code != 1 {
		t.Errorf("exit code = %d", code)
	}
}

func TestMaxIterationsFromEnv(t *testing.T) {
	t.Setenv("AXON_MAX_ITERATIONS", "")
	t.Setenv("AXON_MAX_ITERATIONS", "7")
	if maxIterationsFromEnv() != 7 {
		t.Error("AXON_MAX_ITERATIONS")
	}
	t.Setenv("AXON_MAX_ITERATIONS", "x")
	if maxIterationsFromEnv() != 400 {
		t.Error("default")
	}
}
