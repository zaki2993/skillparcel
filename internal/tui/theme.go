// Package tui implements the full-screen Bubble Tea v2 interface.
package tui

import "charm.land/lipgloss/v2"

// theme holds Lip Gloss styles adapted to dark or light terminal backgrounds.
type theme struct {
	brand       lipgloss.Style
	tabActive   lipgloss.Style
	tabInactive lipgloss.Style
	tabKey      lipgloss.Style
	pill        lipgloss.Style
	pillEmpty   lipgloss.Style
	panel       lipgloss.Style
	title       lipgloss.Style
	accent      lipgloss.Style
	body        lipgloss.Style
	muted       lipgloss.Style
	rule        lipgloss.Style
	footerKey   lipgloss.Style
	footerText  lipgloss.Style
	footerSep   lipgloss.Style
}

func newTheme(isDark bool) theme {
	ld := lipgloss.LightDark(isDark)

	accentColor := ld(lipgloss.Color("#4353B8"), lipgloss.Color("#8B9BFF"))
	accentBg := ld(lipgloss.Color("#E8ECFB"), lipgloss.Color("#232940"))
	borderColor := ld(lipgloss.Color("#CBD2DC"), lipgloss.Color("#3A4252"))
	textColor := ld(lipgloss.Color("#1F2430"), lipgloss.Color("#E5E9F0"))
	mutedColor := ld(lipgloss.Color("#525B6D"), lipgloss.Color("#9AA4B8"))
	dimColor := ld(lipgloss.Color("#737D8F"), lipgloss.Color("#697387"))
	pillBg := ld(lipgloss.Color("#EEF1F6"), lipgloss.Color("#1F2532"))
	pillFg := ld(lipgloss.Color("#364052"), lipgloss.Color("#C2CAD9"))
	keyFg := ld(lipgloss.Color("#2B3345"), lipgloss.Color("#D4DBE8"))

	return theme{
		brand: lipgloss.NewStyle().
			Bold(true).
			Foreground(textColor),
		tabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(accentColor).
			Background(accentBg).
			Padding(0, 1),
		tabInactive: lipgloss.NewStyle().
			Foreground(mutedColor).
			Padding(0, 1),
		tabKey: lipgloss.NewStyle().
			Foreground(dimColor),
		pill: lipgloss.NewStyle().
			Foreground(pillFg).
			Background(pillBg).
			Padding(0, 1),
		pillEmpty: lipgloss.NewStyle().
			Foreground(mutedColor).
			Background(pillBg).
			Padding(0, 1),
		panel: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(borderColor),
		title: lipgloss.NewStyle().
			Bold(true).
			Foreground(textColor),
		accent: lipgloss.NewStyle().
			Foreground(accentColor),
		body: lipgloss.NewStyle().
			Foreground(mutedColor),
		muted: lipgloss.NewStyle().
			Foreground(dimColor),
		rule: lipgloss.NewStyle().
			Foreground(borderColor),
		footerKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(keyFg),
		footerText: lipgloss.NewStyle().
			Foreground(dimColor),
		footerSep: lipgloss.NewStyle().
			Foreground(borderColor),
	}
}
