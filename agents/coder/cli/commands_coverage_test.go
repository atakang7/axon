package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

// worldEnv is a CLI env whose world root holds alpha (go module with a
// README name), beta, and seven projects that share the package name
// "common".
func worldEnv(t *testing.T) *hosttest.Env {
	t.Helper()
	e := hosttest.New(t)
	root := filepath.Join(e.Root, "projects")
	e.WriteFile(t, filepath.Join(root, "alpha", "go.mod"), "module example.com/alphamod\n\ngo 1.22\n")
	e.WriteFile(t, filepath.Join(root, "alpha", "README.md"), "# Alpha Engine\n\nAlpha does things.\n")
	e.WriteFile(t, filepath.Join(root, "beta", "package.json"), `{"name":"beta"}`)
	for i := 1; i <= 7; i++ {
		e.WriteFile(t, filepath.Join(root, fmt.Sprintf("svc%d", i), "package.json"), `{"name":"common"}`)
	}
	yaml := filepath.Join(e.UserDir, "axon.yaml")
	b, err := os.ReadFile(yaml)
	if err != nil {
		t.Fatal(err)
	}
	e.WriteFile(t, yaml, string(b)+fmt.Sprintf("world:\n  roots: [%q]\n", root))
	return e
}

func breakSettings(t *testing.T, e *hosttest.Env) {
	t.Helper()
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), "providers: [\n")
}

func failWorld(t *testing.T) {
	t.Helper()
	old := buildWorld
	buildWorld = func(axon.WorldSettings, string) (*axon.World, error) { return nil, errors.New("world down") }
	t.Cleanup(func() { buildWorld = old })
}

func TestWorldCmdListsAndFinds(t *testing.T) {
	worldEnv(t)
	out, _ := hosttest.Output(t, func() {
		if err := worldCmd(nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "project:alpha") || !strings.Contains(out, "Alpha Engine") {
		t.Errorf("list = %q", out)
	}
	out, _ = hosttest.Output(t, func() {
		if err := worldCmd([]string{"common"}); err != nil {
			t.Error(err)
		}
	})
	if n := strings.Count(out, " via "); n != 5 {
		t.Errorf("matches printed = %d, want the first 5:\n%s", n, out)
	}

	failWorld(t)
	if err := worldCmd(nil); err == nil || !strings.Contains(err.Error(), "world down") {
		t.Errorf("world failure = %v", err)
	}
}

func TestWorldAndContextCmdSettingsError(t *testing.T) {
	e := hosttest.New(t)
	breakSettings(t, e)
	if err := worldCmd(nil); err == nil {
		t.Error("world: bad settings must fail")
	}
	if err := contextCmd([]string{"hi"}); err == nil {
		t.Error("context: bad settings must fail")
	}
}

func TestContextCmd(t *testing.T) {
	e := worldEnv(t)
	if err := contextCmd([]string{"-nope"}); err == nil {
		t.Error("bad flag must fail")
	}
	out, _ := hosttest.Output(t, func() {
		if err := contextCmd([]string{"-v", "-focus", "beta,project:alpha", "fix", "the", "alpha", "engine"}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, `"alpha engine" confident`) || !strings.Contains(out, "score") || !strings.Contains(out, "tokens") {
		t.Errorf("verbose context = %q", out)
	}
	out, _ = hosttest.Output(t, func() {
		if err := contextCmd(nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "(nothing to load)") {
		t.Errorf("empty message = %q", out)
	}

	// Without a configured memory path the default store is used.
	t.Setenv("AXON_MEMORY", "")
	if err := contextCmd([]string{"hello"}); err != nil {
		t.Error(err)
	}

	failWorld(t)
	if err := contextCmd([]string{"x"}); err == nil {
		t.Error("world failure must surface")
	}
	_ = e
}

func TestStatsDefaultPathEdges(t *testing.T) {
	e := hosttest.New(t)
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	trace := filepath.Join(cache, "axon", "trace")
	e.WriteFile(t, filepath.Join(trace, "notes.txt"), "x")
	_ = os.MkdirAll(filepath.Join(trace, "dir.jsonl"), 0o755)
	if got := statsDefaultPath(); got != "" {
		t.Errorf("no trace yet = %q", got)
	}
	e.WriteFile(t, filepath.Join(trace, "run.jsonl"), "")
	if got := statsDefaultPath(); filepath.Base(got) != "run.jsonl" {
		t.Errorf("newest = %q", got)
	}

	if err := statsCmd([]string{filepath.Join(e.Root, "missing.jsonl")}); err == nil {
		t.Error("missing trace must fail")
	}

	for _, v := range []string{"LOCALAPPDATA", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(v, "")
	}
	if statsDefaultPath() != "" {
		t.Error("no cache dir means no default trace")
	}
	if err := statsCmd(nil); err == nil || !strings.Contains(err.Error(), "no trace found") {
		t.Errorf("stats without trace = %v", err)
	}
}

func TestRenderStatsTiesAndZeroDurations(t *testing.T) {
	s := &axon.TraceSummary{Tools: map[string]axon.ToolStat{
		"b": {Count: 1, TotalDuration: time.Second},
		"a": {Count: 1, TotalDuration: time.Second},
		"z": {Count: 1},
	}}
	out := renderStats(s, "t.jsonl")
	if strings.Index(out, "  a ") > strings.Index(out, "  b ") {
		t.Errorf("ties must sort by name:\n%s", out)
	}
	if statsDur(0) != "0s" || statsDur(-time.Second) != "0s" {
		t.Error("non-positive durations render as 0s")
	}
}

func TestTimemapCmdEdges(t *testing.T) {
	e := hosttest.New(t)
	var opened []string
	old := startCommand
	startCommand = func(c *exec.Cmd) error { opened = append(opened, strings.Join(c.Args, " ")); return nil }
	t.Cleanup(func() { startCommand = old })

	cache, _ := os.UserCacheDir()
	trace := filepath.Join(cache, "axon", "trace")
	_ = os.MkdirAll(trace, 0o755)
	// Defaults: last 30 days, report next to the trace dir, opened.
	if _, _ = hosttest.Output(t, func() {
		if err := timemapCmd(nil); err != nil {
			t.Error(err)
		}
	}); len(opened) != 1 {
		t.Errorf("opened = %v", opened)
	}
	if _, err := os.Stat(filepath.Join(cache, "axon", "timemap.html")); err != nil {
		t.Errorf("default report: %v", err)
	}

	if err := timemapCmd([]string{"-no-open", filepath.Join(e.Root, "missing")}); err == nil {
		t.Error("missing trace dir must fail")
	}
	if err := timemapCmd([]string{"-no-open", "-o", filepath.Join(e.Root, "no", "dir", "x.html"), trace}); err == nil {
		t.Error("unwritable report must fail")
	}
	if err := timemapCmd([]string{"-nope"}); err == nil {
		t.Error("bad flag must fail")
	}

	for _, v := range []string{"LOCALAPPDATA", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(v, "")
	}
	if err := timemapCmd([]string{"-no-open"}); err == nil || !strings.Contains(err.Error(), "no trace dir") {
		t.Errorf("no cache dir = %v", err)
	}
}

func TestBrowserCommand(t *testing.T) {
	for goos, want := range map[string]string{"windows": "rundll32", "darwin": "open", "linux": "xdg-open"} {
		if c := browserCommand(goos, "f.html"); filepath.Base(c.Args[0]) != want || c.Args[len(c.Args)-1] != "f.html" {
			t.Errorf("%s: %v", goos, c.Args)
		}
	}
}
