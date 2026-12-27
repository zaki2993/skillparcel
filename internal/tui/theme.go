// Package tui implements the full-screen Bubble Tea v2 interface.
package tui

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// palette holds the colors that every style uses.
type palette struct {
	text     color.Color
	body     color.Color
	dim      color.Color
	line     color.Color
	accent   color.Color
	accentBg color.Color
	rowBg    color.Color
	buttonBg color.Color
	onAccent color.Color
	green    color.Color
	amber    color.Color
	red      color.Color
}

// theme holds Lip Gloss styles adapted to dark or light terminal backgrounds.
type theme struct {
	brand           lipgloss.Style
	title           lipgloss.Style
	sectionLabel    lipgloss.Style
	accent          lipgloss.Style
	body            lipgloss.Style
	bodyBold        lipgloss.Style
	muted           lipgloss.Style
	rule            lipgloss.Style
	checkOn         lipgloss.Style
	checkOff        lipgloss.Style
	statusInstalled lipgloss.Style
	statusDetected  lipgloss.Style
	statusAbsent    lipgloss.Style
	statusCustom    lipgloss.Style
	statusOk        lipgloss.Style
	statusErr       lipgloss.Style
	statusWarn      lipgloss.Style
	chipActive      lipgloss.Style
	chipInactive    lipgloss.Style
	link            lipgloss.Style
	modalBox        lipgloss.Style
	btnActive       lipgloss.Style
	btnInactive     lipgloss.Style
	footerKey       lipgloss.Style
	footerText      lipgloss.Style
	rowBg           color.Color
	isDark          bool
}

func newTheme(isDark bool) theme {
	ld := lipgloss.LightDark(isDark)
	pick := func(light, dark string) color.Color {
		return ld(lipgloss.Color(light), lipgloss.Color(dark))
	}
	return themeFrom(palette{
		text:     pick("#1B222C", "#E8ECF1"),
		body:     pick("#46505F", "#B4BDC9"),
		dim:      pick("#626D7D", "#838E9C"),
		line:     pick("#CDD4DC", "#38414C"),
		accent:   pick("#0B6E84", "#5CC7DB"),
		accentBg: pick("#D9EFF4", "#12343D"),
		rowBg:    pick("#E6F1F4", "#1A2A31"),
		buttonBg: pick("#E7EBF0", "#262E38"),
		onAccent: pick("#FFFFFF", "#071519"),
		green:    pick("#16794C", "#62D08F"),
		amber:    pick("#8F5F00", "#EBB851"),
		red:      pick("#B42318", "#F58080"),
	}, isDark)
}

// backdropTheme draws every element in one quiet color, for the screen behind a dialog.
func backdropTheme(isDark bool) theme {
	c := lipgloss.LightDark(isDark)(lipgloss.Color("#B3BBC6"), lipgloss.Color("#48525E"))
	none := lipgloss.NoColor{}
	return themeFrom(palette{
		text: c, body: c, dim: c, line: c, accent: c, green: c, amber: c, red: c, onAccent: c,
		accentBg: none, rowBg: none, buttonBg: none,
	}, isDark)
}

func themeFrom(p palette, isDark bool) theme {
	fg := func(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }
	return theme{
		brand:           fg(p.text).Bold(true),
		title:           fg(p.text).Bold(true),
		sectionLabel:    fg(p.dim),
		accent:          fg(p.accent),
		body:            fg(p.body),
		bodyBold:        fg(p.text).Bold(true),
		muted:           fg(p.dim),
		rule:            fg(p.line),
		checkOn:         fg(p.accent).Bold(true),
		checkOff:        fg(p.dim),
		statusInstalled: fg(p.green),
		statusDetected:  fg(p.amber),
		statusAbsent:    fg(p.dim),
		statusCustom:    fg(p.accent),
		statusOk:        fg(p.green),
		statusErr:       fg(p.red),
		statusWarn:      fg(p.amber),
		chipActive:      fg(p.accent).Background(p.accentBg).Bold(true).Padding(0, 1),
		chipInactive:    fg(p.body).Padding(0, 1),
		link:            fg(p.accent).Underline(true),
		modalBox:        lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(p.accent),
		btnActive:       fg(p.onAccent).Background(p.accent).Bold(true).Padding(0, 2),
		btnInactive:     fg(p.body).Background(p.buttonBg).Padding(0, 2),
		footerKey:       fg(p.text).Bold(true),
		footerText:      fg(p.dim),
		rowBg:           p.rowBg,
		isDark:          isDark,
	}
}
