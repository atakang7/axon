package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	axon "github.com/atakang7/axon/v2/runtime"
)

// ModelOpts carries partial updates to universal model controls (thinking
// effort, temperature) plus opaque plug-defined options.
// Nil pointer fields are left unchanged; nil map entries clear an option.
type ModelOpts struct {
	ReasoningEffort *string
	Temperature     *float64
	ClearTemp       bool
	Options         map[string]any
}

// UIState holds the live Axon UI preferences mirrored in the TUI status line,
// dashboard, and interactive controls. Plug-specific controls arrive from the
// active ModelPlug; the UI keeps no hardcoded list of them.
type UIState struct {
	Provider         string
	Route            string
	OpenRouter       bool
	ReasoningEffort  string
	Temperature      *float64
	ModelControls    []axon.ModelControl
	ModelOptions     map[string]any
	Browser          bool
	BrowserAvailable bool
	Mentor           bool
	MentorSite       string
	Maximizer        bool
	MentorAvailable  bool
	Theme            string
	Favorites        []string
}

// setIf copies a changed option; a nil value means "leave unchanged".
func setIf[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

func (o ModelOpts) setTemperature(dst **float64) {
	if o.ClearTemp {
		*dst = nil
	} else if o.Temperature != nil {
		v := *o.Temperature
		*dst = &v
	}
}

func mergeModelOptions(dst *map[string]any, patch map[string]any) {
	if len(patch) == 0 {
		return
	}
	if *dst == nil {
		*dst = map[string]any{}
	}
	for k, v := range patch {
		if v == nil || v == "" || v == false {
			delete(*dst, k)
		} else {
			(*dst)[k] = v
		}
	}
}

// applyModelOpts applies the changed options to the settings (through the
// host when it saves them) and to the state on screen.
func (m *Model) applyModelOpts(opts ModelOpts) error {
	if m.onModelOptsChanged != nil {
		updated, err := m.onModelOptsChanged(opts)
		if err != nil {
			return err
		}
		m.settings = updated
	} else {
		m.applyOptsToSession(opts)
	}
	setIf(&m.state.ReasoningEffort, opts.ReasoningEffort)
	opts.setTemperature(&m.state.Temperature)
	mergeModelOptions(&m.state.ModelOptions, opts.Options)
	return nil
}

// applyOptsToSession changes this session only: its settings and its model client.
func (m *Model) applyOptsToSession(opts ModelOpts) {
	model := &m.settings.Model
	setIf(&model.ReasoningEffort, opts.ReasoningEffort)
	opts.setTemperature(&model.Temperature)
	mergeModelOptions(&model.Options, opts.Options)
	if m.agent != nil && m.state.Provider != "" && m.modelName != "" {
		if client, err := m.settings.NewModel(m.state.Provider, m.modelName, true); err == nil {
			m.agent.SetModel(client)
		}
	}
}

func (m Model) showError(text string) (Model, tea.Cmd) {
	return m, tea.Println(renderError(text, m.width))
}

func (m Model) showNotice(text string) (Model, tea.Cmd) {
	return m, tea.Println(renderNotice(text, m.width))
}

// applyAction runs one settings or panel command. Without an argument most of
// them open a picker or show the current value.
func (m Model) applyAction(action, arg string) (Model, tea.Cmd) {
	switch action {
	case "status":
		return m, tea.Println(renderStatusDashboard(m))
	case "context":
		if m.agent == nil {
			return m.showError("no active agent")
		}
		return m, tea.Println(renderContextSnapshot(m.agent.ContextSnapshot(), m.width))
	case "plan":
		if m.agent == nil || m.agent.Session() == nil {
			return m.showNotice("no active session")
		}
		s := m.agent.Session()
		return m, tea.Println(renderPlan(s.ActiveGoalView(), s.Todos, m.width))

	case "theme":
		return m.themeAction(arg)
	case "fav":
		return m.favoriteAction(arg)
	case "route":
		return m.routeAction(arg)
	case "brother":
		return m.brotherAction(arg)
	case "browser":
		return m.browserAction(arg)
	case "limit":
		return m.limitAction(arg)
	case "compact":
		return m.compactAction(arg)

	case "think":
		if arg == "" {
			return m.openPicker(pickerThink, "Select Reasoning Effort", thinkPickerItems(m.state.ReasoningEffort)), nil
		}
		return m.choiceAction(arg, choiceOption{
			name: "reasoning effort", label: "thinking effort",
			choices: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
			opts:    func(v *string) ModelOpts { return ModelOpts{ReasoningEffort: v} },
		})
	case "temp":
		return m.temperatureAction(arg)
	}
	if strings.HasPrefix(action, "control:") {
		key := strings.TrimPrefix(action, "control:")
		for _, ctrl := range m.state.ModelControls {
			if ctrl.Key == key {
				return m.controlAction(ctrl, arg)
			}
		}
	}
	return m, nil
}

func (m Model) controlAction(ctrl axon.ModelControl, arg string) (Model, tea.Cmd) {
	cur := m.state.ModelOptions[ctrl.Key]
	switch ctrl.Kind {
	case axon.ControlBool:
		curBool, _ := cur.(bool)
		next, ok := parseOnOff(arg, curBool)
		if !ok {
			return m.showError(fmt.Sprintf("use %s on or %s off", ctrl.Command, ctrl.Command))
		}
		if err := m.applyModelOpts(ModelOpts{Options: map[string]any{ctrl.Key: next}}); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice(ctrl.Label + ": " + onOff(next))

	case axon.ControlChoice:
		curStr, _ := cur.(string)
		var choices []string
		for _, ch := range ctrl.Choices {
			if ch.Value != "" {
				choices = append(choices, ch.Value)
			}
		}
		return m.choiceAction(arg, choiceOption{
			name: strings.ToLower(ctrl.Label), label: strings.ToLower(ctrl.Label),
			command: ctrl.Command, current: curStr, choices: choices,
			opts: func(v *string) ModelOpts { return ModelOpts{Options: map[string]any{ctrl.Key: *v}} },
		})

	case axon.ControlNumber:
		s := strings.ToLower(strings.TrimSpace(arg))
		switch s {
		case "":
			valStr := "default"
			if cur != nil {
				valStr = fmt.Sprintf("%v", cur)
			}
			return m.showNotice(ctrl.Label + ": " + valStr)
		case "default", "clear", "off":
			if err := m.applyModelOpts(ModelOpts{Options: map[string]any{ctrl.Key: nil}}); err != nil {
				return m.showError(err.Error())
			}
			return m.showNotice(ctrl.Label + ": default")
		}
		var val float64
		if _, err := fmt.Sscanf(s, "%f", &val); err != nil {
			return m.showError(fmt.Sprintf("%s must be a number (or default)", ctrl.Label))
		}
		if (ctrl.Min != nil && val < *ctrl.Min) || (ctrl.Max != nil && val > *ctrl.Max) {
			return m.showError(fmt.Sprintf("%s out of range", ctrl.Label))
		}
		if err := m.applyModelOpts(ModelOpts{Options: map[string]any{ctrl.Key: val}}); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice(fmt.Sprintf("%s: %.2g", ctrl.Label, val))

	case axon.ControlString:
		s := strings.TrimSpace(arg)
		if s == "" {
			curStr, _ := cur.(string)
			return m.showNotice(ctrl.Label + ": " + orDefault(curStr, "default"))
		}
		if strings.EqualFold(s, "default") || strings.EqualFold(s, "clear") {
			s = ""
		}
		if err := m.applyModelOpts(ModelOpts{Options: map[string]any{ctrl.Key: s}}); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice(ctrl.Label + ": " + orDefault(s, "default"))
	}
	return m, nil
}

// choiceOption is a model option with a fixed set of values besides
// "default", which clears it.
type choiceOption struct {
	name, label string // in errors, in notices
	command     string
	current     string
	choices     []string
	opts        func(*string) ModelOpts
}

func (m Model) choiceAction(arg string, o choiceOption) (Model, tea.Cmd) {
	v := strings.ToLower(strings.TrimSpace(arg))
	if v == "" && o.command != "" {
		return m.showNotice(fmt.Sprintf("%s: %s (set with %s default|%s)", o.label, orDefault(o.current, "default"), o.command, strings.Join(o.choices, "|")))
	}
	if v == "default" {
		v = ""
	}
	if v != "" && !slices.Contains(o.choices, v) {
		return m.showError(fmt.Sprintf("invalid %s %s (use default, %s)", o.name, arg, strings.Join(o.choices, ", ")))
	}
	if err := m.applyModelOpts(o.opts(&v)); err != nil {
		return m.showError(err.Error())
	}
	return m.showNotice(o.label + ": " + orDefault(v, "default"))
}

func (m Model) temperatureAction(arg string) (Model, tea.Cmd) {
	s := strings.ToLower(strings.TrimSpace(arg))
	switch s {
	case "":
		cur := "default"
		if m.state.Temperature != nil {
			cur = fmt.Sprintf("%.2g", *m.state.Temperature)
		}
		return m.showNotice("temperature: " + cur + " (set with /temp 0.0-2.0 or /temp default)")
	case "default", "clear", "off":
		if err := m.applyModelOpts(ModelOpts{ClearTemp: true}); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice("temperature: default")
	}
	var val float64
	if _, err := fmt.Sscanf(s, "%f", &val); err != nil || val < 0 || val > 2 {
		return m.showError("temperature must be between 0.0 and 2.0 (or default)")
	}
	if err := m.applyModelOpts(ModelOpts{Temperature: &val}); err != nil {
		return m.showError(err.Error())
	}
	return m.showNotice(fmt.Sprintf("temperature: %.2g", val))
}

func (m Model) themeAction(arg string) (Model, tea.Cmd) {
	switch strings.ToLower(arg) {
	case "":
		return m.openPicker(pickerTheme, "Select TUI Theme (8 palettes)", themePickerItems(ActiveTheme())), nil
	case "list", "preview", "show":
		return m, tea.Println(RenderThemeShowcase())
	}
	if err := m.setTheme(arg); err != nil {
		return m.showError(err.Error())
	}
	banner := indent + styleBanner.Render("THEME: "+strings.ToUpper(m.state.Theme)) + " " +
		styleBadgeInfo.Render("accent") + " " +
		styleBadgeOn.Render("ok") + " " +
		styleBadgeWarn.Render("warn") + " " +
		styleBadgePruner.Render("brother") + " " +
		styleStatus.Render("(/theme list to compare all 8)")
	return m, tea.Println(banner)
}

func (m *Model) setTheme(name string) error {
	m.state.Theme = ApplyTheme(name)
	m.input.FocusedStyle = inputStyle()
	m.input.BlurredStyle = inputStyle()
	m.spinner.Style = styleSpinner
	if m.onThemeChanged != nil {
		return m.onThemeChanged(m.state.Theme)
	}
	return nil
}

// favoriteAction stars a model, or unstars one that is starred.
func (m Model) favoriteAction(arg string) (Model, tea.Cmd) {
	target := orDefault(strings.TrimSpace(arg), m.modelName)
	star := !slices.Contains(m.state.Favorites, target)
	if m.onFavoriteChanged != nil {
		if err := m.onFavoriteChanged(target, star); err != nil {
			return m.showError(err.Error())
		}
	}
	if star {
		m.state.Favorites = append(slices.Clone(m.state.Favorites), target)
		return m.showNotice(glyphStar + " starred " + target)
	}
	m.state.Favorites = slices.DeleteFunc(slices.Clone(m.state.Favorites), func(f string) bool { return f == target })
	return m.showNotice("removed favorite " + target)
}

func (m Model) routeAction(arg string) (Model, tea.Cmd) {
	if arg != "" {
		route := strings.TrimSpace(arg)
		if strings.EqualFold(route, "auto") || strings.EqualFold(route, "default") {
			route = ""
		}
		if err := m.setRoute(route); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice(m.routeNotice())
	}
	if m.fetchEndpoints == nil {
		return m.showNotice("provider routes are only available with OpenRouter")
	}
	eps, err := m.fetchEndpoints(m.turnCtx, m.modelName)
	if err != nil {
		return m.showError("could not load endpoints: " + err.Error())
	}
	return m.openPicker(pickerRoute, "Select Provider Route ("+m.modelName+")", routePickerItems(eps, m.state.Route)), nil
}

func (m *Model) setRoute(route string) error {
	if m.onRouteChanged != nil {
		updated, err := m.onRouteChanged(route)
		if err != nil {
			return err
		}
		m.settings = updated
	}
	m.state.Route = route
	return nil
}

func (m Model) routeNotice() string {
	return "provider route: " + orDefault(m.state.Route, "auto (OpenRouter default)")
}

func (m Model) brotherAction(arg string) (Model, tea.Cmd) {
	if arg == "" {
		return m.openPicker(pickerBrother, "Select Brother LLM / Council", brotherPickerItems(m.state.Mentor, m.state.MentorSite, m.state.Maximizer)), nil
	}
	fields := strings.Fields(strings.ToLower(arg))
	if len(fields) == 0 {
		return m, nil
	}
	switch name := fields[0]; name {
	case "off", "none", "disable":
		if err := m.setBrother(""); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice("Brother LLM: off")
	case "chatgpt", "claude", "gemini":
		if err := m.setBrother(name); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice("Brother LLM: " + name)
	case "strict", "council", "maximizer", "strict-toggle":
		next, ok := parseOnOff(strings.Join(fields[1:min(2, len(fields))], ""), m.state.Maximizer)
		if !ok {
			return m.showError("use /brother strict on|off")
		}
		if err := m.setCouncil(next); err != nil {
			return m.showError(err.Error())
		}
		return m.showNotice("Strict Council (3-judge maximizer): " + onOff(next))
	}
	return m.showError("unknown brother option " + arg + " (use off, chatgpt, claude, gemini, or strict)")
}

// setBrother switches the brother LLM to a site; an empty site turns it off and
// remembers the last one.
func (m *Model) setBrother(site string) error {
	on := site != ""
	if !on {
		site = m.state.MentorSite
	}
	if m.onMentorChanged != nil {
		if err := m.onMentorChanged(on, site, nil); err != nil {
			return err
		}
	}
	m.state.Mentor, m.state.MentorSite = on, site
	return nil
}

func (m *Model) setCouncil(on bool) error {
	if m.onMentorChanged != nil {
		if err := m.onMentorChanged(m.state.Mentor, m.state.MentorSite, &on); err != nil {
			return err
		}
	}
	m.state.Maximizer = on
	return nil
}

func (m Model) browserAction(arg string) (Model, tea.Cmd) {
	next, ok := parseOnOff(arg, m.state.Browser)
	if !ok {
		return m.showError("use /browser on or /browser off")
	}
	if m.onBrowserChanged != nil {
		if err := m.onBrowserChanged(next); err != nil {
			return m.showError(err.Error())
		}
	}
	m.state.Browser = next
	return m.showNotice("Chrome DevTools MCP browser: " + onOff(next) + " (takes effect on next session)")
}

func (m Model) limitAction(arg string) (Model, tea.Cmd) {
	if arg == "" {
		lim := m.settings.Model.Limit()
		return m.openPicker(pickerLimit, "Select Context Limit", limitPickerItems(lim.Resolved(), lim.Unlimited)), nil
	}
	tokens, err := parseTokenCount(arg)
	if err != nil {
		return m.showError(err.Error())
	}
	if err := m.setContextLimit(tokens); err != nil {
		return m.showError(err.Error())
	}
	return m.showNotice(limitNotice(tokens))
}

func (m *Model) setContextLimit(tokens int) error {
	if m.onContextLimitChanged != nil {
		if err := m.onContextLimitChanged(tokens); err != nil {
			return err
		}
	}
	if m.agent != nil {
		m.agent.SetContextLimit(tokens)
	}
	m.settings.Model.ContextLimit = &tokens
	return nil
}

func limitNotice(tokens int) string {
	if tokens == 0 {
		return "context limit: Unlimited (auto-compact paused)"
	}
	return "context limit: " + compactCount(tokens) + " tokens"
}

func (m Model) compactAction(arg string) (Model, tea.Cmd) {
	if arg == "" {
		return m.openPicker(pickerCompact, "Select Auto-Compact Frequency", compactPickerItems(m.settings.Pruner.Mode)), nil
	}
	mode, ok := parsePruneMode(arg)
	if !ok {
		return m.showError("invalid compact mode " + arg + " (use aggressive, balanced, or relaxed)")
	}
	m.setCompactMode(mode)
	note := "auto-compact: " + pruneModeLabel(mode)
	if m.settings.Model.Limit().Unlimited {
		note += " (paused while context limit is Unlimited)"
	}
	return m.showNotice(note)
}

func (m *Model) setCompactMode(mode axon.PruneMode) {
	if m.agent != nil {
		m.agent.SetPruneMode(mode)
	}
	m.settings.Pruner.Mode = mode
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
