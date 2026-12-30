package ui

import (
	"fmt"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

// CatalogItem is one selectable model from either the local config or the
// OpenRouter model catalog.
type CatalogItem struct {
	Provider        string
	ID              string
	Name            string
	Context         int
	PromptPrice     float64 // USD per token
	CompletionPrice float64 // USD per token
	Tools           bool
	Vision          bool
	Favorite        bool
	Free            bool
}

// RouteOption is one OpenRouter provider endpoint for the current model.
type RouteOption struct {
	Tag             string
	ProviderName    string
	Context         int
	PromptPrice     float64
	CompletionPrice float64
	Throughput      float64
	LatencyMs       float64
	Current         bool
}

// OpenRouterOpts carries partial updates to OpenRouter inference controls.
// Nil pointer fields are left unchanged.
type OpenRouterOpts struct {
	ReasoningEffort  *string
	ExcludeReasoning *bool
	WebSearch        *bool
	Verbosity        *string
	Temperature      *float64
	ClearTemp        bool
	ProviderSort     *string
	ProviderZDR      *bool
	MiddleOut        *bool
}

// UIState holds the live Axon UI preferences mirrored in the TUI status line,
// dashboard, and interactive controls.
type UIState struct {
	Provider         string
	Route            string
	OpenRouter       bool
	ReasoningEffort  string
	ExcludeReasoning bool
	WebSearch        bool
	Verbosity        string
	Temperature      *float64
	ProviderSort     string
	ProviderZDR      bool
	MiddleOut        bool
	Browser          bool
	BrowserAvailable bool
	Mentor           bool
	MentorSite       string
	Maximizer        bool
	MentorAvailable  bool
	Theme            string
	Favorites        []string
}

// pickerKind identifies which interactive list picker is currently open.
type pickerKind int

const (
	pickerNone pickerKind = iota
	pickerModel
	pickerPruner
	pickerExplorer
	pickerSession
	pickerRoute
	pickerThink
	pickerBrother
	pickerLimit
	pickerCompact
	pickerTheme
)

// choiceItem is a generic selectable row for TUI pickers (think, brother,
// limit, compact, route, theme).
type choiceItem struct {
	value string
	title string
	desc  string
}

func (i choiceItem) Title() string       { return i.title }
func (i choiceItem) Description() string { return i.desc }
func (i choiceItem) FilterValue() string { return i.title + " " + i.value + " " + i.desc }

func thinkPickerItems(current string) []list.Item {
	levels := []struct{ val, label, desc string }{
		{"", "default", "Use model/config default reasoning"},
		{"none", "none", "Disable reasoning tokens"},
		{"minimal", "minimal", "Fastest, lightest reasoning"},
		{"low", "low", "Short thinking for straightforward edits"},
		{"medium", "medium", "Balanced reasoning depth"},
		{"high", "high", "Deep reasoning for complex debugging"},
		{"xhigh", "xhigh", "Extra-high reasoning budget"},
		{"max", "max", "Maximum reasoning budget"},
	}
	items := make([]list.Item, 0, len(levels))
	for _, l := range levels {
		title := l.label
		if current == l.val {
			title = "● " + title
		}
		items = append(items, choiceItem{value: l.val, title: title, desc: l.desc})
	}
	return items
}

func brotherPickerItems(enabled bool, site string, maximizer bool) []list.Item {
	if site == "" {
		site = "chatgpt"
	}
	rows := []struct {
		val, title, desc string
		active           bool
	}{
		{"off", "Off", "Disable Brother / Mentor LLM", !enabled},
		{"chatgpt", "ChatGPT", "Use ChatGPT Web as Brother LLM", enabled && site == "chatgpt"},
		{"claude", "Claude", "Use Claude Web as Brother LLM", enabled && site == "claude"},
		{"gemini", "Gemini", "Use Gemini Web as Brother LLM", enabled && site == "gemini"},
		{"strict-toggle", "Strict Council (3-Judge Maximizer): " + onOff(maximizer), "Toggle parallel 3-judge verification on every step", maximizer},
	}
	items := make([]list.Item, 0, len(rows))
	for _, r := range rows {
		title := r.title
		if r.active {
			title = "● " + title
		}
		items = append(items, choiceItem{value: r.val, title: title, desc: r.desc})
	}
	return items
}

func limitPickerItems(current int, unlimited bool) []list.Item {
	presets := []struct {
		val, title, desc string
		match            bool
	}{
		{"0", "Unlimited", "No request ceiling — auto-compact disabled", unlimited || current == 0},
		{"64000", "64K tokens", "Tight budget for fast, low-cost turns", !unlimited && current == 64000},
		{"128000", "128K tokens", "Balanced coding window", !unlimited && current == 128000},
		{"200000", "200K tokens", "Large context window", !unlimited && current == 200000},
		{"400000", "400K tokens", "Extra-large context window", !unlimited && current == 400000},
	}
	items := make([]list.Item, 0, len(presets))
	for _, p := range presets {
		title := p.title
		if p.match {
			title = "● " + title
		}
		items = append(items, choiceItem{value: p.val, title: title, desc: p.desc})
	}
	return items
}

func compactPickerItems(current axon.PruneMode) []list.Item {
	modes := []struct {
		mode  axon.PruneMode
		title string
		desc  string
	}{
		{axon.PruneExtreme, "Aggressive · 20K", "Compact early at 20K tokens for lowest cost"},
		{axon.PruneModerate, "Balanced · 32K", "Default checkpoint cadence at 32K tokens"},
		{axon.PruneLow, "Relaxed · 48K", "Keep longer raw history before compacting at 48K tokens"},
	}
	items := make([]list.Item, 0, len(modes))
	for _, m := range modes {
		title := m.title
		if current == m.mode {
			title = "● " + title
		}
		items = append(items, choiceItem{value: string(m.mode), title: title, desc: m.desc})
	}
	return items
}

func themePickerItems(current string) []list.Item {
	themes := Themes()
	items := make([]list.Item, 0, len(themes))
	for _, t := range themes {
		title := t.Name + " — " + t.Tagline
		if t.Name == current {
			title = "● " + title
		}
		items = append(items, choiceItem{value: t.Name, title: title, desc: t.Description})
	}
	return items
}

func routePickerItems(routes []RouteOption, currentRoute string) []list.Item {
	items := make([]list.Item, 0, len(routes)+1)
	autoTitle := "Auto (OpenRouter default)"
	if currentRoute == "" {
		autoTitle = "● " + autoTitle
	}
	items = append(items, choiceItem{value: "", title: autoTitle, desc: "Let OpenRouter choose the best provider"})
	for _, r := range routes {
		title := r.Tag
		if r.ProviderName != "" && !strings.EqualFold(r.ProviderName, r.Tag) {
			title = fmt.Sprintf("%s (%s)", r.Tag, r.ProviderName)
		}
		if r.Current || (currentRoute != "" && strings.EqualFold(currentRoute, r.Tag)) {
			title = "● " + title
		}
		var parts []string
		if r.PromptPrice > 0 || r.CompletionPrice > 0 {
			parts = append(parts, fmt.Sprintf("$%.2f/$%.2f per 1M", r.PromptPrice*1e6, r.CompletionPrice*1e6))
		}
		if r.Context > 0 {
			parts = append(parts, compactCount(r.Context)+" ctx")
		}
		if r.Throughput > 0 {
			parts = append(parts, fmt.Sprintf("%.0f tok/s", r.Throughput))
		}
		if r.LatencyMs > 0 {
			parts = append(parts, fmt.Sprintf("%.0fms", r.LatencyMs))
		}
		items = append(items, choiceItem{value: r.Tag, title: title, desc: strings.Join(parts, " · ")})
	}
	return items
}

func catalogToPickerItems(items []CatalogItem, configured axon.Settings, freeOnly bool) []list.Item {
	if len(items) == 0 {
		return modelPickerItems(configured, "")
	}
	out := make([]list.Item, 0, len(items))
	for _, c := range items {
		if freeOnly && !c.Free {
			continue
		}
		var desc []string
		if c.Provider != "" {
			desc = append(desc, c.Provider)
		}
		if c.Free {
			desc = append(desc, "free")
		} else if c.PromptPrice > 0 || c.CompletionPrice > 0 {
			desc = append(desc, fmt.Sprintf("$%.2f/$%.2f/1M", c.PromptPrice*1e6, c.CompletionPrice*1e6))
		}
		if c.Context > 0 {
			desc = append(desc, compactCount(c.Context))
		}
		if c.Vision {
			desc = append(desc, "vision")
		}
		if c.Tools {
			desc = append(desc, "tools")
		}
		out = append(out, modelItem{
			provider: c.Provider,
			model:    c.ID,
			desc:     strings.Join(desc, " · "),
			favorite: c.Favorite,
		})
	}
	return out
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func pruneModeLabel(mode axon.PruneMode) string {
	switch mode {
	case axon.PruneExtreme:
		return "Aggressive · 20K"
	case axon.PruneLow:
		return "Relaxed · 48K"
	default:
		return "Balanced · 32K"
	}
}

func parsePruneMode(arg string) (axon.PruneMode, bool) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "aggressive", "extreme", "20k", "fast":
		return axon.PruneExtreme, true
	case "balanced", "moderate", "32k", "default":
		return axon.PruneModerate, true
	case "relaxed", "low", "48k":
		return axon.PruneLow, true
	default:
		return "", false
	}
}

