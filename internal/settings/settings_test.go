package settings

import (
	"strings"
	"testing"
)

func TestSettingsModelLimitAndTrigger(t *testing.T) {
	// nil ContextLimit -> default DefaultContextLimit
	s := Settings{}.WithDefaults()
	lim := s.Model.Limit()
	if lim.Unlimited || lim.Resolved() != DefaultContextLimit {
		t.Fatalf("default Model.Limit = %+v, want %d", lim, DefaultContextLimit)
	}
	if !lim.Allows(DefaultContextLimit) || lim.Allows(DefaultContextLimit+1) {
		t.Fatalf("Allows boundary mismatch for %+v", lim)
	}

	// Explicit 0 -> Unlimited
	zero := 0
	s0 := Settings{Model: ModelConfig{ContextLimit: &zero}}.WithDefaults()
	lim0 := s0.Model.Limit()
	if !lim0.Unlimited || lim0.Resolved() != 0 || !lim0.Allows(10_000_000) {
		t.Fatalf("zero ContextLimit should be unlimited: %+v", lim0)
	}
	if lim0.String() != "unlimited" {
		t.Fatalf("unlimited String = %q", lim0.String())
	}
	if trig := s0.Pruner.Trigger(lim0); trig != 0 {
		t.Fatalf("unlimited trigger = %d, want 0", trig)
	}

	// Small positive ContextLimit must not integer-divide to 0 (which means no
	// trigger at all), which is why the trigger the runtime reads is the safe one.
	small := 10
	sSmall := Settings{Model: ModelConfig{ContextLimit: &small}}.WithDefaults()
	if trig := sSmall.Pruner.SafeTrigger(sSmall.Model.Limit()); trig < 1 {
		t.Fatalf("small limit trigger = %d, want >= 1", trig)
	}

	// Mode ordering: Extreme < Moderate < Low
	big := 100000
	limBig := Settings{Model: ModelConfig{ContextLimit: &big}}.WithDefaults().Model.Limit()
	tExt := (PrunerSettings{Mode: PruneExtreme}).Trigger(limBig)
	tMod := (PrunerSettings{Mode: PruneModerate}).Trigger(limBig)
	tLow := (PrunerSettings{Mode: PruneLow}).Trigger(limBig)
	if !(tExt < tMod && tMod < tLow) {
		t.Fatalf("expected Extreme(%d) < Moderate(%d) < Low(%d)", tExt, tMod, tLow)
	}

	// TriggerTokens overrides mode/limit
	if got := (PrunerSettings{TriggerTokens: 12345}).Trigger(lim0); got != 12345 {
		t.Fatalf("TriggerTokens override = %d, want 12345", got)
	}
}

func TestSettingsWithRoutePreservesVisionAndImmutability(t *testing.T) {
	vTrue := true
	base := Settings{
		Providers: map[string]Endpoint{
			"openrouter": {
				BaseURL: "https://openrouter.ai/api/v1",
				APIKey:  "k",
				Models: map[string]ModelOptions{
					"anthropic/claude-sonnet": {Vision: &vTrue, Route: "anthropic"},
				},
			},
		},
	}

	routed := base.WithRoute("openrouter", "anthropic/claude-sonnet", "amazon-bedrock")
	got := routed.Providers["openrouter"].Models["anthropic/claude-sonnet"]
	if got.Route != "amazon-bedrock" {
		t.Fatalf("route = %q, want amazon-bedrock", got.Route)
	}
	if got.Vision == nil || !*got.Vision {
		t.Fatalf("WithRoute wiped Vision field: %+v", got)
	}
	// Original settings must remain untouched
	if orig := base.Providers["openrouter"].Models["anthropic/claude-sonnet"].Route; orig != "anthropic" {
		t.Fatalf("receiver mutated: orig route = %q", orig)
	}
	// Unknown endpoint is a no-op
	same := base.WithRoute("missing", "m", "r")
	if len(same.Providers) != 1 {
		t.Fatalf("unknown endpoint altered providers")
	}
}

func TestIsOpenRouterCaseAndPort(t *testing.T) {
	for _, u := range []string{
		"https://openrouter.ai/api/v1",
		"https://OPENROUTER.AI/api/v1",
		"https://openrouter.ai:443/api/v1",
	} {
		if !isOpenRouter(u) {
			t.Errorf("isOpenRouter(%q) = false, want true", u)
		}
	}
	for _, u := range []string{
		"https://api.openai.com/v1",
		"https://notopenrouter.ai/api/v1",
		"://bad-url",
	} {
		if isOpenRouter(u) {
			t.Errorf("isOpenRouter(%q) = true, want false", u)
		}
	}
}

func TestSettingsProviderResolution(t *testing.T) {
	s := Settings{
		Providers: map[string]Endpoint{
			"openrouter": {BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or"},
			"custom": {
				BaseURL: "https://api.example.com/v1",
				APIKey:  "sk-c",
				Models:  map[string]ModelOptions{"m1": {}},
			},
		},
	}
	// OpenRouter allows unlisted models
	p, err := s.Provider("openrouter", "deepseek/deepseek-v3")
	if err != nil || p.Model != "deepseek/deepseek-v3" {
		t.Fatalf("openrouter unlisted model failed: %+v, %v", p, err)
	}
	// Non-OpenRouter rejects unlisted model when Models map is non-empty
	if _, err := s.Provider("custom", "unlisted"); err == nil {
		t.Fatalf("expected error for unlisted model on custom endpoint")
	}
	// Unknown provider errors
	if _, err := s.Provider("nope", "m1"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("expected unknown provider error, got %v", err)
	}
}
