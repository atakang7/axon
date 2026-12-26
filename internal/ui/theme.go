package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// ThemeInfo describes one selectable TUI theme.
type ThemeInfo struct {
	Name        string
	Tagline     string
	Description string
}

// palette defines a complete visual identity for the TUI — not just text hues,
// but solid badge surfaces, border geometry, and signature glyphs so each theme
// feels like a genuinely different, joyful studio environment.
type palette struct {
	info ThemeInfo

	// Surface & pill colors
	surface   lipgloss.AdaptiveColor // subtle dark/light pill background
	pillFg    lipgloss.AdaptiveColor // high-contrast text on solid accent pills
	brand     lipgloss.AdaptiveColor // signature accent (banner pill, user mark, busy border)
	accent2   lipgloss.AdaptiveColor // secondary vivid accent (thinking/info pills, routes)
	user      lipgloss.AdaptiveColor // user prompt text
	assistant lipgloss.AdaptiveColor // assistant prose (high legibility)
	reasoning lipgloss.AdaptiveColor // recessed thinking prose
	tool      lipgloss.AdaptiveColor // tool name
	toolRail  lipgloss.AdaptiveColor // tool card vertical rail
	toolArgs  lipgloss.AdaptiveColor // tool args & output preview
	ok        lipgloss.AdaptiveColor // success, cache hit, completed plan
	warn      lipgloss.AdaptiveColor // warnings, elevated context, ZDR
	bad       lipgloss.AdaptiveColor // errors, critical context
	pruner    lipgloss.AdaptiveColor // checkpoint / brother voice
	plan      lipgloss.AdaptiveColor // active plan step
	cost      lipgloss.AdaptiveColor // cost readout
	muted     lipgloss.AdaptiveColor // secondary labels
	faint     lipgloss.AdaptiveColor // idle borders, separators

	// Geometry & glyphs
	border       lipgloss.Border
	promptGlyph  string
	toolHead     string
	toolRailChar string
	toolTail     string
}

