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

// palette defines a serious, characteristic visual identity for both light
// and dark terminals — fine wine, washi matcha, Prussian ink, Tuscan sienna,
// aged cognac, imperial aubergine, petrol verdigris, and gallery graphite.
type palette struct {
	info ThemeInfo

	surface   lipgloss.AdaptiveColor
	pillFg    lipgloss.AdaptiveColor
	brand     lipgloss.AdaptiveColor
	accent2   lipgloss.AdaptiveColor
	user      lipgloss.AdaptiveColor
	assistant lipgloss.AdaptiveColor
	reasoning lipgloss.AdaptiveColor
	tool      lipgloss.AdaptiveColor
	toolRail  lipgloss.AdaptiveColor
	toolArgs  lipgloss.AdaptiveColor
	ok        lipgloss.AdaptiveColor
	warn      lipgloss.AdaptiveColor
	bad       lipgloss.AdaptiveColor
	pruner    lipgloss.AdaptiveColor
	plan      lipgloss.AdaptiveColor
	cost      lipgloss.AdaptiveColor
	muted     lipgloss.AdaptiveColor
	faint     lipgloss.AdaptiveColor

	border       lipgloss.Border
	promptGlyph  string
	toolHead     string
	toolRailChar string
	toolTail     string
}

var themePalettes = []palette{
	{
		info: ThemeInfo{
			Name:        "bordeaux",
			Tagline:     "Bordeaux & Cream",
			Description: "Fine oxblood wine, vintage cream & antique champagne",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EEE4D8", Dark: "#27141B"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FCF8F3", Dark: "#18070B"},
		brand:        lipgloss.AdaptiveColor{Light: "#721C2C", Dark: "#C94A5F"},
		accent2:      lipgloss.AdaptiveColor{Light: "#9E5260", Dark: "#D4A373"},
		user:         lipgloss.AdaptiveColor{Light: "#721C2C", Dark: "#F5C6CE"},
		assistant:    lipgloss.AdaptiveColor{Light: "#261217", Dark: "#F3E8E2"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#754A54", Dark: "#A38288"},
		tool:         lipgloss.AdaptiveColor{Light: "#5B3A42", Dark: "#D4A373"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#9E5260", Dark: "#8F3849"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#4A2630", Dark: "#D6C0B8"},
		ok:           lipgloss.AdaptiveColor{Light: "#2D5E40", Dark: "#6CA87D"},
		warn:         lipgloss.AdaptiveColor{Light: "#9A6520", Dark: "#D4A373"},
		bad:          lipgloss.AdaptiveColor{Light: "#9E1B32", Dark: "#E05A6D"},
		pruner:       lipgloss.AdaptiveColor{Light: "#6B2D5C", Dark: "#C284B5"},
		plan:         lipgloss.AdaptiveColor{Light: "#2D5E40", Dark: "#7DB892"},
		cost:         lipgloss.AdaptiveColor{Light: "#2D5E40", Dark: "#8BC49B"},
		muted:        lipgloss.AdaptiveColor{Light: "#754A54", Dark: "#A38288"},
		faint:        lipgloss.AdaptiveColor{Light: "#BFA397", Dark: "#572E3C"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "matcha",
			Tagline:     "Kyoto Matcha & Washi",
			Description: "Ceremonial forest green, natural washi & bamboo gold",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E6E8DA", Dark: "#1A2720"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#F8F8F0", Dark: "#0A140E"},
		brand:        lipgloss.AdaptiveColor{Light: "#2B593F", Dark: "#6CA87D"},
		accent2:      lipgloss.AdaptiveColor{Light: "#8C6D3F", Dark: "#C8A96E"},
		user:         lipgloss.AdaptiveColor{Light: "#1F4430", Dark: "#CBE8D2"},
		assistant:    lipgloss.AdaptiveColor{Light: "#16231B", Dark: "#E7EDE6"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#526959", Dark: "#869C8B"},
		tool:         lipgloss.AdaptiveColor{Light: "#6E542E", Dark: "#C8A96E"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#2B593F", Dark: "#487A58"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#2D4234", Dark: "#C0CFC2"},
		ok:           lipgloss.AdaptiveColor{Light: "#2B593F", Dark: "#6CA87D"},
		warn:         lipgloss.AdaptiveColor{Light: "#8C6D3F", Dark: "#C8A96E"},
		bad:          lipgloss.AdaptiveColor{Light: "#A3342C", Dark: "#D96B62"},
		pruner:       lipgloss.AdaptiveColor{Light: "#5C4768", Dark: "#B192C2"},
		plan:         lipgloss.AdaptiveColor{Light: "#2B593F", Dark: "#7DC291"},
		cost:         lipgloss.AdaptiveColor{Light: "#2B593F", Dark: "#8BC49B"},
		muted:        lipgloss.AdaptiveColor{Light: "#526959", Dark: "#869C8B"},
		faint:        lipgloss.AdaptiveColor{Light: "#A7B497", Dark: "#395445"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "╰",
	},
	{
		info: ThemeInfo{
			Name:        "prussian",
			Tagline:     "Prussian Ink & Brass",
			Description: "Maritime navy ink, antique brass & heavy cotton paper",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E4E8EF", Dark: "#18243B"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#F8F9FB", Dark: "#091221"},
		brand:        lipgloss.AdaptiveColor{Light: "#1B3B6F", Dark: "#6899DC"},
		accent2:      lipgloss.AdaptiveColor{Light: "#9A7438", Dark: "#D4A95A"},
		user:         lipgloss.AdaptiveColor{Light: "#1B3B6F", Dark: "#D4A95A"},
		assistant:    lipgloss.AdaptiveColor{Light: "#101B2D", Dark: "#E7EDF6"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#4E6280", Dark: "#8298B8"},
		tool:         lipgloss.AdaptiveColor{Light: "#7A5B28", Dark: "#D4A95A"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#1B3B6F", Dark: "#426CA8"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#273954", Dark: "#BFD0E6"},
		ok:           lipgloss.AdaptiveColor{Light: "#256348", Dark: "#64AD89"},
		warn:         lipgloss.AdaptiveColor{Light: "#9A7438", Dark: "#D4A95A"},
		bad:          lipgloss.AdaptiveColor{Light: "#9E2A2B", Dark: "#DC6868"},
		pruner:       lipgloss.AdaptiveColor{Light: "#5A3D6E", Dark: "#AE8AC7"},
		plan:         lipgloss.AdaptiveColor{Light: "#1B3B6F", Dark: "#7EB0F0"},
		cost:         lipgloss.AdaptiveColor{Light: "#256348", Dark: "#78C29D"},
		muted:        lipgloss.AdaptiveColor{Light: "#4E6280", Dark: "#8298B8"},
		faint:        lipgloss.AdaptiveColor{Light: "#A2B0C6", Dark: "#374F78"},
		border:       lipgloss.NormalBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "terracotta",
			Tagline:     "Sienna & Limestone",
			Description: "Tuscan terracotta clay, travertine stone & olive",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EBE0D4", Dark: "#2A1E19"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FBF6F1", Dark: "#1A0B06"},
		brand:        lipgloss.AdaptiveColor{Light: "#A64226", Dark: "#DB6E4C"},
		accent2:      lipgloss.AdaptiveColor{Light: "#5F6B4E", Dark: "#C9A67D"},
		user:         lipgloss.AdaptiveColor{Light: "#8F361D", Dark: "#F5C2AF"},
		assistant:    lipgloss.AdaptiveColor{Light: "#291B14", Dark: "#F3E9E0"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#785848", Dark: "#A18878"},
		tool:         lipgloss.AdaptiveColor{Light: "#4E5C3E", Dark: "#A6B88D"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#A64226", Dark: "#9C4E35"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#4C3327", Dark: "#D4C0B0"},
		ok:           lipgloss.AdaptiveColor{Light: "#3C6644", Dark: "#78A878"},
		warn:         lipgloss.AdaptiveColor{Light: "#996528", Dark: "#C9A67D"},
		bad:          lipgloss.AdaptiveColor{Light: "#9C2B23", Dark: "#E05C4F"},
		pruner:       lipgloss.AdaptiveColor{Light: "#703B52", Dark: "#C488A2"},
		plan:         lipgloss.AdaptiveColor{Light: "#3C6644", Dark: "#8FBF8F"},
		cost:         lipgloss.AdaptiveColor{Light: "#3C6644", Dark: "#8FBF8F"},
		muted:        lipgloss.AdaptiveColor{Light: "#785848", Dark: "#A18878"},
		faint:        lipgloss.AdaptiveColor{Light: "#BAA18B", Dark: "#594034"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "espresso",
			Tagline:     "Espresso & Cognac",
			Description: "Aged saddle leather, dark walnut & warm parchment",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E8DCCB", Dark: "#261D16"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FAF5EC", Dark: "#170D05"},
		brand:        lipgloss.AdaptiveColor{Light: "#8A4B16", Dark: "#D48842"},
		accent2:      lipgloss.AdaptiveColor{Light: "#6D5643", Dark: "#C4A273"},
		user:         lipgloss.AdaptiveColor{Light: "#753E10", Dark: "#F0CCA4"},
		assistant:    lipgloss.AdaptiveColor{Light: "#231810", Dark: "#F0E6D8"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#705742", Dark: "#9C8873"},
		tool:         lipgloss.AdaptiveColor{Light: "#5E4836", Dark: "#C4A273"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#8A4B16", Dark: "#946030"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#463222", Dark: "#CFBEAA"},
		ok:           lipgloss.AdaptiveColor{Light: "#3A6642", Dark: "#7EAB7B"},
		warn:         lipgloss.AdaptiveColor{Light: "#9A6520", Dark: "#D4A359"},
		bad:          lipgloss.AdaptiveColor{Light: "#9C2F24", Dark: "#DE6456"},
		pruner:       lipgloss.AdaptiveColor{Light: "#6B3F52", Dark: "#BA8A9E"},
		plan:         lipgloss.AdaptiveColor{Light: "#3A6642", Dark: "#92BF8F"},
		cost:         lipgloss.AdaptiveColor{Light: "#3A6642", Dark: "#92BF8F"},
		muted:        lipgloss.AdaptiveColor{Light: "#705742", Dark: "#9C8873"},
		faint:        lipgloss.AdaptiveColor{Light: "#B59E80", Dark: "#544030"},
		border:       lipgloss.DoubleBorder(),
		promptGlyph:  "»",
		toolHead:     "║",
		toolRailChar: "║",
		toolTail:     "╚",
	},
	{
		info: ThemeInfo{
			Name:        "aubergine",
			Tagline:     "Aubergine & Alabaster",
			Description: "Imperial fig, smoked plum & cool alabaster",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EAE4EF", Dark: "#241A30"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FBF9FC", Dark: "#160A1F"},
		brand:        lipgloss.AdaptiveColor{Light: "#5C2D6E", Dark: "#B37FD1"},
		accent2:      lipgloss.AdaptiveColor{Light: "#7E648C", Dark: "#C7A978"},
		user:         lipgloss.AdaptiveColor{Light: "#5C2D6E", Dark: "#DFC2F2"},
		assistant:    lipgloss.AdaptiveColor{Light: "#1F1428", Dark: "#EFE9F5"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#68517A", Dark: "#9986AD"},
		tool:         lipgloss.AdaptiveColor{Light: "#4D3D6B", Dark: "#9FB4DB"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#5C2D6E", Dark: "#7B5394"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#3F2B4F", Dark: "#CDC0DB"},
		ok:           lipgloss.AdaptiveColor{Light: "#2F664B", Dark: "#6CAD8C"},
		warn:         lipgloss.AdaptiveColor{Light: "#8C6528", Dark: "#C7A978"},
		bad:          lipgloss.AdaptiveColor{Light: "#A32645", Dark: "#E05C7A"},
		pruner:       lipgloss.AdaptiveColor{Light: "#5C2D6E", Dark: "#B37FD1"},
		plan:         lipgloss.AdaptiveColor{Light: "#2F664B", Dark: "#7DC2A0"},
		cost:         lipgloss.AdaptiveColor{Light: "#2F664B", Dark: "#7DC2A0"},
		muted:        lipgloss.AdaptiveColor{Light: "#68517A", Dark: "#9986AD"},
		faint:        lipgloss.AdaptiveColor{Light: "#B4A1C4", Dark: "#513B69"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "╰",
	},
	{
		info: ThemeInfo{
			Name:        "slate",
			Tagline:     "Verdigris & Copper",
			Description: "Architectural petrol teal, burnished copper & mineral mist",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#E0EAEB", Dark: "#18292D"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#F7FAFA", Dark: "#081517"},
		brand:        lipgloss.AdaptiveColor{Light: "#1B5E63", Dark: "#4FA8AD"},
		accent2:      lipgloss.AdaptiveColor{Light: "#9C5A3C", Dark: "#D48B66"},
		user:         lipgloss.AdaptiveColor{Light: "#164D52", Dark: "#D48B66"},
		assistant:    lipgloss.AdaptiveColor{Light: "#112326", Dark: "#E5F0F1"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#4B6B70", Dark: "#809FA3"},
		tool:         lipgloss.AdaptiveColor{Light: "#8A4D32", Dark: "#D48B66"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#1B5E63", Dark: "#3B7A7E"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#264348", Dark: "#BCD1D4"},
		ok:           lipgloss.AdaptiveColor{Light: "#25664B", Dark: "#62AD89"},
		warn:         lipgloss.AdaptiveColor{Light: "#9C5A3C", Dark: "#D48B66"},
		bad:          lipgloss.AdaptiveColor{Light: "#A3332D", Dark: "#DE665B"},
		pruner:       lipgloss.AdaptiveColor{Light: "#5B436E", Dark: "#A88AC2"},
		plan:         lipgloss.AdaptiveColor{Light: "#1B5E63", Dark: "#67BEC2"},
		cost:         lipgloss.AdaptiveColor{Light: "#25664B", Dark: "#78C29D"},
		muted:        lipgloss.AdaptiveColor{Light: "#4B6B70", Dark: "#809FA3"},
		faint:        lipgloss.AdaptiveColor{Light: "#9BB5B8", Dark: "#385961"},
		border:       lipgloss.RoundedBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
	{
		info: ThemeInfo{
			Name:        "obsidian",
			Tagline:     "Graphite & Chalk",
			Description: "Minimalist architectural monochrome — gallery chalk & carbon",
		},
		surface:      lipgloss.AdaptiveColor{Light: "#EFEFE9", Dark: "#171A22"},
		pillFg:       lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#0C0D10"},
		brand:        lipgloss.AdaptiveColor{Light: "#141413", Dark: "#EEF0F4"},
		accent2:      lipgloss.AdaptiveColor{Light: "#5A6373", Dark: "#9AA1B2"},
		user:         lipgloss.AdaptiveColor{Light: "#141413", Dark: "#FFFFFF"},
		assistant:    lipgloss.AdaptiveColor{Light: "#1C1E24", Dark: "#DCE0E8"},
		reasoning:    lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#788091"},
		tool:         lipgloss.AdaptiveColor{Light: "#323842", Dark: "#B8C0D0"},
		toolRail:     lipgloss.AdaptiveColor{Light: "#9CA3AF", Dark: "#474E5E"},
		toolArgs:     lipgloss.AdaptiveColor{Light: "#4B5563", Dark: "#A6AEBF"},
		ok:           lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"},
		warn:         lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"},
		bad:          lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"},
		pruner:       lipgloss.AdaptiveColor{Light: "#52525B", Dark: "#A1A1AA"},
		plan:         lipgloss.AdaptiveColor{Light: "#141413", Dark: "#EEF0F4"},
		cost:         lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#86EFAC"},
		muted:        lipgloss.AdaptiveColor{Light: "#5A6373", Dark: "#8B93A4"},
		faint:        lipgloss.AdaptiveColor{Light: "#C2C7D2", Dark: "#2F3544"},
		border:       lipgloss.NormalBorder(),
		promptGlyph:  "❯",
		toolHead:     "▐",
		toolRailChar: "│",
		toolTail:     "└",
	},
}

// activeThemeName records the currently applied palette name.
var activeThemeName = "bordeaux"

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

// NormalizeTheme resolves a theme name (case-insensitive) or returns "bordeaux".
func NormalizeTheme(name string) string {
	clean := strings.ToLower(strings.TrimSpace(name))
	switch clean {
	case "", "default", "wine", "rose", "cyber":
		return "bordeaux"
	case "cobalt", "tokyo":
		return "prussian"
	case "amber", "gruvbox":
		return "espresso"
	case "emerald", "matrix":
		return "matcha"
	case "sunset":
		return "terracotta"
	case "violet", "dracula", "catppuccin":
		return "aubergine"
	case "nord", "verdigris":
		return "slate"
	case "graphite":
		return "obsidian"
	}
	for _, p := range themePalettes {
		if p.info.Name == clean {
			return p.info.Name
		}
	}
	return "bordeaux"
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
// borders, and glyphs. Unknown names fall back to "bordeaux".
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
		Border(p.border).
		BorderForeground(colorFaint).
		Padding(0, 1)
	styleInputFrameBusy = styleInputFrame.BorderForeground(colorBrand)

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
		sw1 := lipgloss.NewStyle().Background(p.surface).Render("  ")
		sw2 := lipgloss.NewStyle().Background(p.brand).Render("  ")
		sw3 := lipgloss.NewStyle().Background(p.accent2).Render("  ")
		sw4 := lipgloss.NewStyle().Background(p.ok).Render("  ")
		sw5 := lipgloss.NewStyle().Background(p.bad).Render("  ")
		tag := lipgloss.NewStyle().Foreground(p.brand).Bold(true).Render(p.info.Tagline)
		lines = append(lines, fmt.Sprintf("%s%s%s %s%s%s%s%s  %s", indent, mark, pill, sw1, sw2, sw3, sw4, sw5, tag))
	}
	return strings.Join(lines, "\n")
}

func init() {
	ApplyTheme("bordeaux")
}
