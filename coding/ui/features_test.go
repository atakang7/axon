package ui

import (
	"context"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestThemePalettesAndApply(t *testing.T) {
	t.Cleanup(func() { ApplyTheme("bordeaux") })

	themes := Themes()
	if len(themes) != 8 {
		t.Fatalf("len(Themes()) = %d, want 8", len(themes))
	}
	for _, th := range themes {
		got := ApplyTheme(th.Name)
		if got != th.Name || ActiveTheme() != th.Name {
			t.Fatalf("ApplyTheme(%q) = %q (active=%q)", th.Name, got, ActiveTheme())
		}
	}
	if got := NormalizeTheme("unknown-palette"); got != "bordeaux" {
		t.Fatalf("NormalizeTheme(unknown) = %q, want bordeaux", got)
	}
	if showcase := RenderThemeShowcase(); !strings.Contains(showcase, "bordeaux") || !strings.Contains(showcase, "matcha") || !strings.Contains(showcase, "prussian") {
		t.Fatalf("RenderThemeShowcase missing themes: %s", showcase)
	}
}

func TestAxonUIParityCommands(t *testing.T) {
	t.Cleanup(func() { ApplyTheme("bordeaux") })

	agent, _ := newTestAgent(t, &scriptedModel{}, nil)

	var (
		savedTheme  string
		savedMentor bool
		savedSite   string
		savedMax    bool
		savedBrows  bool
		savedLimit  int
		savedRoute  string
		savedFav    string
		savedFavOn  bool
		lastOpts    OpenRouterOpts
	)

	m := New(Options{
		Agent:     agent,
		Context:   context.Background(),
		ModelName: "anthropic/claude-sonnet-4",
		AgentName: "axon",
		Settings:  axon.Settings{},
		State: UIState{
			Provider:   "openrouter",
			OpenRouter: true,
		},
		FetchEndpoints: func(_ context.Context, _ string) ([]RouteOption, error) {
			return []RouteOption{{Tag: "anthropic", ProviderName: "Anthropic", Context: 200000}}, nil
		},
		OnThemeChanged: func(theme string) error {
			savedTheme = theme
			return nil
		},
		OnMentorChanged: func(on bool, site string, maximizer *bool) error {
			savedMentor = on
			savedSite = site
			if maximizer != nil {
				savedMax = *maximizer
			}
			return nil
		},
		OnBrowserChanged: func(on bool) error {
			savedBrows = on
			return nil
		},
		OnContextLimitChanged: func(tokens int) error {
			savedLimit = tokens
			return nil
		},
		OnRouteChanged: func(route string) (axon.Settings, error) {
			savedRoute = route
			return axon.Settings{}, nil
		},
		OnFavoriteChanged: func(model string, on bool) error {
			savedFav = model
			savedFavOn = on
			return nil
		},
		OnOpenRouterOptsChanged: func(opts OpenRouterOpts) (axon.Settings, error) {
			lastOpts = opts
			return axon.Settings{}, nil
		},
	})

	run := func(cmd string) {
		t.Helper()
		res := runCommand(agent, cmd)
		if res.Err != nil {
			t.Fatalf("%s returned error: %v", cmd, res.Err)
		}
		updated, _ := m.applyCommand(res)
		m = updated.(Model)
	}

	run("/theme matcha")
	if savedTheme != "matcha" || ActiveTheme() != "matcha" {
		t.Fatalf("theme = %q/%q, want matcha", savedTheme, ActiveTheme())
	}

	run("/think high")
	if m.state.ReasoningEffort != "high" || lastOpts.ReasoningEffort == nil || *lastOpts.ReasoningEffort != "high" {
		t.Fatalf("think = %q, want high", m.state.ReasoningEffort)
	}

	run("/web on")
	if !m.state.WebSearch || lastOpts.WebSearch == nil || !*lastOpts.WebSearch {
		t.Fatalf("web = %v, want true", m.state.WebSearch)
	}

	run("/hide-thinking on")
	if !m.state.ExcludeReasoning {
		t.Fatalf("exclude_reasoning = false, want true")
	}

	run("/verbosity high")
	if m.state.Verbosity != "high" {
		t.Fatalf("verbosity = %q, want high", m.state.Verbosity)
	}

	run("/temp 0.4")
	if m.state.Temperature == nil || *m.state.Temperature != 0.4 {
		t.Fatalf("temperature = %v, want 0.4", m.state.Temperature)
	}

	run("/sort throughput")
	if m.state.ProviderSort != "throughput" {
		t.Fatalf("sort = %q, want throughput", m.state.ProviderSort)
	}

	run("/zdr on")
	if !m.state.ProviderZDR {
		t.Fatalf("zdr = false, want true")
	}

	run("/middleout on")
	if !m.state.MiddleOut {
		t.Fatalf("middleout = false, want true")
	}

	run("/brother claude")
	if !savedMentor || savedSite != "claude" || !m.state.Mentor || m.state.MentorSite != "claude" {
		t.Fatalf("brother = (%v, %q), want (true, claude)", savedMentor, savedSite)
	}

	run("/brother strict on")
	if !savedMax || !m.state.Maximizer {
		t.Fatalf("strict council = %v, want true", savedMax)
	}

	run("/browser on")
	if !savedBrows || !m.state.Browser {
		t.Fatalf("browser = %v, want true", savedBrows)
	}

	run("/limit 128k")
	if savedLimit != 128000 {
		t.Fatalf("limit = %d, want 128000", savedLimit)
	}

	run("/compact aggressive")
	if m.settings.Pruner.Mode != axon.PruneExtreme {
		t.Fatalf("prune mode = %q, want extreme", m.settings.Pruner.Mode)
	}

	run("/route anthropic")
	if savedRoute != "anthropic" || m.state.Route != "anthropic" {
		t.Fatalf("route = %q/%q, want anthropic", savedRoute, m.state.Route)
	}

	run("/fav")
	if savedFav != "anthropic/claude-sonnet-4" || !savedFavOn {
		t.Fatalf("fav = (%q, %v), want (anthropic/claude-sonnet-4, true)", savedFav, savedFavOn)
	}

	// Status line should reflect active badges and cache hit %.
	m.usage.prompt = 10000
	m.usage.completion = 500
	m.usage.cached = 8000
	m.usage.lastPrompt = 10000
	m.usage.cost = 0.0123
	sl := m.statusLine()
	for _, want := range []string{"@anthropic", "think:high", "web", "zdr", "brother:claude+council", "chrome", "80% cache", "$0.0123"} {
		if !strings.Contains(sl, want) {
			t.Errorf("statusLine missing %q: %s", want, sl)
		}
	}

	// Dashboard, context inspector, and plan render without panicking.
	if dash := renderStatusDashboard(m); !strings.Contains(dash, "AXON STATUS & CONTROLS") {
		t.Errorf("unexpected status dashboard: %s", dash)
	}
	if ctxOut := renderContextSnapshot(agent.ContextSnapshot(), 100); !strings.Contains(ctxOut, "CONTEXT INSPECTOR") {
		t.Errorf("unexpected context snapshot: %s", ctxOut)
	}
	planOut := renderPlan(nil, []axon.Todo{{Content: "step one", Status: "completed"}, {Content: "step two", Status: "in_progress"}}, 100)
	if !strings.Contains(planOut, "step one") || !strings.Contains(planOut, "step two") {
		t.Errorf("unexpected plan output: %s", planOut)
	}
}
