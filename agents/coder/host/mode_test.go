package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

func TestModeWithNothingSaved(t *testing.T) {
	e := hosttest.New(t)
	_ = os.Remove(filepath.Join(e.UserDir, "models.json"))
	// mode: no models.json, and a prompt without the agile headings.
	if prefsMode() != "" {
		t.Error("no prefs file means no mode")
	}
	if promptSection("abc", "# A", "# B") != "" || promptSection("# B x # A", "# A", "# B") != "" {
		t.Error("missing or reversed headings give no section")
	}
}

func TestApplyModeAgile(t *testing.T) {
	cfg := config.Config{SystemPrompt: config.DefaultSystemPrompt}
	var s axon.Settings
	if err := applyMode(&cfg, &s, modeAgile); err != nil {
		t.Fatal(err)
	}
	if cfg.SystemPrompt != config.AgileSystemPrompt {
		t.Error("agile mode did not switch to the agile prompt")
	}
	if s.Model.ReasoningEffort != "low" {
		t.Errorf("effort = %q, want low", s.Model.ReasoningEffort)
	}
}

func TestApplyModeAgileKeepsCustomPromptAndEffort(t *testing.T) {
	cfg := config.Config{SystemPrompt: "custom role"}
	var s axon.Settings
	s.Model.ReasoningEffort = "medium"
	if err := applyMode(&cfg, &s, modeAgile); err != nil {
		t.Fatal(err)
	}
	p := cfg.SystemPrompt
	if !strings.HasPrefix(p, "custom role") || !strings.Contains(p, "GOAL:") || strings.Contains(p, "# Moves") {
		t.Errorf("custom prompt not kept with only the thinking format added:\n%s", p)
	}
	if s.Model.ReasoningEffort != "medium" {
		t.Error("configured effort was overridden")
	}
}

func TestApplyModeUnknown(t *testing.T) {
	var cfg config.Config
	var s axon.Settings
	if err := applyMode(&cfg, &s, "turbo"); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestResolveModeFlagWins(t *testing.T) {
	t.Setenv("AXON_MODE", "default")
	if got := resolveMode(" Agile "); got != modeAgile {
		t.Errorf("resolveMode = %q", got)
	}
}
