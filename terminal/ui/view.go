package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"
)

// view.go draws the live area: the part of the screen that is redrawn every
// frame, as opposed to the transcript, which is committed once to the
// terminal's scrollback and never touched again.
//
// Keeping the live area small is the whole design. It holds only what is
// still changing — a tool that has not returned, text still streaming, the
// input box, the status line — so a long session costs the same to render as
// a short one, and the terminal's own scroll, search and copy keep working.

// Input geometry.
const (
	// promptWidth is the gutter the prompt glyph occupies inside the box.
	promptWidth = 2

	// inputChromeWidth is what the frame takes from the terminal width:
	// two border columns and two padding columns.
	inputChromeWidth = 4

	// maxInputHeight caps how far the box grows before it scrolls, so a
	// pasted wall of text cannot push the transcript off screen.
	maxInputHeight = 8
)

// lipglossNone is the zero style, used to strip a component's built-in
// decoration when this package draws that decoration itself.
var lipglossNone = lipgloss.NewStyle()

// inputStyle is the textarea's styling. Focused and blurred are identical:
// the box is always the only focusable thing on screen, so a "blurred" look
// would communicate nothing.
func inputStyle() textarea.Style {
	s := textarea.Style{
		Base:        lipglossNone,
		CursorLine:  lipglossNone,
		EndOfBuffer: lipglossNone,
		Placeholder: styleStatus,
		Prompt:      styleUserMark,
		Text:        styleAssistant,
	}

	return s
}

// inputHeight sizes the box to its content, within bounds.
func inputHeight(lines int) int {
	switch {
	case lines < 1:
		return 1

	case lines > maxInputHeight:
		return maxInputHeight
	}

	return lines
}

// ---------------------------------------------------------------------------
// The frame
// ---------------------------------------------------------------------------

// View renders the live area. Order matters: work in progress sits above the
// box so it reads as a continuation of the transcript, and the status line
// sits below so the box stays the visual centre.
func (m Model) View() string {
	if m.picking() {
		return m.picker.View()
	}

	var sections []string

	if live := m.liveWork(); live != "" {
		sections = append(sections, live, "")
	}

	sections = append(sections, m.inputBox(), m.statusLine())

	return strings.Join(sections, "\n")
}

// liveWork renders everything happening right now: open tool cards, thinking
// in progress, text mid-stream, and the spinner when none of those has
// produced output yet.
func (m Model) liveWork() string {
	var blocks []string

	if step := m.activePlanLine(); step != "" {
		blocks = append(blocks, step)
	}

	for _, card := range m.cards {
		blocks = append(blocks, card.render(m.width))
	}

	if block := renderReasoning(m.reasoning, m.width); block != "" {
		blocks = append(blocks, block)
	}

	if block := renderAssistant(m.stream, m.width); block != "" {
		blocks = append(blocks, block)
	}

	if len(blocks) == 0 && m.busy {
		blocks = append(blocks, m.waiting())
	}

	return strings.Join(blocks, "\n")
}

// activePlanLine shows a 1-line highlight of the current in-progress plan step
// so the user always sees what phase the agent is working on.
func (m Model) activePlanLine() string {
	if m.agent == nil || m.agent.Session() == nil {
		return ""
	}
	todos := m.agent.Session().Todos
	if len(todos) == 0 {
		return ""
	}
	done := 0
	var current string
	for _, t := range todos {
		if t.Status == "completed" {
			done++
		} else if t.Status == "in_progress" && current == "" {
			current = t.Content
		}
	}
	if current == "" {
		return ""
	}
	label := fmt.Sprintf("%s %s (%d/%d)", glyphPlanNow, truncate(current, textWidth(m.width, 16)), done+1, len(todos))
	return indent + stylePlan.Render(label)
}

// waiting is what the user sees between submitting and the first output.
func (m Model) waiting() string {
	return indent + m.spinner.View() + " " + styleStatus.Render("thinking "+elapsed(m.turnStart))
}

// inputBox draws the bordered composer. Its border colour is the one signal
// that a turn is running, which is why it changes rather than the text.
func (m Model) inputBox() string {
	frame := styleInputFrame
	if m.busy {
		frame = styleInputFrameBusy
	}

	return frame.Width(m.width - 2).Render(m.input.View())
}

// ---------------------------------------------------------------------------
// Status line
// ---------------------------------------------------------------------------