func parseOnOff(arg string, current bool) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "toggle":
		return !current, true
	case "on", "true", "1", "yes", "enable":
		return true, true
	case "off", "false", "0", "no", "disable":
		return false, true
	default:
		return false, false
	}
}

// ---------------------------------------------------------------------------
// Rich color-coded panel renderers
// ---------------------------------------------------------------------------

func kvLine(k, v string, valStyle func(string) string) string {
	return indent + styleKey.Render(fmt.Sprintf("%-18s", k)) + " " + valStyle(v)
}

// renderStatusDashboard prints a compact, color-coded overview of all Axon
// controls and session telemetry (mirroring Axon UI's settings + right sidebar).
func renderStatusDashboard(m Model) string {
	var lines []string
	lines = append(lines, indent+styleHeading.Render("AXON STATUS & CONTROLS"))

	modelLabel := m.modelName
	if m.state.Provider != "" {
		modelLabel = m.state.Provider + "/" + m.modelName
	}
	lines = append(lines, kvLine("Model", modelLabel, func(s string) string { return styleStatusModel.Render(s) }))

	route := orDefault(m.state.Route, "auto (OpenRouter default)")
	lines = append(lines, kvLine("Route", route, func(s string) string { return styleStatusRoute.Render(s) }))

	think := orDefault(m.state.ReasoningEffort, "default")
	lines = append(lines, kvLine("Thinking", think, func(s string) string {
		if m.state.ReasoningEffort != "" && m.state.ReasoningEffort != "none" {
			return styleBadgeInfo.Render(s)
		}
		return styleVal.Render(s)
	}))

	webStr := onOff(m.state.WebSearch)
	lines = append(lines, kvLine("Web search", webStr, func(s string) string {
		if m.state.WebSearch {
			return styleBadgeOn.Render(s)
		}
		return styleKey.Render(s)
	}))

	var orExtras []string
	if m.state.ExcludeReasoning {
		orExtras = append(orExtras, "hide-thinking")
	}
	if m.state.Verbosity != "" {
		orExtras = append(orExtras, "verbosity="+m.state.Verbosity)
	}
	if m.state.Temperature != nil {
		orExtras = append(orExtras, fmt.Sprintf("temp=%.2g", *m.state.Temperature))
	}
	if m.state.ProviderSort != "" {
		orExtras = append(orExtras, "sort="+m.state.ProviderSort)
	}
	if m.state.ProviderZDR {
		orExtras = append(orExtras, "zdr")
	}
	if m.state.MiddleOut {
		orExtras = append(orExtras, "middle-out")
	}
	if len(orExtras) == 0 {
		orExtras = append(orExtras, "defaults")
	}
	lines = append(lines, kvLine("OpenRouter opts", strings.Join(orExtras, " · "), func(s string) string { return styleVal.Render(s) }))

	brotherStr := "off"
	if m.state.Mentor {
		brotherStr = orDefault(m.state.MentorSite, "chatgpt")
		if m.state.Maximizer {
			brotherStr += " + strict council"
		}
	}
	lines = append(lines, kvLine("Brother LLM", brotherStr, func(s string) string {
		if m.state.Mentor {
			return stylePruner.Render(s)
		}
		return styleKey.Render(s)
	}))

	lines = append(lines, kvLine("Browser MCP", onOff(m.state.Browser), func(s string) string {
		if m.state.Browser {
			return styleBadgeOn.Render(s)
		}
		return styleKey.Render(s)
	}))

	lim := m.settings.Model.Limit()
	limitStr := "Unlimited"
	if !lim.Unlimited && lim.Resolved() > 0 {
		limitStr = compactCount(lim.Resolved())
	}
	lines = append(lines, kvLine("Context limit", limitStr, func(s string) string { return styleVal.Render(s) }))

	compactStr := pruneModeLabel(m.settings.Pruner.Mode)
	if lim.Unlimited {
		compactStr += " (paused while unlimited)"
	}
	lines = append(lines, kvLine("Auto-compact", compactStr, func(s string) string { return stylePruner.Render(s) }))

	lines = append(lines, kvLine("Checkpoint model", orDefault(m.prunerName, "main model"), func(s string) string { return styleVal.Render(s) }))
	lines = append(lines, kvLine("Explorer model", orDefault(m.explorerName, "off"), func(s string) string { return styleVal.Render(s) }))
	lines = append(lines, kvLine("Theme", ActiveTheme(), func(s string) string { return styleHeading.Render(s) }))

	if m.agent != nil && m.agent.Session() != nil {
		s := m.agent.Session()
		usageSummary := fmt.Sprintf("turn %d · %s↑ %s↓", s.Turn, compactCount(m.usage.prompt), compactCount(m.usage.completion))
		if m.usage.prompt > 0 && m.usage.cached > 0 {
			pct := (m.usage.cached * 100) / m.usage.prompt
			usageSummary += fmt.Sprintf(" · %d%% cache", pct)
		}
		if m.usage.cost > 0 {
			usageSummary += fmt.Sprintf(" · $%.4f", m.usage.cost)
		}
		lines = append(lines, kvLine("Session", usageSummary, func(s string) string { return styleStatusCost.Render(s) }))
	}

	return strings.Join(lines, "\n")
}

