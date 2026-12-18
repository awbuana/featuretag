package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorAccent  = lipgloss.AdaptiveColor{Light: "#0B57D0", Dark: "#7CACF8"}
	colorSuccess = lipgloss.AdaptiveColor{Light: "#137333", Dark: "#81C995"}
	colorWarn    = lipgloss.AdaptiveColor{Light: "#B06000", Dark: "#FDD663"}
	colorDanger  = lipgloss.AdaptiveColor{Light: "#C5221F", Dark: "#F28B82"}
	colorMuted   = lipgloss.AdaptiveColor{Light: "#5F6368", Dark: "#9AA0A6"}

	styleTitle    = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	styleMuted    = lipgloss.NewStyle().Foreground(colorMuted)
	styleTag      = lipgloss.NewStyle().Bold(true).Foreground(colorSuccess)
	styleWarn     = lipgloss.NewStyle().Bold(true).Foreground(colorWarn)
	styleError    = lipgloss.NewStyle().Bold(true).Foreground(colorDanger)
	styleDiffAdd  = lipgloss.NewStyle().Foreground(colorSuccess)
	styleDiffDel  = lipgloss.NewStyle().Foreground(colorDanger)
	styleDiffHunk = lipgloss.NewStyle().Foreground(colorAccent)
	stylePane     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorAccent).Padding(0, 1)
)