// statusLine is the one persistent readout: color-coded so model, active
// OpenRouter/Brother flags, context fill, cost, and cache hit rate are
// scannable at a glance.
func (m Model) statusLine() string {
	modelLabel := styleStatusModel.Render(m.modelName)
	if m.state.Route != "" {
		modelLabel += styleStatusRoute.Render(" @" + m.state.Route)
	}
	facts := []string{modelLabel}

	if m.state.ReasoningEffort != "" && m.state.ReasoningEffort != "none" {
		facts = append(facts, styleBadgeInfo.Render("think:"+m.state.ReasoningEffort))
	}
	for _, ctrl := range m.state.ModelControls {
		if ctrl.Badge == "" {
			continue
		}
		v := m.state.ModelOptions[ctrl.Key]
		active := false
		badge := ctrl.Badge
		switch val := v.(type) {
		case bool:
			active = val
		case string:
			if val != "" {
				active = true
				badge = ctrl.Badge + ":" + val
			}
		case float64, int:
			active = true
			badge = fmt.Sprintf("%s:%v", ctrl.Badge, val)
		}
		if !active {
			continue
		}
		style := styleBadgeOn
		switch ctrl.BadgeStyle {
		case "warn":
			style = styleBadgeWarn
		case "info":
			style = styleBadgeInfo
		}
		facts = append(facts, style.Render(badge))
	}
	if m.state.Mentor {
		b := "brother:" + orDefault(m.state.MentorSite, "chatgpt")
		if m.state.Maximizer {
			b += "+council"
		}
		facts = append(facts, styleBadgePruner.Render(b))
	}
	if m.state.Browser {
		facts = append(facts, styleBadgeInfo.Render("chrome"))
	}

	if m.prunerName != "" {
		facts = append(facts, stylePruner.Render("checkpoint: "+m.prunerName))
	}
	if m.explorerName != "" {
		facts = append(facts, stylePruner.Render("explorer: "+m.explorerName))
	}

	if m.agent != nil && m.agent.Session() != nil {
		if cwd := cwdLabel(m.agent.Session().Cwd); cwd != "" {
			facts = append(facts, styleStatus.Render(cwd))
		}
		if turn := m.agent.Session().Turn; turn > 0 {
			facts = append(facts, styleStatus.Render(fmt.Sprintf("turn %d", turn)))
		}
	}

	if m.usage.lastPrompt > 0 {
		lim := m.settings.Model.Limit()
		ctxStr := fmt.Sprintf("ctx %d", m.usage.lastPrompt)
		ctxStyle := styleStatus
		if !lim.Unlimited && lim.Resolved() > 0 {
			pct := (m.usage.lastPrompt * 100) / lim.Resolved()
			ctxStr = fmt.Sprintf("ctx %d (%d%%)", m.usage.lastPrompt, pct)
			switch {
			case pct >= 85:
				ctxStyle = styleBadgeBad
			case pct >= 60:
				ctxStyle = styleBadgeWarn
			default:
				ctxStyle = styleBadgeOn
			}
		}
		facts = append(facts, ctxStyle.Render(ctxStr))
	}

	if m.usage.prompt > 0 || m.usage.completion > 0 {
		tokens := fmt.Sprintf("tokens %d↑ %d↓", m.usage.prompt, m.usage.completion)
		facts = append(facts, styleStatus.Render(tokens))
		if m.usage.prompt > 0 && m.usage.cached > 0 {
			pct := (m.usage.cached * 100) / m.usage.prompt
			facts = append(facts, styleStatusCache.Render(fmt.Sprintf("%d%% cache", pct)))
		}
		if m.usage.cost > 0 {
			facts = append(facts, styleStatusCost.Render(fmt.Sprintf("$%.4f", m.usage.cost)))
		}
	}

	if m.busy {
		facts = append(facts, styleBadgeWarn.Render(elapsed(m.turnStart)))
	}

	line := indent + strings.Join(facts, styleStatus.Render(" · "))

	if hint := m.hint(); hint != "" {
		line += styleStatus.Render("  ·  ") + hint
	}

	return line
}

// hint names the key that matters in the current state, and nothing else. A
// full keymap belongs behind /help, not under every prompt.
func (m Model) hint() string {
	if m.busy {
		return styleStatusKey.Render("esc") + styleStatus.Render(" interrupt")
	}

	return styleStatusKey.Render("ctrl+j") + styleStatus.Render(" newline") +
		styleStatus.Render(" · ") +
		styleStatusKey.Render("/help") + styleStatus.Render(" commands")
}

// elapsed formats a turn's running time at a granularity that does not
// distract: whole seconds up to a minute, then minutes and seconds.
func elapsed(since time.Time) string {
	d := time.Since(since).Round(time.Second)

	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}

	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// ---------------------------------------------------------------------------
// Banner
// ---------------------------------------------------------------------------

// banner is printed once at startup. It renders a crisp themed badge strip
// showing the agent, model, active theme, and working directory.
func (m Model) banner() string {
	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(indent)
	b.WriteString(styleUserMark.Render("✦") + " ")
	b.WriteString(styleBanner.Render(strings.ToUpper(orDefault(m.agentName, "axon"))))
	if m.version != "" && m.version != "dev" {
		b.WriteString(" ")
		b.WriteString(styleStatus.Render(m.version))
	}
	b.WriteString(" ")
	b.WriteString(styleBannerSub.Render(m.modelName))
	b.WriteString(" ")
	b.WriteString(styleStatusRoute.Render("theme:" + ActiveTheme()))

	if m.agent != nil && m.agent.Session() != nil {
		if title := m.agent.Session().Title; title != "" {
			b.WriteString(styleStatus.Render("  · " + title))
		}
		if cwd := m.agent.Session().Cwd; cwd != "" {
			b.WriteString("\n")
			b.WriteString(indent)
			b.WriteString(styleStatus.Render(cwd))
		}
	}

	return b.String()
}