// renderContextSnapshot formats agent.ContextSnapshot() into a readable,
// color-coded audit view.
func renderContextSnapshot(snap axon.ContextSnapshot, width int) string {
	var lines []string
	lines = append(lines, indent+styleHeading.Render("CONTEXT INSPECTOR"))

	budget := fmt.Sprintf("%s tokens", compactCount(snap.Tokens))
	if snap.Unlimited || snap.Limit <= 0 {
		budget += " / Unlimited"
	} else {
		pct := (snap.Tokens * 100) / snap.Limit
		budget += fmt.Sprintf(" / %s (%d%%)", compactCount(snap.Limit), pct)
	}
	if snap.Tools > 0 {
		budget += fmt.Sprintf(" · tools %s", compactCount(snap.Tools))
	}
	if snap.Trigger > 0 && !snap.Unlimited {
		budget += fmt.Sprintf(" · compact @ %s", compactCount(snap.Trigger))
	}
	if len(snap.Checkpoints) > 0 {
		budget += fmt.Sprintf(" · %d checkpoints", len(snap.Checkpoints))
	}
	lines = append(lines, indent+styleVal.Render(budget))

	if len(snap.Blocks) > 0 {
		lines = append(lines, indent+styleKey.Render(fmt.Sprintf("Active blocks (%d):", len(snap.Blocks))))
		maxShow := 24
		start := 0
		if len(snap.Blocks) > maxShow {
			start = len(snap.Blocks) - maxShow
			lines = append(lines, indent+styleStatus.Render(fmt.Sprintf("  … %d earlier blocks omitted …", start)))
		}
		for _, b := range snap.Blocks[start:] {
			id := orDefault(b.ID, "—")
			label := b.Role
			if b.Tool != "" {
				label += ":" + b.Tool
			}
			stateStyled := styleBadgeOn.Render(b.State)
			if b.State == "trimmed" || b.State == "folded" || b.State == "history" {
				stateStyled = stylePruner.Render(b.State)
			} else if b.State == "system" || b.State == "state" {
				stateStyled = styleBadgeInfo.Render(b.State)
			}
			row := fmt.Sprintf("  %-5s %-22s %s  %s",
				styleKey.Render(id),
				styleToolName.Render(truncate(label, 22)),
				stateStyled,
				styleStatus.Render(compactCount(b.Tokens)+"t"),
			)
			lines = append(lines, indent+row)
		}
	}

	if len(snap.Outside) > 0 {
		lines = append(lines, indent+stylePruner.Render(fmt.Sprintf("Parked / outside (%d blocks):", len(snap.Outside))))
		limit := len(snap.Outside)
		if limit > 10 {
			limit = 10
		}
		for _, b := range snap.Outside[:limit] {
			row := fmt.Sprintf("  %-5s %-18s %s  (%s)",
				styleKey.Render(orDefault(b.ID, "—")),
				styleStatus.Render(truncate(orDefault(b.Tool, b.Role), 18)),
				styleBadgeWarn.Render(b.State),
				styleStatus.Render(compactCount(b.Tokens)+"t"),
			)
			lines = append(lines, indent+row)
		}
		if len(snap.Outside) > limit {
			lines = append(lines, indent+styleStatus.Render(fmt.Sprintf("  … +%d more parked blocks", len(snap.Outside)-limit)))
		}
	}

	_ = width
	return strings.Join(lines, "\n")
}

