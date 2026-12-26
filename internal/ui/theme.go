package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ThemeInfo describes one selectable TUI color palette.
type ThemeInfo struct {
	Name        string
	Description string
}

// palette holds the semantic color roles for one TUI theme. Every role is
// chosen for instant visual separation when scanning a long terminal scrollback:
// user turns, assistant prose, reasoning, tool cards, checkpoints, plan steps,
// and status badges each occupy their own distinct hue and luminance lane.
type palette struct {
	info      ThemeInfo
	brand     lipgloss.AdaptiveColor // primary accent: user prompt mark, active border, banner
	user      lipgloss.AdaptiveColor // user message text (high-contrast warm/tinted)
	assistant lipgloss.AdaptiveColor // assistant prose (crisp near-white / near-black)
	reasoning lipgloss.AdaptiveColor // thinking blocks (quiet recessed slate)
	tool      lipgloss.AdaptiveColor // tool name & active indicator
	toolRail  lipgloss.AdaptiveColor // tool card left rail & glyphs
	toolArgs  lipgloss.AdaptiveColor // tool argument summary & output preview
	ok        lipgloss.AdaptiveColor // success check, cache hit, completed todo
	warn      lipgloss.AdaptiveColor // elevated context usage, warnings, active flags
	bad       lipgloss.AdaptiveColor // errors, failed tools, critical context
	pruner    lipgloss.AdaptiveColor // checkpoint / curator voice
	plan      lipgloss.AdaptiveColor // active goal / in-progress todo step
	cost      lipgloss.AdaptiveColor // cost readout in status bar
	muted     lipgloss.AdaptiveColor // secondary labels, notices
	faint     lipgloss.AdaptiveColor // borders, separators, idle chrome
}

var themePalettes = []palette{
	{
		info:      ThemeInfo{Name: "signal", Description: "High-contrast amber/cyan/snow eye-tracking default"},
		brand:     lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		user:      lipgloss.AdaptiveColor{Light: "#78350F", Dark: "#FEF3C7"},
		assistant: lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F1F5F9"},
		reasoning: lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"},
		tool:      lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#38BDF8"},
		toolRail:  lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#0EA5E9"},
		toolArgs:  lipgloss.AdaptiveColor{Light: "#334155", Dark: "#CBD5E1"},
		ok:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		warn:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		bad:       lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"},
		pruner:    lipgloss.AdaptiveColor{Light: "#86198F", Dark: "#E879F9"},
		plan:      lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#2DD4BF"},
		cost:      lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"},
		muted:     lipgloss.AdaptiveColor{Light: "#475569", Dark: "#94A3B8"},
		faint:     lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#475569"},
	},
	{
		info:      ThemeInfo{Name: "cobalt", Description: "Electric blue accent with ice-white prose and teal tools"},
		brand:     lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#60A5FA"},
		user:      lipgloss.AdaptiveColor{Light: "#1E3A8A", Dark: "#DBEAFE"},
		assistant: lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F8FAFC"},
		reasoning: lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#8B9DC3"},
		tool:      lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#2DD4BF"},
		toolRail:  lipgloss.AdaptiveColor{Light: "#0D9488", Dark: "#14B8A6"},
		toolArgs:  lipgloss.AdaptiveColor{Light: "#334155", Dark: "#CBD5E1"},
		ok:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		warn:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		bad:       lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#FB7185"},
		pruner:    lipgloss.AdaptiveColor{Light: "#6D28D9", Dark: "#C084FC"},
		plan:      lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#38BDF8"},
		cost:      lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#6EE7B7"},
		muted:     lipgloss.AdaptiveColor{Light: "#475569", Dark: "#94A3B8"},
		faint:     lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#3B4A6B"},
	},
	{
		info:      ThemeInfo{Name: "emerald", Description: "Crisp mint/jade terminal with warm gold tools"},
		brand:     lipgloss.AdaptiveColor{Light: "#047857", Dark: "#34D399"},
		user:      lipgloss.AdaptiveColor{Light: "#065F46", Dark: "#D1FAE5"},
		assistant: lipgloss.AdaptiveColor{Light: "#111827", Dark: "#F3F4F6"},
		reasoning: lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#9CA3AF"},
		tool:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FCD34D"},
		toolRail:  lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#F59E0B"},
		toolArgs:  lipgloss.AdaptiveColor{Light: "#374151", Dark: "#D1D5DB"},
		ok:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		warn:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		bad:       lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"},
		pruner:    lipgloss.AdaptiveColor{Light: "#7E22CE", Dark: "#D8B4FE"},
		plan:      lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#38BDF8"},
		cost:      lipgloss.AdaptiveColor{Light: "#047857", Dark: "#6EE7B7"},
		muted:     lipgloss.AdaptiveColor{Light: "#4B5563", Dark: "#9CA3AF"},
		faint:     lipgloss.AdaptiveColor{Light: "#9CA3AF", Dark: "#4B5563"},
	},
	{
		info:      ThemeInfo{Name: "amber", Description: "Warm studio gold & terracotta on crisp ivory"},
		brand:     lipgloss.AdaptiveColor{Light: "#C2410C", Dark: "#FB923C"},
		user:      lipgloss.AdaptiveColor{Light: "#9A3412", Dark: "#FFEDD5"},
		assistant: lipgloss.AdaptiveColor{Light: "#1C1917", Dark: "#FAFAF9"},
		reasoning: lipgloss.AdaptiveColor{Light: "#78716C", Dark: "#A8A29E"},
		tool:      lipgloss.AdaptiveColor{Light: "#0E7490", Dark: "#22D3EE"},
		toolRail:  lipgloss.AdaptiveColor{Light: "#0891B2", Dark: "#06B6D4"},
		toolArgs:  lipgloss.AdaptiveColor{Light: "#44403C", Dark: "#D6D3D1"},
		ok:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"},
		warn:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FDE047"},
		bad:       lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#FCA5A5"},
		pruner:    lipgloss.AdaptiveColor{Light: "#9333EA", Dark: "#E879F9"},
		plan:      lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#5EEAD4"},
		cost:      lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"},
		muted:     lipgloss.AdaptiveColor{Light: "#57534E", Dark: "#A8A29E"},
		faint:     lipgloss.AdaptiveColor{Light: "#A8A29E", Dark: "#57534E"},
	},
	{
		info:      ThemeInfo{Name: "rose", Description: "Velvet coral-rose accent with pearl prose and sky tools"},
		brand:     lipgloss.AdaptiveColor{Light: "#BE123C", Dark: "#FB7185"},
		user:      lipgloss.AdaptiveColor{Light: "#881337", Dark: "#FFE4E6"},
		assistant: lipgloss.AdaptiveColor{Light: "#18181B", Dark: "#F4F4F5"},
		reasoning: lipgloss.AdaptiveColor{Light: "#71717A", Dark: "#A1A1AA"},
		tool:      lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#7DD3FC"},
		toolRail:  lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#38BDF8"},
		toolArgs:  lipgloss.AdaptiveColor{Light: "#3F3F46", Dark: "#D4D4D8"},
		ok:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		warn:      lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FCD34D"},
		bad:       lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"},
		pruner:    lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#C4B5FD"},
		plan:      lipgloss.AdaptiveColor{Light: "#0D9488", Dark: "#5EEAD4"},
		cost:      lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"},
		muted:     lipgloss.AdaptiveColor{Light: "#52525B", Dark: "#A1A1AA"},
		faint:     lipgloss.AdaptiveColor{Light: "#A1A1AA", Dark: "#52525B"},
	},
}

