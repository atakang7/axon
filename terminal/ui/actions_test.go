package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/plug/openrouter"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestThemePalettesAndApply(t *testing.T) {
	t.Cleanup(func() { ApplyTheme("axon") })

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
	if got := NormalizeTheme("unknown-palette"); got != "axon" {
		t.Fatalf("NormalizeTheme(unknown) = %q, want axon", got)
	}
	if showcase := RenderThemeShowcase(); !strings.Contains(showcase, "bordeaux") || !strings.Contains(showcase, "matcha") || !strings.Contains(showcase, "prussian") {
		t.Fatalf("RenderThemeShowcase missing themes: %s", showcase)
	}
}

func TestAxonUIParityCommands(t *testing.T) {
	t.Cleanup(func() { ApplyTheme("axon") })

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
		lastOpts    host.ModelOpts
	)

	m := New(Options{
		Agent:     inHere{agent},
		Context:   context.Background(),
		ModelName: "anthropic/claude-sonnet-4",
		AgentName: "axon",
		Settings:  axon.Settings{},
		State: UIState{
			Provider:      "openrouter",
			OpenRouter:    true,
			ModelControls: openrouter.Default.Controls(),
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
		OnModelOptsChanged: func(opts host.ModelOpts) (axon.Settings, error) {
			lastOpts = opts
			return axon.Settings{}, nil
		},
	})

	run := func(cmd string) {
		t.Helper()
		res := runCommandWithControls(inHere{agent}, m.state.ModelControls, cmd)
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
	if m.state.ModelOptions["web_search"] != true || lastOpts.Options["web_search"] != true {
		t.Fatalf("web = %v, want true", m.state.ModelOptions["web_search"])
	}

	run("/hide-thinking on")
	if m.state.ModelOptions["exclude_reasoning"] != true {
		t.Fatalf("exclude_reasoning = %v, want true", m.state.ModelOptions["exclude_reasoning"])
	}

	run("/verbosity high")
	if m.state.ModelOptions["verbosity"] != "high" {
		t.Fatalf("verbosity = %v, want high", m.state.ModelOptions["verbosity"])
	}

	run("/temp 0.4")
	if m.state.Temperature == nil || *m.state.Temperature != 0.4 {
		t.Fatalf("temperature = %v, want 0.4", m.state.Temperature)
	}

	run("/sort throughput")
	if m.state.ModelOptions["provider_sort"] != "throughput" {
		t.Fatalf("sort = %v, want throughput", m.state.ModelOptions["provider_sort"])
	}

	run("/zdr on")
	if m.state.ModelOptions["provider_zdr"] != true {
		t.Fatalf("zdr = %v, want true", m.state.ModelOptions["provider_zdr"])
	}

	run("/middleout on")
	if m.state.ModelOptions["middle_out"] != true {
		t.Fatalf("middleout = %v, want true", m.state.ModelOptions["middle_out"])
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

func TestCustomPlugControlWorksWithoutUIChanges(t *testing.T) {
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	var gotOpts host.ModelOpts
	m := New(Options{
		Agent:     inHere{agent},
		Context:   context.Background(),
		ModelName: "custom/m1",
		AgentName: "axon",
		State: UIState{
			Provider: "custom",
			ModelControls: []axon.ModelControl{
				{
					Key:        "magic_turbo",
					Kind:       axon.ControlBool,
					Label:      "Magic turbo",
					Help:       "enable made-up plug button",
					Command:    "/magic-turbo",
					Badge:      "turbo",
					BadgeStyle: "on",
				},
			},
		},
		OnModelOptsChanged: func(opts host.ModelOpts) (axon.Settings, error) {
			gotOpts = opts
			return axon.Settings{}, nil
		},
	})

	helpRes := runCommandWithControls(inHere{agent}, m.state.ModelControls, "/help")
	if !strings.Contains(helpRes.Notice, "/magic-turbo") {
		t.Fatalf("/help missing plug command /magic-turbo:\n%s", helpRes.Notice)
	}

	res := runCommandWithControls(inHere{agent}, m.state.ModelControls, "/magic-turbo on")
	if res.Err != nil {
		t.Fatalf("/magic-turbo on failed: %v", res.Err)
	}
	updated, _ := m.applyCommand(res)
	m = updated.(Model)
	if gotOpts.Options["magic_turbo"] != true {
		t.Fatalf("OnModelOptsChanged did not receive magic_turbo=true: %+v", gotOpts)
	}
	if !strings.Contains(m.statusLine(), "turbo") {
		t.Fatalf("statusLine missing plug badge turbo: %s", m.statusLine())
	}
	if !strings.Contains(renderStatusDashboard(m), "magic turbo") {
		t.Fatalf("dashboard missing magic turbo: %s", renderStatusDashboard(m))
	}
}