// renderPlan formats the active goal, criteria, and todo list.
func renderPlan(goal *axon.GoalView, todos []axon.Todo, width int) string {
	var lines []string
	if goal != nil {
		lines = append(lines, indent+styleHeading.Render("ACTIVE GOAL"))
		if goal.Intent != "" {
			lines = append(lines, indent+styleAssistant.Render(truncate(goal.Intent, textWidth(width, len(indent)))))
		}
		for _, c := range goal.Criteria {
			glyph := styleStatus.Render(glyphPlanTodo)
			switch c.State {
			case "met", "verified":
				glyph = styleToolOK.Render(glyphOK)
			case "failed":
				glyph = styleToolBad.Render(glyphBad)
			}
			lines = append(lines, indent+" "+glyph+" "+styleToolArgs.Render(c.Text))
		}
	}

	if len(todos) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, indent+stylePlan.Render("PLAN"))
		for _, t := range todos {
			switch t.Status {
			case "completed":
				lines = append(lines, indent+" "+styleToolOK.Render(glyphOK)+" "+styleStatus.Render(t.Content))
			case "in_progress":
				lines = append(lines, indent+" "+stylePlan.Render(glyphPlanNow)+" "+styleVal.Render(t.Content))
			default:
				lines = append(lines, indent+" "+styleKey.Render(glyphPlanTodo)+" "+styleToolArgs.Render(t.Content))
			}
		}
	}

	if len(lines) == 0 {
		return renderNotice("no active goal or plan yet", width)
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// Axon UI parity actions & picker handlers
// ---------------------------------------------------------------------------

func parseTokenCount(arg string) (int, error) {
	s := strings.ToLower(strings.TrimSpace(arg))
	if s == "unlimited" || s == "none" || s == "off" || s == "0" {
		return 0, nil
	}
	mult := 1
	if strings.HasSuffix(s, "k") {
		mult = 1000
		s = strings.TrimSuffix(s, "k")
	} else if strings.HasSuffix(s, "m") {
		mult = 1000000
		s = strings.TrimSuffix(s, "m")
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil || n < 0 {
		return 0, fmt.Errorf("invalid token limit %q (try 128k, 200k, or unlimited)", arg)
	}
	return n * mult, nil
}

func (m *Model) applyOpenRouterOpts(opts OpenRouterOpts) error {
	if m.onOpenRouterOptsChanged != nil {
		updated, err := m.onOpenRouterOptsChanged(opts)
		if err != nil {
			return err
		}
		m.settings = updated
	} else {
		if opts.ReasoningEffort != nil {
			m.settings.Model.ReasoningEffort = *opts.ReasoningEffort
		}
		if opts.ExcludeReasoning != nil {
			m.settings.Model.ExcludeReasoning = *opts.ExcludeReasoning
		}
		if opts.WebSearch != nil {
			m.settings.Model.WebSearch = *opts.WebSearch
		}
		if opts.Verbosity != nil {
			m.settings.Model.Verbosity = *opts.Verbosity
		}
		if opts.ClearTemp {
			m.settings.Model.Temperature = nil
		} else if opts.Temperature != nil {
			v := *opts.Temperature
			m.settings.Model.Temperature = &v
		}
		if opts.ProviderSort != nil {
			m.settings.Model.ProviderSort = *opts.ProviderSort
		}
		if opts.ProviderZDR != nil {
			m.settings.Model.ProviderZDR = *opts.ProviderZDR
		}
		if opts.MiddleOut != nil {
			m.settings.Model.MiddleOut = *opts.MiddleOut
		}
		if m.agent != nil && m.state.Provider != "" && m.modelName != "" {
			if client, err := m.settings.NewFreeFirstClient(m.state.Provider, m.modelName); err == nil {
				m.agent.SetModel(client)
			}
		}
	}
	if opts.ReasoningEffort != nil {
		m.state.ReasoningEffort = *opts.ReasoningEffort
	}
	if opts.ExcludeReasoning != nil {
		m.state.ExcludeReasoning = *opts.ExcludeReasoning
	}
	if opts.WebSearch != nil {
		m.state.WebSearch = *opts.WebSearch
	}
	if opts.Verbosity != nil {
		m.state.Verbosity = *opts.Verbosity
	}
	if opts.ClearTemp {
		m.state.Temperature = nil
	} else if opts.Temperature != nil {
		v := *opts.Temperature
		m.state.Temperature = &v
	}
	if opts.ProviderSort != nil {
		m.state.ProviderSort = *opts.ProviderSort
	}
	if opts.ProviderZDR != nil {
		m.state.ProviderZDR = *opts.ProviderZDR
	}
	if opts.MiddleOut != nil {
		m.state.MiddleOut = *opts.MiddleOut
	}
	return nil
}

func (m Model) applyAction(action, arg string) (Model, tea.Cmd) {
	switch action {
	case "status":
		return m, tea.Println(renderStatusDashboard(m))

	case "context":
		if m.agent == nil {
			return m, tea.Println(renderError("no active agent", m.width))
		}
		return m, tea.Println(renderContextSnapshot(m.agent.ContextSnapshot(), m.width))

	case "plan":
		if m.agent == nil || m.agent.Session() == nil {
			return m, tea.Println(renderNotice("no active session", m.width))
		}
		s := m.agent.Session()
		return m, tea.Println(renderPlan(s.ActiveGoalView(), s.Todos, m.width))

	case "theme":
		if arg == "" {
			m.picker.SetItems(themePickerItems(ActiveTheme()))
			m.picker.Title = "Select TUI Theme (8 palettes)"
			m.activePicker = pickerTheme
			return m, nil
		}
		if strings.EqualFold(arg, "list") || strings.EqualFold(arg, "preview") || strings.EqualFold(arg, "show") {
			return m, tea.Println(RenderThemeShowcase())
		}
		return m.selectTheme(arg)

	case "fav":
		target := strings.TrimSpace(arg)
		if target == "" {
			target = m.modelName
		}
		currentlyFav := false
		for _, f := range m.state.Favorites {
			if f == target {
				currentlyFav = true
				break
			}
		}
		nextFav := !currentlyFav
		if m.onFavoriteChanged != nil {
			if err := m.onFavoriteChanged(target, nextFav); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
		}
		out := m.state.Favorites[:0:0]
		for _, f := range m.state.Favorites {
			if f != target {
				out = append(out, f)
			}
		}
		if nextFav {
			out = append(out, target)
			m.state.Favorites = out
			return m, tea.Println(renderNotice(glyphStar+" starred "+target, m.width))
		}
		m.state.Favorites = out
		return m, tea.Println(renderNotice("removed favorite "+target, m.width))

	case "route":
		if arg != "" {
			route := strings.TrimSpace(arg)
			if strings.EqualFold(route, "auto") || strings.EqualFold(route, "default") {
				route = ""
			}
			return m.selectRoute(route)
		}
		if m.fetchEndpoints == nil {
			return m, tea.Println(renderNotice("provider routes are only available with OpenRouter", m.width))
		}
		eps, err := m.fetchEndpoints(m.turnCtx, m.modelName)
		if err != nil {
			return m, tea.Println(renderError("could not load endpoints: "+err.Error(), m.width))
		}
		m.picker.SetItems(routePickerItems(eps, m.state.Route))
		m.picker.Title = "Select Provider Route (" + m.modelName + ")"
		m.activePicker = pickerRoute
		return m, nil

	case "think":
		if arg == "" {
			m.picker.SetItems(thinkPickerItems(m.state.ReasoningEffort))
			m.picker.Title = "Select Reasoning Effort"
			m.activePicker = pickerThink
			return m, nil
		}
		level := strings.ToLower(strings.TrimSpace(arg))
		if level == "default" {
			level = ""
		}
		switch level {
		case "", "none", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			return m, tea.Println(renderError("invalid reasoning effort "+arg+" (use default, none, minimal, low, medium, high, xhigh, max)", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{ReasoningEffort: &level}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("thinking effort: "+orDefault(level, "default"), m.width))

	case "web":
		next, ok := parseOnOff(arg, m.state.WebSearch)
		if !ok {
			return m, tea.Println(renderError("use /web on or /web off", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{WebSearch: &next}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("OpenRouter web search: "+onOff(next), m.width))

	case "hide-thinking":
		next, ok := parseOnOff(arg, m.state.ExcludeReasoning)
		if !ok {
			return m, tea.Println(renderError("use /hide-thinking on or /hide-thinking off", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{ExcludeReasoning: &next}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("exclude reasoning tokens: "+onOff(next), m.width))

	case "verbosity":
		v := strings.ToLower(strings.TrimSpace(arg))
		if v == "" {
			return m, tea.Println(renderNotice("verbosity: "+orDefault(m.state.Verbosity, "default")+" (set with /verbosity default|low|medium|high|max)", m.width))
		}
		if v == "default" {
			v = ""
		}
		switch v {
		case "", "low", "medium", "high", "max":
		default:
			return m, tea.Println(renderError("invalid verbosity "+arg+" (use default, low, medium, high, max)", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{Verbosity: &v}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("verbosity: "+orDefault(v, "default"), m.width))

	case "temp":
		s := strings.ToLower(strings.TrimSpace(arg))
		if s == "" {
			cur := "default"
			if m.state.Temperature != nil {
				cur = fmt.Sprintf("%.2g", *m.state.Temperature)
			}
			return m, tea.Println(renderNotice("temperature: "+cur+" (set with /temp 0.0-2.0 or /temp default)", m.width))
		}
		if s == "default" || s == "clear" || s == "off" {
			if err := m.applyOpenRouterOpts(OpenRouterOpts{ClearTemp: true}); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
			return m, tea.Println(renderNotice("temperature: default", m.width))
		}
		var val float64
		if _, err := fmt.Sscanf(s, "%f", &val); err != nil || val < 0 || val > 2 {
			return m, tea.Println(renderError("temperature must be between 0.0 and 2.0 (or default)", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{Temperature: &val}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice(fmt.Sprintf("temperature: %.2g", val), m.width))

	case "sort":
		v := strings.ToLower(strings.TrimSpace(arg))
		if v == "" {
			return m, tea.Println(renderNotice("provider sort: "+orDefault(m.state.ProviderSort, "default")+" (set with /sort default|price|throughput|latency)", m.width))
		}
		if v == "default" {
			v = ""
		}
		switch v {
		case "", "price", "throughput", "latency":
		default:
			return m, tea.Println(renderError("invalid provider sort "+arg+" (use default, price, throughput, latency)", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{ProviderSort: &v}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("provider sort: "+orDefault(v, "default"), m.width))

	case "zdr":
		next, ok := parseOnOff(arg, m.state.ProviderZDR)
		if !ok {
			return m, tea.Println(renderError("use /zdr on or /zdr off", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{ProviderZDR: &next}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("Zero Data Retention (ZDR): "+onOff(next), m.width))

	case "middleout":
		next, ok := parseOnOff(arg, m.state.MiddleOut)
		if !ok {
			return m, tea.Println(renderError("use /middleout on or /middleout off", m.width))
		}
		if err := m.applyOpenRouterOpts(OpenRouterOpts{MiddleOut: &next}); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m, tea.Println(renderNotice("OpenRouter middle-out compression: "+onOff(next), m.width))

	case "brother":
		if arg == "" {
			m.picker.SetItems(brotherPickerItems(m.state.Mentor, m.state.MentorSite, m.state.Maximizer))
			m.picker.Title = "Select Brother LLM / Council"
			m.activePicker = pickerBrother
			return m, nil
		}
		return m.selectBrother(arg)

	case "browser":
		next, ok := parseOnOff(arg, m.state.Browser)
		if !ok {
			return m, tea.Println(renderError("use /browser on or /browser off", m.width))
		}
		if m.onBrowserChanged != nil {
			if err := m.onBrowserChanged(next); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
		}
		m.state.Browser = next
		return m, tea.Println(renderNotice("Chrome DevTools MCP browser: "+onOff(next)+" (takes effect on next session)", m.width))

	case "limit":
		if arg == "" {
			lim := m.settings.Model.Limit()
			m.picker.SetItems(limitPickerItems(lim.Resolved(), lim.Unlimited))
			m.picker.Title = "Select Context Limit"
			m.activePicker = pickerLimit
			return m, nil
		}
		tokens, err := parseTokenCount(arg)
		if err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		return m.selectContextLimit(tokens)

	case "compact":
		if arg == "" {
			m.picker.SetItems(compactPickerItems(m.settings.Pruner.Mode))
			m.picker.Title = "Select Auto-Compact Frequency"
			m.activePicker = pickerCompact
			return m, nil
		}
		mode, ok := parsePruneMode(arg)
		if !ok {
			return m, tea.Println(renderError("invalid compact mode "+arg+" (use aggressive, balanced, or relaxed)", m.width))
		}
		return m.selectCompactMode(mode)
	}
	return m, nil
}

func (m Model) selectTheme(name string) (Model, tea.Cmd) {
	resolved := ApplyTheme(name)
	m.state.Theme = resolved
	m.input.FocusedStyle = inputStyle()
	m.input.BlurredStyle = inputStyle()
	m.spinner.Style = styleSpinner
	if m.onThemeChanged != nil {
		if err := m.onThemeChanged(resolved); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
	}
	banner := indent + styleBanner.Render("THEME: "+strings.ToUpper(resolved)) + " " +
		styleBadgeInfo.Render("accent") + " " +
		styleBadgeOn.Render("ok") + " " +
		styleBadgeWarn.Render("warn") + " " +
		styleBadgePruner.Render("brother") + " " +
		styleStatus.Render("(/theme list to compare all 8)")
	return m, tea.Println(banner)
}

func (m Model) selectRoute(route string) (Model, tea.Cmd) {
	if m.onRouteChanged != nil {
		updated, err := m.onRouteChanged(route)
		if err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
		m.settings = updated
	}
	m.state.Route = route
	return m, tea.Println(renderNotice("provider route: "+orDefault(route, "auto (OpenRouter default)"), m.width))
}

func (m Model) selectBrother(arg string) (Model, tea.Cmd) {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(arg)))
	if len(fields) == 0 {
		return m, nil
	}
	switch fields[0] {
	case "off", "none", "disable":
		if m.onMentorChanged != nil {
			if err := m.onMentorChanged(false, m.state.MentorSite, nil); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
		}
		m.state.Mentor = false
		return m, tea.Println(renderNotice("Brother LLM: off", m.width))
	case "chatgpt", "claude", "gemini":
		site := fields[0]
		if m.onMentorChanged != nil {
			if err := m.onMentorChanged(true, site, nil); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
		}
		m.state.Mentor = true
		m.state.MentorSite = site
		return m, tea.Println(renderNotice("Brother LLM: "+site, m.width))
	case "strict", "council", "maximizer", "strict-toggle":
		sub := ""
		if len(fields) > 1 {
			sub = fields[1]
		}
		next, ok := parseOnOff(sub, m.state.Maximizer)
		if !ok {
			return m, tea.Println(renderError("use /brother strict on|off", m.width))
		}
		if m.onMentorChanged != nil {
			if err := m.onMentorChanged(m.state.Mentor, m.state.MentorSite, &next); err != nil {
				return m, tea.Println(renderError(err.Error(), m.width))
			}
		}
		m.state.Maximizer = next
		return m, tea.Println(renderNotice("Strict Council (3-judge maximizer): "+onOff(next), m.width))
	default:
		return m, tea.Println(renderError("unknown brother option "+arg+" (use off, chatgpt, claude, gemini, or strict)", m.width))
	}
}

func (m Model) selectContextLimit(tokens int) (Model, tea.Cmd) {
	if m.onContextLimitChanged != nil {
		if err := m.onContextLimitChanged(tokens); err != nil {
			return m, tea.Println(renderError(err.Error(), m.width))
		}
	}
	if m.agent != nil {
		m.agent.SetContextLimit(tokens)
	}
	limit := tokens
	m.settings.Model.ContextLimit = &limit
	if tokens == 0 {
		return m, tea.Println(renderNotice("context limit: Unlimited (auto-compact paused)", m.width))
	}
	return m, tea.Println(renderNotice("context limit: "+compactCount(tokens)+" tokens", m.width))
}

func (m Model) selectCompactMode(mode axon.PruneMode) (Model, tea.Cmd) {
	if m.agent != nil {
		m.agent.SetPruneMode(mode)
	}
	m.settings.Pruner.Mode = mode
	note := "auto-compact: " + pruneModeLabel(mode)
	if m.settings.Model.Limit().Unlimited {
		note += " (paused while context limit is Unlimited)"
	}
	return m, tea.Println(renderNotice(note, m.width))
}

func (m *Model) applyPickerChoice(kind pickerKind, c choiceItem) string {
	switch kind {
	case pickerTheme:
		resolved := ApplyTheme(c.value)
		m.state.Theme = resolved
		m.input.FocusedStyle = inputStyle()
		m.input.BlurredStyle = inputStyle()
		m.spinner.Style = styleSpinner
		if m.onThemeChanged != nil {
			if err := m.onThemeChanged(resolved); err != nil {
				return "theme error: " + err.Error()
			}
		}
		return "theme: " + resolved

	case pickerRoute:
		if m.onRouteChanged != nil {
			updated, err := m.onRouteChanged(c.value)
			if err != nil {
				return "route not changed: " + err.Error()
			}
			m.settings = updated
		}
		m.state.Route = c.value
		return "provider route: " + orDefault(c.value, "auto (OpenRouter default)")

	case pickerThink:
		val := c.value
		if err := m.applyOpenRouterOpts(OpenRouterOpts{ReasoningEffort: &val}); err != nil {
			return "thinking not changed: " + err.Error()
		}
		return "thinking effort: " + orDefault(val, "default")

	case pickerBrother:
		if c.value == "strict-toggle" {
			next := !m.state.Maximizer
			if m.onMentorChanged != nil {
				if err := m.onMentorChanged(m.state.Mentor, m.state.MentorSite, &next); err != nil {
					return "council error: " + err.Error()
				}
			}
			m.state.Maximizer = next
			return "Strict Council: " + onOff(next)
		}
		if c.value == "off" {
			if m.onMentorChanged != nil {
				if err := m.onMentorChanged(false, m.state.MentorSite, nil); err != nil {
					return "brother error: " + err.Error()
				}
			}
			m.state.Mentor = false
			return "Brother LLM: off"
		}
		if m.onMentorChanged != nil {
			if err := m.onMentorChanged(true, c.value, nil); err != nil {
				return "brother error: " + err.Error()
			}
		}
		m.state.Mentor = true
		m.state.MentorSite = c.value
		return "Brother LLM: " + c.value

	case pickerLimit:
		tokens, err := parseTokenCount(c.value)
		if err != nil {
			return err.Error()
		}
		if m.onContextLimitChanged != nil {
			if err := m.onContextLimitChanged(tokens); err != nil {
				return "context limit error: " + err.Error()
			}
		}
		if m.agent != nil {
			m.agent.SetContextLimit(tokens)
		}
		limit := tokens
		m.settings.Model.ContextLimit = &limit
		if tokens == 0 {
			return "context limit: Unlimited (auto-compact paused)"
		}
		return "context limit: " + compactCount(tokens) + " tokens"

	case pickerCompact:
		mode := axon.PruneMode(c.value)
		if m.agent != nil {
			m.agent.SetPruneMode(mode)
		}
		m.settings.Pruner.Mode = mode
		return "auto-compact: " + pruneModeLabel(mode)
	}
	return ""
}
