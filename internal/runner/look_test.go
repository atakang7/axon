package runner

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// Whoever only answers a question is started without the means to change
// anything, and gets them back for the work after it.
func TestAQuestionTakesTheToolsAway(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_FAKE_RUNNER_MODE", "auto")
	me := []string{"-test.run=TestHelperFakeRunnerAuto"}
	for name, c := range map[string]struct {
		d          Driver
		look, work string
	}{
		"claude": {&ClaudeDriver{Bin: exe, BaseFolder: t.TempDir(), ExtraArgs: me}, "--tools=Read,Glob,Grep,WebFetch,WebSearch --strict-mcp-config", "--dangerously-skip-permissions"},
		"codex":  {&CodexDriver{Bin: exe, BaseFolder: t.TempDir(), ExtraArgs: me}, `sandbox_mode="read-only" -c mcp_servers.shop.enabled=false`, `sandbox_mode="workspace-write"`},
	} {
		h, err := c.d.Open(context.Background(), control.SpawnSpec{Cwd: t.TempDir()}, "")
		if err != nil {
			t.Fatal(name, err)
		}
		l, ok := h.(control.Looker)
		if !ok {
			t.Fatalf("%s can't just look", name)
		}
		for _, only := range []bool{true, false, true} {
			l.Look(only)
			got, err := h.Step(context.Background(), "why?", func(string) {})
			if err != nil {
				t.Fatal(name, err)
			}
			if strings.Contains(got, c.look) != only || !only && !strings.Contains(got, c.work) {
				t.Errorf("%s, only looking %v: %s", name, only, got)
			}
		}
	}
}
