package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
)

// Modes change how the agent works, not what it can do. The default mode is
// the careful engineer of DefaultSystemPrompt. Agile mode trades deliberation
// for speed: a lean prompt with a strict five-line thinking format and low
// reasoning effort, so the model decides in a few lines and acts.
const (
	modeDefault = "default"
	modeAgile   = "agile"
)

// resolveMode picks the mode: the -mode flag, then AXON_MODE (or the older CORTEX_MODE), then the
// "mode" saved in models.json.
func resolveMode(flagValue string) string {
	for _, v := range []string{flagValue, os.Getenv("AXON_MODE"), os.Getenv("CORTEX_MODE"), prefsMode()} {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			return v
		}
	}
	return modeDefault
}

func prefsMode() string {
	dir := config.UserDir()
	if dir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "models.json"))
	if err != nil {
		return ""
	}
	var p struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(data, &p)
	return p.Mode
}

// applyMode adjusts the prompt and runtime settings for mode. A custom system
// prompt from the config is kept; agile mode then only adds its thinking
// format. An effort set in the config is kept too.
func applyMode(cfg *config.Config, settings *axon.Settings, mode string) error {
	switch mode {
	case modeDefault:
		modeResultNote = ""
		return nil
	case modeAgile:
		if cfg.SystemPrompt == "" || cfg.SystemPrompt == config.DefaultSystemPrompt {
			cfg.SystemPrompt = config.AgileSystemPrompt
		} else {
			cfg.SystemPrompt += "\n\n" + agileThinking()
		}
		if settings.Model.ReasoningEffort == "" {
			settings.Model.ReasoningEffort = "low"
		}
		modeResultNote = agileResultNote
		return nil
	default:
		return fmt.Errorf("unknown mode %q: use %s or %s", mode, modeDefault, modeAgile)
	}
}

// modeResultNote is appended to every tool result (axon Config.ResultNote).
// Small models drift from a system prompt within a few turns; a one-line
// reminder next to each result keeps them on the format.
var modeResultNote string

const agileResultNote = "\n\n[agile: think in at most 5 lines (GOAL / KNOW / NEXT / CHECK). Same result twice means change approach, never retry. Act, don't deliberate.]"

// agileThinking is the thinking-format section of the agile prompt, for
// configs that bring their own role text.
func agileThinking() string {
	return promptSection(config.AgileSystemPrompt, "# Thinking format", "# Moves")
}

// promptSection is p from the heading from up to the heading to, or "" when
// either is missing.
func promptSection(p, from, to string) string {
	start := strings.Index(p, from)
	end := strings.Index(p, to)
	if start < 0 || end < start {
		return ""
	}
	return strings.TrimSpace(p[start:end])
}
