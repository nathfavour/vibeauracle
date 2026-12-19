package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// TUI palette: restrained slate surfaces with cool accents.
var (
	TuiBg          = lipgloss.Color("#0B1120")
	TuiSurface     = lipgloss.Color("#0F172A")
	TuiSurfaceAlt  = lipgloss.Color("#162033")
	TuiBorder      = lipgloss.Color("#243044")
	TuiBorderFocus = lipgloss.Color("#38BDF8")
	TuiText        = lipgloss.Color("#E5E7EB")
	TuiMuted       = lipgloss.Color("#7C899E")
	TuiFaint       = lipgloss.Color("#48566B")
	TuiAccent      = lipgloss.Color("#7DD3FC")
	TuiAccentDeep  = lipgloss.Color("#38BDF8")
	TuiViolet      = lipgloss.Color("#A78BFA")
	TuiSuccess     = lipgloss.Color("#34D399")
	TuiWarning     = lipgloss.Color("#FBBF24")
	TuiError       = lipgloss.Color("#F87171")
	TuiUser        = lipgloss.Color("#C4B5FD")
	TuiAssistant   = lipgloss.Color("#67E8F9")
)

func tuiBadge(text string, fg, bg lipgloss.Color) string {
	return lipgloss.NewStyle().
		Foreground(fg).
		Background(bg).
		Bold(true).
		Padding(0, 1).
		Render(text)
}

func tuiTruncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}

func tuiVisibleTruncate(s string, width int) string {
	if width <= 0 || lipgloss.Width(s) <= width {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && lipgloss.Width(string(r)) > width {
		r = r[:len(r)-1]
	}
	if len(r) == 0 {
		return ""
	}
	if width > 1 {
		r[len(r)-1] = '…'
	}
	return string(r)
}

func tuiTruncateLeft(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return "…" + string(r[len(r)-(max-1):])
}

func tuiSectionTitle(title string, width int) string {
	label := lipgloss.NewStyle().Foreground(TuiMuted).Bold(true).Render(strings.ToUpper(title))
	fill := width - lipgloss.Width(label) - 1
	if fill <= 0 {
		return label
	}
	return label + " " + lipgloss.NewStyle().Foreground(TuiBorder).Render(strings.Repeat("─", fill))
}

func tuiMeter(label string, pct float64, width int, color lipgloss.Color) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	if width < 2 {
		width = 2
	}
	filled := int(pct/100*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	bar := lipgloss.NewStyle().Foreground(color).Render(strings.Repeat("▰", filled)) +
		lipgloss.NewStyle().Foreground(TuiBorder).Render(strings.Repeat("▱", width-filled))
	return fmt.Sprintf("%s %s %3.0f%%", lipgloss.NewStyle().Foreground(TuiMuted).Render(label), bar, pct)
}

func tuiPhaseColor(phase string) lipgloss.Color {
	switch phase {
	case "thinking", "queued":
		return TuiAccent
	case "executing", "observing":
		return TuiViolet
	case "done":
		return TuiSuccess
	case "stopped", "awaiting":
		return TuiWarning
	case "error", "canceled":
		return TuiError
	default:
		return TuiMuted
	}
}

func tuiStepColor(step string) lipgloss.Color {
	switch strings.ToLower(step) {
	case "done", "success", "complete":
		return TuiSuccess
	case "error", "failed", "limit", "intervention":
		return TuiWarning
	case "exec", "tool", "executing", "patch", "scm", "testing":
		return TuiViolet
	case "response", "think", "loop", "prompt", "memory":
		return TuiAccent
	default:
		return TuiMuted
	}
}

func tuiPanelStyle(focused bool) lipgloss.Style {
	border := TuiBorder
	if focused {
		border = TuiBorderFocus
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(0, 1)
}