var themePalettes = []palette{
	{
		info: ThemeInfo{
			Name:        "tokyo",
			Tagline:     "Tokyo Night Neon",
			Description: "Midnight indigo pills, neon violet, electric cyan & sakura highlights",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E2E8F0", Dark: "#1F2335"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#15161E"},
		brand:        lipgloss.AdaptiveColor{Light: "#34548A", Dark: "#7AA2F7"},
		accent2:      lipgloss.AdaptiveColor{Light: "#5A4A78", Dark: "#BB9AF7"},
		user:         lipgloss.AdaptiveColor{Light: "#8C4351", Dark: "#FF9E64"},
		assistant:    lipgloss.AdaptiveColor{Light: "#1A1B26", Dark: "#D5DDF5"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#6C7086", Dark: "#737AA2"},
		tool:         lipgloss.AdaptiveColor{Light: "#0F4B6E", Dark: "#7DCFFF"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#2AC3DE", Dark: "#2AC3DE"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#343B58", Dark: "#A9B1D6"},
		ok:           lipgloss.AdaptiveColor{Light: "#33635C", Dark: "#9ECE6A"},
		warn:         lipgloss.AdaptiveColor{Light: "#8F5E15", Dark: "#E0AF68"},
		bad:          lipgloss.AdaptiveColor{Light: "#8C4351", Dark: "#F7768E"},
		pruner:       lipgloss.AdaptiveColor{Light: "#5A4A78", Dark: "#BB9AF7"},
		plan:         lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#73DACA"},
		cost:         lipgloss.AdaptiveColor{Light: "#33635C", Dark: "#9ECE6A"},
		muted:        lipgloss.AdaptiveColor{Light: "#565A6E", Dark: "#787C99"},
		faint:        lipgloss.AdaptiveColor{Light: "#9699A3", Dark: "#3B4261"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "cyber",
			Tagline:     "Cyberpunk High-Voltage",
			Description: "Laser yellow, neon magenta, electric cyan & sharp angular frames",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#F1F5F9", Dark: "#181024"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#09060E"},
		brand:        lipgloss.AdaptiveColor{Light: "#C026D3", Dark: "#FCEE0A"},
		accent2:      lipgloss.AdaptiveColor{Light: "#DB2777", Dark: "#FF2A85"},
		user:         lipgloss.AdaptiveColor{Light: "#BE185D", Dark: "#FF2A85"},
		assistant:    lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#F8FAFC"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#6B21A8", Dark: "#A78BFA"},
		tool:         lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#00F0FF"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#E11D48", Dark: "#FF2A85"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#334155", Dark: "#D8E8F8"},
		ok:           lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#39FF14"},
		warn:         lipgloss.AdaptiveColor{Light: "#CA8A04", Dark: "#FCEE0A"},
		bad:          lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#FF3366"},
		pruner:       lipgloss.AdaptiveColor{Light: "#9333EA", Dark: "#E879F9"},
		plan:         lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#00F0FF"},
		cost:         lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#39FF14"},
		muted:        lipgloss.AdaptiveColor{Light: "#475569", Dark: "#9D8EC4"},
		faint:        lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#4A2C6B"},
		border:       lipgloss.ThickBorder(),
		promptGlyph:  "▸",
		toolHead:     "█",
		toolRailChar: "┃",
		toolTail:     "┗",
	},
	{
		info: ThemeInfo{
			Name:        "catppuccin",
			Tagline:     "Catppuccin Mocha",
			Description: "Cozy velvet mauve, peach, sky, mint & rosewater pastel joy",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E6E9EF", Dark: "#313244"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#1E1E2E"},
		brand:        lipgloss.AdaptiveColor{Light: "#8839EF", Dark: "#CBA6F7"},
		accent2:      lipgloss.AdaptiveColor{Light: "#FE640B", Dark: "#FAB387"},
		user:         lipgloss.AdaptiveColor{Light: "#D20F39", Dark: "#F5C2E7"},
		assistant:    lipgloss.AdaptiveColor{Light: "#4C4F69", Dark: "#CDD6F4"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#7C7F93", Dark: "#9399B2"},
		tool:         lipgloss.AdaptiveColor{Light: "#04A5E5", Dark: "#89DCEB"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#179299", Dark: "#94E2D5"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#5C5F77", Dark: "#BAC2DE"},
		ok:           lipgloss.AdaptiveColor{Light: "#40A02B", Dark: "#A6E3A1"},
		warn:         lipgloss.AdaptiveColor{Light: "#DF8E1D", Dark: "#F9E2AF"},
		bad:          lipgloss.AdaptiveColor{Light: "#D20F39", Dark: "#F38BA8"},
		pruner:       lipgloss.AdaptiveColor{Light: "#EA76CB", Dark: "#F5C2E7"},
		plan:         lipgloss.AdaptiveColor{Light: "#179299", Dark: "#94E2D5"},
		cost:         lipgloss.AdaptiveColor{Light: "#40A02B", Dark: "#A6E3A1"},
		muted:        lipgloss.AdaptiveColor{Light: "#6C6F85", Dark: "#A6ADC8"},
		faint:        lipgloss.AdaptiveColor{Light: "#9CA0B0", Dark: "#585B70"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "╰",
	},
	{
		info: ThemeInfo{
			Name:        "gruvbox",
			Tagline:     "Gruvbox Retro Craft",
			Description: "Warm roasted coffee, burnt orange, mustard gold & double-line frames",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EBDBB2", Dark: "#3C3836"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FBF1C7", Dark: "#1D2021"},
		brand:        lipgloss.AdaptiveColor{Light: "#AF3A03", Dark: "#FE8019"},
		accent2:      lipgloss.AdaptiveColor{Light: "#B57614", Dark: "#FABD2F"},
		user:         lipgloss.AdaptiveColor{Light: "#9D0006", Dark: "#FABD2F"},
		assistant:    lipgloss.AdaptiveColor{Light: "#282828", Dark: "#EBDBB2"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#7C6F64", Dark: "#A89984"},
		tool:         lipgloss.AdaptiveColor{Light: "#076678", Dark: "#83A598"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#427B58", Dark: "#8EC07C"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#504945", Dark: "#D5C4A1"},
		ok:           lipgloss.AdaptiveColor{Light: "#79740E", Dark: "#B8BB26"},
		warn:         lipgloss.AdaptiveColor{Light: "#B57614", Dark: "#FABD2F"},
		bad:          lipgloss.AdaptiveColor{Light: "#9D0006", Dark: "#FB4934"},
		pruner:       lipgloss.AdaptiveColor{Light: "#8F3F71", Dark: "#D3869B"},
		plan:         lipgloss.AdaptiveColor{Light: "#427B58", Dark: "#8EC07C"},
		cost:         lipgloss.AdaptiveColor{Light: "#79740E", Dark: "#B8BB26"},
		muted:        lipgloss.AdaptiveColor{Light: "#665C54", Dark: "#A89984"},
		faint:        lipgloss.AdaptiveColor{Light: "#A89984", Dark: "#665C54"},
		border:       lipgloss.DoubleBorder(),
		promptGlyph:  "»",
		toolHead:     "║",
		toolRailChar: "║",
		toolTail:     "╚",
	},
	{
		info: ThemeInfo{
			Name:        "dracula",
			Tagline:     "Dracula Velvet",
			Description: "Vivid orchid purple, electric pink, vampire green & crisp white",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EDE9FE", Dark: "#343746"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#1E1F29"},
		brand:        lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#BD93F9"},
		accent2:      lipgloss.AdaptiveColor{Light: "#DB2777", Dark: "#FF79C6"},
		user:         lipgloss.AdaptiveColor{Light: "#BE185D", Dark: "#FF79C6"},
		assistant:    lipgloss.AdaptiveColor{Light: "#1E1B4B", Dark: "#F8F8F2"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3D8"},
		tool:         lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#8BE9FD"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#7C3AED", Dark: "#BD93F9"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#334155", Dark: "#E2E8F0"},
		ok:           lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#50FA7B"},
		warn:         lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FFB86C"},
		bad:          lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#FF5555"},
		pruner:       lipgloss.AdaptiveColor{Light: "#9333EA", Dark: "#FF79C6"},
		plan:         lipgloss.AdaptiveColor{Light: "#0891B2", Dark: "#8BE9FD"},
		cost:         lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#50FA7B"},
		muted:        lipgloss.AdaptiveColor{Light: "#475569", Dark: "#95A2C9"},
		faint:        lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#44475A"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "sunset",
			Tagline:     "Outrun Sunset",
			Description: "Blazing tangerine, molten gold, coral rose & turquoise waves",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#FFF1E6", Dark: "#261433"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#160B21"},
		brand:        lipgloss.AdaptiveColor{Light: "#EA580C", Dark: "#FF6B35"},
		accent2:      lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FFD166"},
		user:         lipgloss.AdaptiveColor{Light: "#C2410C", Dark: "#FFD166"},
		assistant:    lipgloss.AdaptiveColor{Light: "#1C1917", Dark: "#FFF8F0"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#78716C", Dark: "#B899C8"},
		tool:         lipgloss.AdaptiveColor{Light: "#0D9488", Dark: "#06D6A0"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#E11D48", Dark: "#FF4D8D"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#44403C", Dark: "#EADCE8"},
		ok:           lipgloss.AdaptiveColor{Light: "#059669", Dark: "#06D6A0"},
		warn:         lipgloss.AdaptiveColor{Light: "#D97706", Dark: "#FFD166"},
		bad:          lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#FF4D6D"},
		pruner:       lipgloss.AdaptiveColor{Light: "#DB2777", Dark: "#FF4D8D"},
		plan:         lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#4CC9F0"},
		cost:         lipgloss.AdaptiveColor{Light: "#059669", Dark: "#06D6A0"},
		muted:        lipgloss.AdaptiveColor{Light: "#57534E", Dark: "#B89CC6"},
		faint:        lipgloss.AdaptiveColor{Light: "#A8A29E", Dark: "#522D6D"},
		border:       lipgloss.ThickBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "┃",
		toolTail:     "┗",
	},
	{
		info: ThemeInfo{
			Name:        "nord",
			Tagline:     "Nordic Aurora",
			Description: "Frosty polar ice, glacier blue, aurora mint & calm snow prose",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E5E9F0", Dark: "#3B4252"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#2E3440"},
		brand:        lipgloss.AdaptiveColor{Light: "#2E5A88", Dark: "#88C0D0"},
		accent2:      lipgloss.AdaptiveColor{Light: "#4C566A", Dark: "#81A1C1"},
		user:         lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#EBCB8B"},
		assistant:    lipgloss.AdaptiveColor{Light: "#2E3440", Dark: "#ECEFF4"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#8F9BB3"},
		tool:         lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#8FBCBB"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#5E81AC", Dark: "#81A1C1"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#434C5E", Dark: "#D8DEE9"},
		ok:           lipgloss.AdaptiveColor{Light: "#3B7A57", Dark: "#A3BE8C"},
		warn:         lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#EBCB8B"},
		bad:          lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#BF616A"},
		pruner:       lipgloss.AdaptiveColor{Light: "#7E22CE", Dark: "#B48EAD"},
		plan:         lipgloss.AdaptiveColor{Light: "#0F766E", Dark: "#88C0D0"},
		cost:         lipgloss.AdaptiveColor{Light: "#3B7A57", Dark: "#A3BE8C"},
		muted:        lipgloss.AdaptiveColor{Light: "#4C566A", Dark: "#9AA5BE"},
		faint:        lipgloss.AdaptiveColor{Light: "#94A3B8", Dark: "#4C566A"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "╰",
	},
	{
		info: ThemeInfo{
			Name:        "matrix",
			Tagline:     "Phosphor CRT",
			Description: "Electric phosphor green, neon mint, acid lime & sharp CRT frames",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#DCFCE7", Dark: "#092112"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#031208"},
		brand:        lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#00FF66"},
		accent2:      lipgloss.AdaptiveColor{Light: "#65A30D", Dark: "#CCFF00"},
		user:         lipgloss.AdaptiveColor{Light: "#166534", Dark: "#CCFF00"},
		assistant:    lipgloss.AdaptiveColor{Light: "#052E16", Dark: "#D1FFE0"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#4D7C0F", Dark: "#4ADE80"},
		tool:         lipgloss.AdaptiveColor{Light: "#047857", Dark: "#00FFAA"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#16A34A", Dark: "#00CC52"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#14532D", Dark: "#A7F3D0"},
		ok:           lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#00FF66"},
		warn:         lipgloss.AdaptiveColor{Light: "#CA8A04", Dark: "#CCFF00"},
		bad:          lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#FF4D4D"},
		pruner:       lipgloss.AdaptiveColor{Light: "#0D9488", Dark: "#2DD4BF"},
		plan:         lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#00FFAA"},
		cost:         lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#CCFF00"},
		muted:        lipgloss.AdaptiveColor{Light: "#3F6212", Dark: "#4D9A6A"},
		faint:        lipgloss.AdaptiveColor{Light: "#86EFAC", Dark: "#14532D"},
		border:       lipgloss.NormalBorder(),
		promptGlyph:  ">",
		toolHead:     "█",
		toolRailChar: "│",
		toolTail:     "└",
	},
}

// activeThemeName records the currently applied palette name.
var activeThemeName = "tokyo"

// Themes returns all available TUI themes in display order.
func Themes() []ThemeInfo {
	out := make([]ThemeInfo, len(themePalettes))
	for i, p := range themePalettes {
		out[i] = p.info
	}
	return out
}

// ActiveTheme returns the name of the currently applied TUI theme.
func ActiveTheme() string {
	return activeThemeName
}

// NormalizeTheme resolves a theme name (case-insensitive) or returns "tokyo".
func NormalizeTheme(name string) string {
	clean := strings.ToLower(strings.TrimSpace(name))
	if clean == "signal" || clean == "default" {
		return "tokyo"
	}
	for _, p := range themePalettes {
		if p.info.Name == clean {
			return p.info.Name
		}
	}
	return "tokyo"
}

var (
	colorSurface   lipgloss.AdaptiveColor
	colorPillFg    lipgloss.AdaptiveColor
	colorBrand     lipgloss.AdaptiveColor
	colorAccent2   lipgloss.AdaptiveColor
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
	styleBadgePruner    lipgloss.Style
	styleHeading        lipgloss.Style
	styleKey            lipgloss.Style
	styleVal            lipgloss.Style
	styleBanner         lipgloss.Style
	styleBannerSub      lipgloss.Style
	styleNotice         lipgloss.Style
	styleError          lipgloss.Style
	styleSpinner        lipgloss.Style
)

var (
	glyphPrompt   = "❯"
	glyphToolHead = "▐"
	glyphToolRail = "│"
	glyphToolTail = "└"
)

const (
	glyphOK       = "✓"
	glyphBad      = "✗"
	glyphPrune    = "✂"
	glyphReason   = "┄"
	glyphPlanNow  = "▸"
	glyphPlanTodo = "○"
	glyphStar     = "★"
)

// ApplyTheme activates a named theme and refreshes all TUI styles, pills,
// borders, and glyphs. Unknown names fall back to "tokyo".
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

	colorSurface = p.surface
	colorPillFg = p.pillFg
	colorBrand = p.brand
	colorAccent2 = p.accent2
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

	glyphPrompt = p.promptGlyph
	glyphToolHead = p.toolHead
	glyphToolRail = p.toolRailChar
	glyphToolTail = p.toolTail

	// Conversation lanes: bold brand mark + vivid user text, crisp assistant prose.
	styleUserMark = lipgloss.NewStyle().Foreground(colorBrand).Bold(true)
	styleUserText = lipgloss.NewStyle().Foreground(colorUser).Bold(true)
	styleAssistant = lipgloss.NewStyle().Foreground(colorAssistant)
	styleReasoning = lipgloss.NewStyle().Foreground(colorReasoning).Italic(true)
	stylePruner = lipgloss.NewStyle().Foreground(colorPruner).Bold(true)
	stylePlan = lipgloss.NewStyle().Foreground(colorPlan).Bold(true)

	// Tool cards: distinct name, colored rail, readable args, vivid outcome.
	styleToolName = lipgloss.NewStyle().Foreground(colorTool).Bold(true)
	styleToolArgs = lipgloss.NewStyle().Foreground(colorToolArgs)
	styleToolRail = lipgloss.NewStyle().Foreground(colorToolRail)
	styleToolOK = lipgloss.NewStyle().Foreground(colorOK).Bold(true)
	styleToolBad = lipgloss.NewStyle().Foreground(colorBad).Bold(true)

	// Composer box uses the theme's own border geometry!
	styleInputFrame = lipgloss.NewStyle().
		Border(p.border).
		BorderForeground(colorFaint).
		Padding(0, 1)
	styleInputFrameBusy = styleInputFrame.BorderForeground(colorBrand)

	// Status bar: true color-coded pills with distinct surface & accent fills!
	styleStatus = lipgloss.NewStyle().Foreground(colorMuted)
	styleStatusKey = lipgloss.NewStyle().Foreground(colorAssistant).Background(colorSurface).Padding(0, 1).Bold(true)
	styleStatusModel = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorBrand).Padding(0, 1).Bold(true)
	styleStatusRoute = lipgloss.NewStyle().Foreground(colorTool).Background(colorSurface).Padding(0, 1)
	styleStatusCost = lipgloss.NewStyle().Foreground(colorCost).Background(colorSurface).Padding(0, 1).Bold(true)
	styleStatusCache = lipgloss.NewStyle().Foreground(colorPlan).Background(colorSurface).Padding(0, 1)

	styleBadgeOn = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorOK).Padding(0, 1).Bold(true)
	styleBadgeWarn = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorWarn).Padding(0, 1).Bold(true)
	styleBadgeBad = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorBad).Padding(0, 1).Bold(true)
	styleBadgeInfo = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorAccent2).Padding(0, 1).Bold(true)
	styleBadgePruner = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorPruner).Padding(0, 1).Bold(true)

	// Dashboard & Banner
	styleHeading = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorBrand).Padding(0, 1).Bold(true)
	styleKey = lipgloss.NewStyle().Foreground(colorMuted)
	styleVal = lipgloss.NewStyle().Foreground(colorAssistant).Bold(true)

	styleBanner = lipgloss.NewStyle().Foreground(colorPillFg).Background(colorBrand).Padding(0, 1).Bold(true)
	styleBannerSub = lipgloss.NewStyle().Foreground(colorAccent2).Background(colorSurface).Padding(0, 1).Bold(true)
	styleNotice = lipgloss.NewStyle().Foreground(colorMuted)
	styleError = lipgloss.NewStyle().Foreground(colorBad).Bold(true)
	styleSpinner = lipgloss.NewStyle().Foreground(colorBrand)

	return resolved
}

// RenderThemeShowcase prints a live, full-color swatch card of every theme so
// the user can visually compare all 8 themes right in the terminal.
func RenderThemeShowcase() string {
	var lines []string
	lines = append(lines, indent+styleHeading.Render("TUI THEMES")+" "+styleStatus.Render("use /theme <name> or /theme to pick"))
	for _, p := range themePalettes {
		mark := "  "
		if p.info.Name == activeThemeName {
			mark = styleToolOK.Render("● ")
		}
		pill := lipgloss.NewStyle().Foreground(p.pillFg).Background(p.brand).Padding(0, 1).Bold(true).Render(fmt.Sprintf("%-10s", p.info.Name))
		sw1 := lipgloss.NewStyle().Background(p.brand).Render("  ")
		sw2 := lipgloss.NewStyle().Background(p.accent2).Render("  ")
		sw3 := lipgloss.NewStyle().Background(p.tool).Render("  ")
		sw4 := lipgloss.NewStyle().Background(p.ok).Render("  ")
		sw5 := lipgloss.NewStyle().Background(p.warn).Render("  ")
		sw6 := lipgloss.NewStyle().Background(p.bad).Render("  ")
		tag := lipgloss.NewStyle().Foreground(p.brand).Bold(true).Render(p.info.Tagline)
		lines = append(lines, fmt.Sprintf("%s%s%s %s%s%s%s%s%s  %s", indent, mark, pill, sw1, sw2, sw3, sw4, sw5, sw6, tag))
	}
	return strings.Join(lines, "\n")
}

func init() {
	ApplyTheme("tokyo")
}
