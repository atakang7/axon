package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// A new worker brings its own names: nothing else has to know them.
func TestAWorkerIsFoundByWhatTheUserCallsIt(t *testing.T) {
	bus := NewStandardBus(func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return stubAxonHandle{}, nil
	}, t.TempDir())
	for said, want := range map[string]string{
		"Claude Code": "claude", "claude-code": "claude", " CLAUDE ": "claude", "openai codex": "codex",
		"AGY": "antigravity", "Axon": "axon", "": "", "Gemini": "gemini",
	} {
		if got := bus.Named(said); got != want {
			t.Errorf("%q is %q, want %q", said, got, want)
		}
	}

	mgr := control.NewManager("pc", bus.Factory())
	mgr.SetNames(bus.Named)
	defer mgr.Stop(context.Background(), "all")
	if st, err := mgr.Spawn(t.Context(), control.SpawnSpec{Name: "one", Runner: "Axon!"}); err != nil || st.Runner != "axon" {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := mgr.Spawn(t.Context(), control.SpawnSpec{Name: "two", Runner: "gemini"}); err == nil || !strings.Contains(err.Error(), "axon") {
		t.Fatalf("%v does not say who is here", err)
	}
}
