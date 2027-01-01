package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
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

type modelItem struct {
	provider string
	model    string
	// label replaces the title of a row that is not a model, such as "use
	// the main model"; its model is empty.
	label    string
	desc     string
	favorite bool
}

func (i modelItem) Title() string {
	if i.label != "" {
		return i.label
	}
	if i.favorite {
		return glyphStar + " " + i.model
	}
	return i.model
}
func (i modelItem) Description() string {
	if i.desc != "" {
		return i.desc
	}
	return i.provider
}
func (i modelItem) FilterValue() string {
	s := i.provider + "/" + i.model + i.label
	if i.desc != "" {
		s += " " + i.desc
	}
	return s
}

// sessionItem is one row in the session switcher list.
type sessionItem struct {
	meta axon.SessionMeta
}

func (i sessionItem) Title() string {
	label := i.meta.Title
	if label == "" {
		label = i.meta.ID
	}
	if i.meta.Current {
		return "● " + label
	}
	return label
}

// Description shows the session id, working directory, turn count and age, so
// a user can tell sessions apart even when their titles overlap.
func (i sessionItem) Description() string {
	dir := i.meta.Cwd
	if dir == "" {
		dir = "(no cwd)"
	}

	parts := []string{i.meta.ID, dir}
	if i.meta.Turn > 0 {
		parts = append(parts, fmt.Sprintf("turn %d", i.meta.Turn))
	}
	if !i.meta.StartedAt.IsZero() {
		parts = append(parts, humanAge(i.meta.StartedAt))
	}
	if i.meta.Current {
		parts = append(parts, "current")
	}

	return strings.Join(parts, " · ")
}

func (i sessionItem) FilterValue() string { return i.meta.ID + " " + i.meta.Cwd }

// humanAge renders a coarse "x ago" label for a timestamp, in minutes or
// hours — enough to sort a switcher mentally without a full date.
func humanAge(t time.Time) string {
	d := time.Since(t).Round(time.Minute)
	switch {
	case d <= 0:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// model.go holds the UI's state and the rules for changing it. Everything the
// user sees is derived from these fields; nothing here writes to the terminal
// directly, and nothing here calls the model API. Update reacts, view.go
// draws, and the turn itself runs in a command.
//
// The transcript is not kept in memory. A block is rendered once and handed
// to the terminal's own scrollback with tea.Println, which is what lets a
// long session scroll, copy and paste like ordinary command output. Only
// work still in flight lives in this struct.

// buildSessionItems lists saved sessions as picker rows, marking the one the
// agent is currently running as Current so the switcher can show it distinctly.
func buildSessionItems(agent *axon.Agent) []list.Item {
	metas := agent.Sessions()
	items := make([]list.Item, 0, len(metas))
	for _, meta := range metas {
		items = append(items, sessionItem{meta: meta})
	}
	return items
}

// modelPickerItems lists every configured model. A non-empty noneLabel adds a
// first row with no model, for roles that can be left to the default.
func modelPickerItems(s axon.Settings, noneLabel string) []list.Item {
	var items []list.Item
	if noneLabel != "" {
		items = append(items, modelItem{label: noneLabel})
	}
	for name, p := range s.Providers {
		for _, model := range p.ModelNames() {
			items = append(items, modelItem{provider: name, model: model})
		}
	}
	return items
}

func (m Model) picking() bool { return m.activePicker != pickerNone }

func (m Model) openPicker(kind pickerKind, title string, items []list.Item) Model {
	m.picker.SetItems(items)
	m.picker.Title = title
	m.activePicker = kind
	return m
}

// openModelPicker lists the provider's catalog for the query, or the configured
// models when there is none. The query "free" lists the free models.
func (m Model) openModelPicker(query string) Model {
	query = strings.TrimSpace(query)
	freeOnly := strings.EqualFold(query, "free")
	title := "Select Model"
	if freeOnly {
		query = ""
		title = "Select Free Model"
	} else if query != "" {
		title = "Select Model (" + query + ")"
	}
	var items []list.Item
	if m.fetchModels != nil {
		if catalog, err := m.fetchModels(m.turnCtx, query, freeOnly); err == nil && len(catalog) > 0 {
			items = catalogToPickerItems(catalog, m.settings, freeOnly)
		}
	}
	if len(items) == 0 {
		items = modelPickerItems(m.settings, "")
	}
	return m.openPicker(pickerModel, title, items)
}

// updatePicker drives the open picker: enter chooses, escape closes it.
func (m Model) updatePicker(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyEsc:
			m.activePicker = pickerNone
			return m, nil
		case tea.KeyEnter:
			notice, err := m.choose()
			m.activePicker = pickerNone
			if err != nil {
				return m.showError(err.Error())
			}
			if notice == "" {
				return m, nil
			}
			return m.showNotice(notice)
		}
	case tea.WindowSizeMsg:
		m = m.resize(msg.Width)
		m.picker.SetWidth(msg.Width)
		m.picker.SetHeight(msg.Height)
	}
	var cmd tea.Cmd
	m.picker, cmd = m.picker.Update(msg)
	return m, cmd
}

