package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorAccent  = lipgloss.AdaptiveColor{Light: "#0B57D0", Dark: "#7CACF8"}
	colorSuccess = lipgloss.AdaptiveColor{Light: "#137333", Dark: "#81C995"}
	colorWarn    = lipgloss.AdaptiveColor{Light: "#B06000", Dark: "#FDD663"}
	colorDanger  = lipgloss.AdaptiveColor{Light: "#C5221F", Dark: "#F28B82"}
	colorMuted   = lipgloss.AdaptiveColor{Light: "#5F6368", Dark: "#9AA0A6"}
	colorBorder  = lipgloss.AdaptiveColor{Light: "#DADCE0", Dark: "#3C4043"}
	colorFocus   = lipgloss.AdaptiveColor{Light: "#0B57D0", Dark: "#8AB4F8"}

	styleAppHeader = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleTabActive = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#202124"}).
			Background(colorAccent).
			Padding(0, 1)

	styleTabInactive = lipgloss.NewStyle().
				Foreground(colorMuted).
				Padding(0, 1)

	styleAgentPill = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorSuccess).
			Padding(0, 1)

	stylePane = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Padding(0, 1)

	stylePaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorFocus).
				Padding(0, 1)

	styleTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleSelectedRow = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorAccent)

	styleMuted = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleTag = lipgloss.NewStyle().
			Foreground(colorSuccess).
			Bold(true)

	styleNewBadge = lipgloss.NewStyle().
			Foreground(colorWarn).
			Bold(true)

	styleWarn = lipgloss.NewStyle().
			Foreground(colorWarn).
			Bold(true)

	styleError = lipgloss.NewStyle().
			Foreground(colorDanger).
			Bold(true)

	styleDiffAdd = lipgloss.NewStyle().
			Foreground(colorSuccess)

	styleDiffDel = lipgloss.NewStyle().
			Foreground(colorDanger)

	styleDiffHunk = lipgloss.NewStyle().
			Foreground(colorAccent)

	styleHelpBar = lipgloss.NewStyle().
			Foreground(colorMuted)
)