// activeThemeName records the currently applied palette name.
var activeThemeName = "signal"

// Themes returns all available TUI color palettes in display order.
func Themes() []ThemeInfo {
	out := make([]ThemeInfo, len(themePalettes))
	for i, p := range themePalettes {
		out[i] = p.info
	}
	return out
}

// ActiveTheme returns the name of the currently applied TUI color palette.
func ActiveTheme() string {
	return activeThemeName
}

// NormalizeTheme resolves a theme name (case-insensitive) or returns "signal".
func NormalizeTheme(name string) string {
	clean := strings.ToLower(strings.TrimSpace(name))
	for _, p := range themePalettes {
		if p.info.Name == clean {
			return p.info.Name
		}
	}
	return "signal"
}

var (
	colorBrand     lipgloss.AdaptiveColor
	colorMuted     lipgloss.AdaptiveColor
	colorFaint     lipgloss.AdaptiveColor
	colorTool      lipgloss.AdaptiveColor
	colorToolRail  lipgloss.AdaptiveColor
	colorToolArgs  lipgloss.AdaptiveColor
	colorOK        lipgloss.AdaptiveColor
	colorWarn      lipgloss.AdaptiveColor
	colorBad       lipgloss.AdaptiveColor
	colorUser      lipgloss.AdaptiveColor
	colorAssistant lipgloss.AdaptiveColor
	colorReasoning lipgloss.AdaptiveColor
	colorPruner    lipgloss.AdaptiveColor
	colorPlan      lipgloss.AdaptiveColor
	colorCost      lipgloss.AdaptiveColor
)

var (
	styleUserMark  lipgloss.Style
	styleUserText  lipgloss.Style
	styleAssistant lipgloss.Style
	styleReasoning lipgloss.Style
	stylePruner    lipgloss.Style
	stylePlan      lipgloss.Style
)

