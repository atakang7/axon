package axon

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/runtime/internal/datadir"
)

// config.go no longer resolves settings — axon.yaml does — so what is left to
// test here is where state lands and how the tool caps are projected. Both are
// the kind of thing that breaks silently: a wrong session path does not error,
// it just loses your conversation.

// ---------------------------------------------------------------------------
// Where state lands
// ---------------------------------------------------------------------------

// Background logs are keyed by PID because shells never outlive the process
// that spawned them; a fresh run must not adopt a previous run's log files.
func TestBackgroundLogDirIsPIDScoped(t *testing.T) {
	cfg := SessionConfig{DataDir: t.TempDir()}

	a := cfg.BackgroundLogDir(111)
	b := cfg.BackgroundLogDir(222)

	if a == b {
		t.Fatalf("log dir did not vary with pid: %q", a)
	}
	if !strings.HasSuffix(a, "111") {
		t.Fatalf("BackgroundLogDir(111) = %q, want a path ending in 111", a)
	}
}

func TestDefaultDataDirFollowsXDG(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/xdg/data")

	if got := datadir.Default(); got != filepath.Join("/xdg/data", "agent") {
		t.Fatalf("datadir.Default() = %q, want it under XDG_DATA_HOME", got)
	}
}

// ---------------------------------------------------------------------------
// Tool caps
// ---------------------------------------------------------------------------

// The projection from the nested config into the flat caps is pure plumbing,
// which is exactly why it is worth a test: a field wired to the wrong source
// compiles, runs, and quietly applies the wrong limit.
func TestToolsConfigProjectsEveryCap(t *testing.T) {
	tools := ToolsConfig{
		Read: ReadConfig{Lines: 11, MaxBytes: 12},
		Exec: ExecConfig{
			Timeout:      Duration(13 * time.Second),
			MaxTimeout:   Duration(14 * time.Second),
			OutputBytes:  15,
			TailLines:    16,
			MaxTailLines: 17,
			KillGrace:    Duration(18 * time.Second),
		},
		BashOutput: BashOutputConfig{MaxBytes: 19},
		Search: SearchConfig{
			Timeout:     Duration(20 * time.Second),
			MaxMatches:  21,
			OutputBytes: 22,
		},
	}

	want := Limits{
		ReadLines:          11,
		ReadMaxBytes:       12,
		ExecTimeout:        13 * time.Second,
		ExecMaxTimeout:     14 * time.Second,
		ExecOutputBytes:    15,
		ExecTailLines:      16,
		ExecMaxTailLines:   17,
		ExecKillGrace:      18 * time.Second,
		BashOutputMaxBytes: 19,
		SearchTimeout:      20 * time.Second,
		SearchMaxMatches:   21,
		SearchOutputBytes:  22,
	}

	if got := tools.limits(); got != want {
		t.Fatalf("limits() = %+v, want %+v", got, want)
	}
}

// DefaultLimits is what every tool falls back to, so it must be fully
// populated. A zero cap here is not "unlimited" — it is a tool that returns
// nothing.
func TestDefaultLimitsAreAllSet(t *testing.T) {
	l := DefaultLimits()

	checks := map[string]int{
		"ReadLines":          l.ReadLines,
		"ReadMaxBytes":       l.ReadMaxBytes,
		"ExecOutputBytes":    l.ExecOutputBytes,
		"ExecTailLines":      l.ExecTailLines,
		"ExecMaxTailLines":   l.ExecMaxTailLines,
		"BashOutputMaxBytes": l.BashOutputMaxBytes,
		"SearchMaxMatches":   l.SearchMaxMatches,
		"SearchOutputBytes":  l.SearchOutputBytes,
	}
	for name, v := range checks {
		if v <= 0 {
			t.Errorf("DefaultLimits().%s = %d, want a positive cap", name, v)
		}
	}

	durations := map[string]time.Duration{
		"ExecTimeout":    l.ExecTimeout,
		"ExecMaxTimeout": l.ExecMaxTimeout,
		"ExecKillGrace":  l.ExecKillGrace,
		"SearchTimeout":  l.SearchTimeout,
	}
	for name, v := range durations {
		if v <= 0 {
			t.Errorf("DefaultLimits().%s = %s, want a positive duration", name, v)
		}
	}

	if l.ExecTimeout > l.ExecMaxTimeout {
		t.Errorf("default ExecTimeout (%s) exceeds ExecMaxTimeout (%s)", l.ExecTimeout, l.ExecMaxTimeout)
	}
	if l.ExecTailLines > l.ExecMaxTailLines {
		t.Errorf("default ExecTailLines (%d) exceeds ExecMaxTailLines (%d)", l.ExecTailLines, l.ExecMaxTailLines)
	}
}

func TestStringTrimsWhitespace(t *testing.T) {
	t.Setenv("AXON_TEST_STRING", "  spaced  ")

	if got := String("AXON_TEST_STRING"); got != "spaced" {
		t.Fatalf("String() = %q, want it trimmed", got)
	}
}
