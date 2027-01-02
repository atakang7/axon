package host

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/config"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

func TestExplorerOnAnUnknownProvider(t *testing.T) {
	hosttest.New(t)
	// side models: an explorer on an unknown provider.
	if _, err := resolveSideModels(config.Config{Provider: "fake", Explorer: config.ExplorerRef{Provider: "ghost", Model: "x"}}, axon.Settings{}); err == nil || !strings.Contains(err.Error(), "explorer x") {
		t.Errorf("explorer error = %v", err)
	}
}

func TestOrProvider(t *testing.T) {
	if got := OrProvider("custom", "fallback"); got != "custom" {
		t.Fatalf("got %q, want custom", got)
	}
	if got := OrProvider("", "fallback"); got != "fallback" {
		t.Fatalf("got %q, want fallback", got)
	}
}

func TestResolveSideModels(t *testing.T) {
	settings := axon.Settings{
		Providers: map[string]axon.Endpoint{
			"openrouter": {BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-test"},
		},
	}.WithDefaults()

	// Explicit pruner + explorer pool
	cfg := config.Config{
		Provider:  "openrouter",
		ModelName: "main-model",
		Pruner:    config.PrunerRef{Model: "pruner-model"},
		Explorer:  config.ExplorerRef{Model: "exp-1", Models: []string{"exp-2"}},
	}
	side, err := resolveSideModels(cfg, settings)
	if err != nil {
		t.Fatalf("resolveSideModels: %v", err)
	}
	if side.pruner == nil {
		t.Fatalf("expected pruner model")
	}
	if len(side.explorers) != 2 {
		t.Fatalf("expected 2 explorers, got %d", len(side.explorers))
	}

	// AXON_NO_EXPLORER=1 disables auto-explorer when Explorer.Model is empty
	t.Setenv("AXON_NO_EXPLORER", "1")
	cfgNoExp := config.Config{
		Provider:  "openrouter",
		ModelName: "main-model",
		Pruner:    config.PrunerRef{Model: "pruner-model"},
	}
	side2, err := resolveSideModels(cfgNoExp, settings)
	if err != nil {
		t.Fatalf("resolveSideModels(no explorer): %v", err)
	}
	if len(side2.explorers) != 0 {
		t.Fatalf("AXON_NO_EXPLORER=1 should disable auto-explorer, got %d", len(side2.explorers))
	}

	// Auto-explorer enabled when AXON_NO_EXPLORER != 1
	t.Setenv("AXON_NO_EXPLORER", "")
	side3, err := resolveSideModels(cfgNoExp, settings)
	if err != nil {
		t.Fatalf("resolveSideModels(auto): %v", err)
	}
	if len(side3.explorers) != 1 {
		t.Fatalf("expected 1 auto-explorer, got %d", len(side3.explorers))
	}

	// Invalid provider propagates error
	badCfg := config.Config{
		Provider: "openrouter",
		Pruner:   config.PrunerRef{Provider: "missing", Model: "m"},
	}
	if _, err := resolveSideModels(badCfg, settings); err == nil {
		t.Fatalf("expected error for unknown pruner provider")
	}
}