var (
	styleToolName lipgloss.Style
	styleToolArgs lipgloss.Style
	styleToolRail lipgloss.Style
	styleToolOK   lipgloss.Style
	styleToolBad  lipgloss.Style
)

var (
	styleInputFrame     lipgloss.Style
	styleInputFrameBusy lipgloss.Style
	styleStatus         lipgloss.Style
	styleStatusKey      lipgloss.Style
	styleStatusModel    lipgloss.Style
	styleStatusRoute    lipgloss.Style
	styleStatusCost     lipgloss.Style
	styleStatusCache    lipgloss.Style
	styleBadgeOn        lipgloss.Style
	styleBadgeWarn      lipgloss.Style
	styleBadgeBad       lipgloss.Style
	styleBadgeInfo      lipgloss.Style
	styleHeading        lipgloss.Style
	styleKey            lipgloss.Style
	styleVal            lipgloss.Style
	styleBanner         lipgloss.Style
	styleNotice         lipgloss.Style
	styleError          lipgloss.Style
	styleSpinner        lipgloss.Style
)

// ApplyTheme activates a named palette and refreshes all TUI styles.
// Unknown names fall back to "signal".
func ApplyTheme(name string) string {
	resolved := NormalizeTheme(name)
	var p palette
	for _, candidate := range themePalettes {
		if candidate.info.Name == resolved {
			p = candidate
			break
		}
	}
	activeThemeName = resolved

	colorBrand = p.brand
	colorMuted = p.muted
	colorFaint = p.faint
	colorTool = p.tool
	colorToolRail = p.toolRail
	colorToolArgs = p.toolArgs
	colorOK = p.ok
	colorWarn = p.warn
	colorBad = p.bad
	colorUser = p.user
	colorAssistant = p.assistant
	colorReasoning = p.reasoning
	colorPruner = p.pruner
	colorPlan = p.plan
	colorCost = p.cost

	styleUserMark = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	styleUserText = lipgloss.NewStyle().Foreground(colorUser).Bold(true)
	styleAssistant = lipgloss.NewStyle().Foreground(colorAssistant)
	styleReasoning = lipgloss.NewStyle().Foreground(colorReasoning).Italic(true)
	stylePruner = lipgloss.NewStyle().Foreground(colorPruner).Bold(true)
	stylePlan = lipgloss.NewStyle().Foreground(colorPlan).Bold(true)

	styleToolName = lipgloss.NewStyle().Foreground(colorTool).Bold(true)
	styleToolArgs = lipgloss.NewStyle().Foreground(colorToolArgs)
	styleToolRail = lipgloss.NewStyle().Foreground(colorToolRail)
	styleToolOK = lipgloss.NewStyle().Foreground(colorOK).Bold(true)
	styleToolBad = lipgloss.NewStyle().Foreground(colorBad).Bold(true)

	styleInputFrame = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorFaint).
		Padding(0, 1)
	styleInputFrameBusy = styleInputFrame.BorderForeground(colorBrand)

	styleStatus = lipgloss.NewStyle().Foreground(colorMuted)
	styleStatusKey = lipgloss.NewStyle().Foreground(colorAssistant).Bold(true)
	styleStatusModel = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	styleStatusRoute = lipgloss.NewStyle().Foreground(colorTool)
	styleStatusCost = lipgloss.NewStyle().Foreground(colorCost).Bold(true)
	styleStatusCache = lipgloss.NewStyle().Foreground(colorPlan)

	styleBadgeOn = lipgloss.NewStyle().Foreground(colorOK).Bold(true)
	styleBadgeWarn = lipgloss.NewStyle().Foreground(colorWarn).Bold(true)
	styleBadgeBad = lipgloss.NewStyle().Foreground(colorBad).Bold(true)
	styleBadgeInfo = lipgloss.NewStyle().Foreground(colorTool).Bold(true)

	styleHeading = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	styleKey = lipgloss.NewStyle().Foreground(colorMuted)
	styleVal = lipgloss.NewStyle().Foreground(colorAssistant).Bold(true)

	styleBanner = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	styleNotice = lipgloss.NewStyle().Foreground(colorMuted)
	styleError = lipgloss.NewStyle().Foreground(colorBad).Bold(true)
	styleSpinner = lipgloss.NewStyle().Foreground(colorBrand)

	return resolved
}

func init() {
	ApplyTheme("signal")
}

const (
	glyphPrompt   = "❯"
	glyphToolHead = "▐"
	glyphToolRail = "│"
	glyphToolTail = "└"
	glyphOK       = "✓"
	glyphBad      = "✗"
	glyphPrune    = "✂"
	glyphReason   = "┄"
	glyphPlanNow  = "▸"
	glyphPlanTodo = "○"
	glyphStar     = "★"
)
