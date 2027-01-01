package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
)

// runArgs runs the CLI in-process with args as the command line.
func runArgs(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	oldArgs, oldFlags := os.Args, flag.CommandLine
	t.Cleanup(func() { os.Args, flag.CommandLine = oldArgs, oldFlags })
	os.Args = append([]string{"axon"}, args...)
	flag.CommandLine = flag.NewFlagSet("axon", flag.ContinueOnError)
	flag.CommandLine.SetOutput(os.Stderr)
	stdout, stderr = hosttest.Output(t, func() { err = run() })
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
	hosttest.New(t)
	for _, sub := range []string{"context", "world", "memory", "costmap", "update", "stats", "timemap"} {
		if _, _, err := runArgs(t, sub, "-no-such-flag"); err == nil {
			t.Errorf("%s with a bad flag must fail", sub)
		}
	}
}

func TestRunFlagValidation(t *testing.T) {
	hosttest.New(t)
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
	e := hosttest.New(t)
	if _, _, err := runArgs(t, "-config", filepath.Join(e.Root, "missing.yaml"), "-prompt", "x"); err == nil {
		t.Error("missing explicit config must fail")
	}
	if _, _, err := runArgs(t, "-mode", "bogus", "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "unknown mode") {
		t.Errorf("bad mode = %v", err)
	}

	e.WriteAgent(t, "provider: fake\nmodel: m1\npruner: {provider: nope, model: p}\n")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "pruner") {
		t.Errorf("bad pruner = %v", err)
	}

	e.WritePrefs(t, `{"provider":"nope","model":"m1","browser":false,"mentor":false}`)
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil {
		t.Error("unknown provider must fail")
	}

	e.WriteAgent(t, "")
	_ = os.Remove(filepath.Join(e.UserDir, "models.json"))
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "no model configured") {
		t.Errorf("no model = %v", err)
	}

	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), "provider: fake\nmodel: m1\nbogus_field: 1\n")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || strings.Contains(err.Error(), "needs axon configured") {
		t.Errorf("invalid axon config = %v", err)
	}
	_ = os.Remove(filepath.Join(e.UserDir, "axon.yaml"))
	t.Setenv("LLM_PROVIDER", "fake")
	t.Setenv("LLM_MODEL", "m1")
	if _, _, err := runArgs(t, "-prompt", "x"); err == nil || !strings.Contains(err.Error(), "needs axon configured") {
		t.Errorf("missing axon config = %v", err)
	}
}

func TestRunOncePrintsTheAnswer(t *testing.T) {
	e := hosttest.New(t)
	e.WriteAgent(t,
		"provider: fake\nmodel: m1\ncontext_limit: 50000\npruner: {model: m2, models: [old]}\n")
	e.WritePrefs(t, `{"provider":"fake","model":"m2","reasoning_effort":"high","browser":false,"mentor":false}`)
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

func TestRunRoutesOpenRouterModels(t *testing.T) {
	e := hosttest.New(t)
	e.WriteAxon(t, e.LLM.Srv.URL+"/openrouter.ai")
	var sent map[string]any
	e.LLM.Script(func(_ int, body map[string]any) []string {
		sent = body
		return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(1, 1)}
	})
	e.WritePrefs(t, `{"model":"m1","route":"tag-a","options":{"provider_sort":"price"},"browser":false,"mentor":false}`)
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("run: %v\n%s", err, stderr)
	}
	// A picked provider serves the model alone, whatever else is switched on.
	p, _ := sent["provider"].(map[string]any)
	if only, _ := p["only"].([]any); len(only) != 1 || only[0] != "tag-a" || p["allow_fallbacks"] != false {
		t.Errorf("the picked provider was not pinned: %v", sent["provider"])
	}
}

func TestRunOnceReportsModelFailure(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Srv.Config.Handler = nil
	e.LLM.Srv.Close()
	if _, _, err := runArgs(t, "-prompt", "hi"); err == nil {
		t.Error("an unreachable model must fail the run")
	}
}

func TestRunTraceDisabledWhenCacheUnwritable(t *testing.T) {
	e := hosttest.New(t)
	blocker := filepath.Join(e.Root, "cachefile")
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
	e.WriteFile(t, cache, "")
	_, stderr, err := runArgs(t, "-prompt", "hi")
	if err != nil || !strings.Contains(stderr, "nothing is traced") {
		t.Errorf("stderr = %q, err = %v", stderr, err)
	}
}

func TestRunACPModeExitsOnEOF(t *testing.T) {
	hosttest.New(t)
	emptyStdin(t)
	if out, _, err := runArgs(t, "-stdio"); err != nil || !strings.Contains(out, `"type":"ready"`) {
		t.Errorf("-stdio: %q, %v", out, err)
	}
	if _, _, err := runArgs(t, "-acp"); err != nil {
		t.Errorf("-acp: %v", err)
	}
}

func TestNewAgentAttachesDiscoveredAndConfiguredBridges(t *testing.T) {
	e := hosttest.New(t)
	e.InstallFakeBrowser(t)
	e.WritePrefs(t, `{"browser":true,"mentor":true,"maximizer":true}`)
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("discovered bridges: %v\n%s", err, stderr)
	}

	node := filepath.Join(e.Bin, "node")
	if _, err := os.Stat(node + ".exe"); err == nil {
		node += ".exe"
	}
	e.WriteAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n"+
		"  b: {command: '"+node+"', args: [chrome-devtools, --mode=browser]}\n"+
		"  m: {command: '"+node+"', args: [mentor-bridge.cjs, --mode=mentor]}\n")
	if _, stderr, err := runArgs(t, "-prompt", "hi"); err != nil {
		t.Fatalf("configured bridges: %v\n%s", err, stderr)
	}

	e.WriteAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n  x: {command: '"+filepath.Join(e.Root, "nope")+"'}\n")
	if _, _, err := runArgs(t, "-prompt", "hi"); err == nil {
		t.Error("an MCP server that cannot start must fail")
	}
}

func TestMainExitsNonZeroOnError(t *testing.T) {
	hosttest.New(t)
	oldExit, oldArgs, oldFlags := exit, os.Args, flag.CommandLine
	t.Cleanup(func() { exit, os.Args, flag.CommandLine = oldExit, oldArgs, oldFlags })
	code := -1
	exit = func(c int) { code = c }
	os.Args = []string{"axon", "-stdio", "-acp"}
	flag.CommandLine = flag.NewFlagSet("axon", flag.ContinueOnError)
	hosttest.Output(t, main)
	if code != 1 {
		t.Errorf("exit code = %d", code)
	}
}