// choose applies the selected row and returns the notice for it.
func (m *Model) choose() (string, error) {
	switch i := m.picker.SelectedItem().(type) {
	case modelItem:
		switch m.activePicker {
		case pickerPruner:
			return m.selectPruner(i), nil
		case pickerExplorer:
			return m.selectExplorer(i), nil
		}
		return m.selectModel(i), nil
	case sessionItem:
		return m.selectSession(i)
	case choiceItem:
		return m.selectChoice(i), nil
	}
	return "", nil
}

// selectModel applies a /model choice and returns the notice for it.
func (m *Model) selectModel(i modelItem) string {
	provider := orDefault(i.provider, m.state.Provider)
	client, err := m.settings.NewModel(provider, i.model, true)
	if err != nil {
		return "model not changed: " + err.Error()
	}
	m.agent.SetModel(client)
	m.modelName = i.model
	m.state.Provider = provider
	m.state.ModelControls = m.settings.ModelControls(provider)
	if m.onModelChanged != nil {
		m.onModelChanged(provider, i.model)
	}
	return "model changed to " + i.model
}

// selectSession switches sessions and carries on from the totals saved with it,
// so the status line shows that session's cost and tokens.
func (m *Model) selectSession(i sessionItem) (string, error) {
	if i.meta.Current {
		return "already on this session", nil
	}
	if err := m.agent.SwitchSession(i.meta.Path); err != nil {
		return "", err
	}
	if s := m.agent.Session(); s != nil {
		m.usage.prompt = s.PromptTokens
		m.usage.completion = s.CompletionTokens
		m.usage.cached = s.CachedTokens
		m.usage.cost = s.Cost
		m.usage.lastPrompt = 0
		m.usage.lastCompletion = 0
	}
	return "switched to session " + i.meta.ID, nil
}

// selectChoice applies a row of the settings pickers and returns the notice for it.
func (m *Model) selectChoice(c choiceItem) string {
	switch m.activePicker {
	case pickerTheme:
		if err := m.setTheme(c.value); err != nil {
			return "theme error: " + err.Error()
		}
		return "theme: " + m.state.Theme

	case pickerRoute:
		if err := m.setRoute(c.value); err != nil {
			return "route not changed: " + err.Error()
		}
		return m.routeNotice()

	case pickerThink:
		if err := m.applyModelOpts(host.ModelOpts{ReasoningEffort: &c.value}); err != nil {
			return "thinking not changed: " + err.Error()
		}
		return "thinking effort: " + orDefault(c.value, "default")

	case pickerBrother:
		if c.value == "strict-toggle" {
			if err := m.setCouncil(!m.state.Maximizer); err != nil {
				return "council error: " + err.Error()
			}
			return "Strict Council: " + onOff(m.state.Maximizer)
		}
		site := c.value
		if site == "off" {
			site = ""
		}
		if err := m.setBrother(site); err != nil {
			return "brother error: " + err.Error()
		}
		return "Brother LLM: " + c.value

	case pickerLimit:
		tokens, err := parseTokenCount(c.value)
		if err != nil {
			return err.Error()
		}
		if err := m.setContextLimit(tokens); err != nil {
			return "context limit error: " + err.Error()
		}
		return limitNotice(tokens)

	case pickerCompact:
		mode := axon.PruneMode(c.value)
		m.setCompactMode(mode)
		return "auto-compact: " + pruneModeLabel(mode)
	}
	return ""
}

// selectPruner applies a /pruner choice and returns the notice for it.
func (m *Model) selectPruner(i modelItem) string {
	if i.model == "" {
		m.agent.SetPrunerModel(nil)
		m.prunerName = ""
	} else {
		client, err := m.settings.NewClient(i.provider, i.model)
		if err != nil {
			return "checkpoint model not changed: " + err.Error()
		}
		m.agent.SetPrunerModel(client)
		m.prunerName = i.model
	}
	if m.onPrunerChanged != nil {
		m.onPrunerChanged(i.provider, i.model)
	}
	return "checkpoints decided by " + orDefault(m.prunerName, "the main model")
}

// selectExplorer applies an /explorer choice and returns the notice for it.
func (m *Model) selectExplorer(i modelItem) string {
	if i.model == "" {
		m.agent.SetExplorerModel(nil)
		m.explorerName = ""
	} else {
		client, err := m.settings.NewClient(i.provider, i.model)
		if err != nil {
			return "explorer not changed: " + err.Error()
		}
		m.agent.SetExplorerModel(client)
		m.explorerName = i.model
	}
	if m.onExplorerChanged != nil {
		m.onExplorerChanged(i.provider, i.model)
	}
	if m.explorerName == "" {
		return "explorer off"
	}
	return "explorer: " + m.explorerName + " (read-only)"
}

func orDefault(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
