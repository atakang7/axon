package ui

import (
	"fmt"
	"strings"

	axon "github.com/atakang7/axon/v2/runtime"
)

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
