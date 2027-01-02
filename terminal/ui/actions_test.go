package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp/view"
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

	agent := newFake()
	agent.state.Model = "anthropic/claude-sonnet-4"
	agent.state.ModelControls = []view.ModelControl{
		{Key: "web_search", Kind: view.ControlBool, Label: "Web search", Command: "/web", Badge: "web"},
		{Key: "exclude_reasoning", Kind: view.ControlBool, Label: "Hide thinking", Command: "/hide-thinking"},
		{Key: "verbosity", Kind: view.ControlChoice, Label: "Verbosity", Command: "/verbosity", Choices: []view.ControlOption{{Value: "low", Label: "low"}, {Value: "high", Label: "high"}}},
		{Key: "provider_sort", Kind: view.ControlChoice, Label: "Sort", Command: "/sort", Choices: []view.ControlOption{{Value: "price", Label: "price"}, {Value: "throughput", Label: "throughput"}}},
		{Key: "provider_zdr", Kind: view.ControlBool, Label: "ZDR", Command: "/zdr", Badge: "zdr"},
		{Key: "middle_out", Kind: view.ControlBool, Label: "Middle out", Command: "/middleout"},
	}
	savedTheme := ""
	m := New(Options{Agent: agent, Context: context.Background(),
		SaveTheme: func(theme string) error { savedTheme = theme; return nil }})

	run := func(cmd string) {
		t.Helper()
		res := runCommandWithControls(agent, m.state.ModelControls, cmd)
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
	if m.state.ReasoningEffort != "high" {
		t.Fatalf("think = %q, want high", m.state.ReasoningEffort)
	}

	run("/web on")
	if m.state.ModelOptions["web_search"] != true {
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
	if !m.state.Mentor || m.state.MentorSite != "claude" {
		t.Fatalf("brother = (%v, %q), want (true, claude)", m.state.Mentor, m.state.MentorSite)
	}

	run("/brother strict on")
	if !m.state.Maximizer {
		t.Fatalf("strict council = %v, want true", m.state.Maximizer)
	}

	run("/browser on")
	if !m.state.Browser {
		t.Fatalf("browser = %v, want true", m.state.Browser)
	}

	run("/limit 128k")
	if m.state.ContextLimit != 128000 {
		t.Fatalf("limit = %d, want 128000", m.state.ContextLimit)
	}

	run("/compact aggressive")
	if m.state.PruneMode != view.PruneExtreme {
		t.Fatalf("prune mode = %q, want extreme", m.state.PruneMode)
	}

	run("/route anthropic")
	if m.state.Route != "anthropic" {
		t.Fatalf("route = %q, want anthropic", m.state.Route)
	}

	run("/fav")
	if len(m.state.Favorites) != 1 || m.state.Favorites[0] != "anthropic/claude-sonnet-4" {
		t.Fatalf("favorites = %q", m.state.Favorites)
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
	snap, _ := agent.Context()
	if ctxOut := renderContextSnapshot(snap, 100); !strings.Contains(ctxOut, "CONTEXT INSPECTOR") {
		t.Errorf("unexpected context snapshot: %s", ctxOut)
	}
	planOut := renderPlan(nil, []view.Todo{{Content: "step one", Status: "completed"}, {Content: "step two", Status: "in_progress"}}, 100)
	if !strings.Contains(planOut, "step one") || !strings.Contains(planOut, "step two") {
		t.Errorf("unexpected plan output: %s", planOut)
	}
}

func TestCustomPlugControlWorksWithoutUIChanges(t *testing.T) {
	agent := newFake()
	agent.state.ModelControls = []view.ModelControl{{
		Key: "magic_turbo", Kind: view.ControlBool, Label: "Magic turbo", Help: "enable made-up plug button",
		Command: "/magic-turbo", Badge: "turbo", BadgeStyle: "on",
	}}
	m := modelOf(agent)

	helpRes := runCommandWithControls(agent, m.state.ModelControls, "/help")
	if !strings.Contains(helpRes.Notice, "/magic-turbo") {
		t.Fatalf("/help missing plug command /magic-turbo:\n%s", helpRes.Notice)
	}

	res := runCommandWithControls(agent, m.state.ModelControls, "/magic-turbo on")
	if res.Err != nil {
		t.Fatalf("/magic-turbo on failed: %v", res.Err)
	}
	updated, _ := m.applyCommand(res)
	m = updated.(Model)
	if agent.state.ModelOptions["magic_turbo"] != true {
		t.Fatalf("the agent was not told magic_turbo=true: %+v", agent.state.ModelOptions)
	}
	if !strings.Contains(m.statusLine(), "turbo") {
		t.Fatalf("statusLine missing plug badge turbo: %s", m.statusLine())
	}
	if !strings.Contains(renderStatusDashboard(m), "magic turbo") {
		t.Fatalf("dashboard missing magic turbo: %s", renderStatusDashboard(m))
	}
}
