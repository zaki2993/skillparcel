// Package tui implements the full-screen Bubble Tea v2 interface.
package tui

import "charm.land/lipgloss/v2"

// theme holds Lip Gloss styles adapted to dark or light terminal backgrounds.
type theme struct {
	brand           lipgloss.Style
	tabActive       lipgloss.Style
	tabInactive     lipgloss.Style
	pill            lipgloss.Style
	pillEmpty       lipgloss.Style
	panel           lipgloss.Style
	inspector       lipgloss.Style
	title           lipgloss.Style
	sectionLabel    lipgloss.Style
	accent          lipgloss.Style
	body            lipgloss.Style
	bodyBold        lipgloss.Style
	muted           lipgloss.Style
	rule            lipgloss.Style
	banner          lipgloss.Style
	bannerWarn      lipgloss.Style
	rowActive       lipgloss.Style
	checkOn         lipgloss.Style
	checkOff        lipgloss.Style
	statusInstalled lipgloss.Style
	statusDetected  lipgloss.Style
	statusAbsent    lipgloss.Style
	statusCustom    lipgloss.Style
	statusOk        lipgloss.Style
	statusErr       lipgloss.Style
	statusWarn      lipgloss.Style
	badgeBuiltin    lipgloss.Style
	badgeCustom     lipgloss.Style
	badgeLive       lipgloss.Style
	badgeOfficial   lipgloss.Style
	chipActive      lipgloss.Style
	chipInactive    lipgloss.Style
	link            lipgloss.Style
	star            lipgloss.Style
	modalBox        lipgloss.Style
	btnActive       lipgloss.Style
	btnInactive     lipgloss.Style
	inputLabel      lipgloss.Style
	footerKey       lipgloss.Style
	footerText      lipgloss.Style
	footerSep       lipgloss.Style
	isDark          bool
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
	rowBg := ld(lipgloss.Color("#ECEFF5"), lipgloss.Color("#212736"))
	bannerBg := ld(lipgloss.Color("#EEF1FC"), lipgloss.Color("#1E2438"))
	bannerWarnBg := ld(lipgloss.Color("#FDF3E1"), lipgloss.Color("#332A18"))
	greenColor := ld(lipgloss.Color("#16794C"), lipgloss.Color("#4ADE80"))
	amberColor := ld(lipgloss.Color("#9A6700"), lipgloss.Color("#FBBF24"))
	redColor := ld(lipgloss.Color("#B42318"), lipgloss.Color("#F87171"))
	btnActiveFg := ld(lipgloss.Color("#FFFFFF"), lipgloss.Color("#12151E"))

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
		inspector: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(borderColor),
		title: lipgloss.NewStyle().
			Bold(true).
			Foreground(textColor),
		sectionLabel: lipgloss.NewStyle().
			Foreground(dimColor),
		accent: lipgloss.NewStyle().
			Foreground(accentColor),
		body: lipgloss.NewStyle().
			Foreground(mutedColor),
		bodyBold: lipgloss.NewStyle().
			Bold(true).
			Foreground(textColor),
		muted: lipgloss.NewStyle().
			Foreground(dimColor),
		rule: lipgloss.NewStyle().
			Foreground(borderColor),
		banner: lipgloss.NewStyle().
			Foreground(accentColor).
			Background(bannerBg),
		bannerWarn: lipgloss.NewStyle().
			Bold(true).
			Foreground(amberColor).
			Background(bannerWarnBg),
		rowActive: lipgloss.NewStyle().
			Background(rowBg),
		checkOn: lipgloss.NewStyle().
			Bold(true).
			Foreground(greenColor),
		checkOff: lipgloss.NewStyle().
			Foreground(dimColor),
		statusInstalled: lipgloss.NewStyle().
			Foreground(greenColor),
		statusDetected: lipgloss.NewStyle().
			Foreground(amberColor),
		statusAbsent: lipgloss.NewStyle().
			Foreground(dimColor),
		statusCustom: lipgloss.NewStyle().
			Foreground(accentColor),
		statusOk: lipgloss.NewStyle().
			Foreground(greenColor),
		statusErr: lipgloss.NewStyle().
			Foreground(redColor),
		statusWarn: lipgloss.NewStyle().
			Foreground(amberColor),
		badgeBuiltin: lipgloss.NewStyle().
			Foreground(mutedColor).
			Background(pillBg).
			Padding(0, 1),
		badgeCustom: lipgloss.NewStyle().
			Foreground(accentColor).
			Background(accentBg).
			Padding(0, 1),
		badgeLive: lipgloss.NewStyle().
			Foreground(accentColor),
		badgeOfficial: lipgloss.NewStyle().
			Foreground(greenColor).
			Background(pillBg).
			Padding(0, 1),
		chipActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(accentColor).
			Background(accentBg).
			Padding(0, 1),
		chipInactive: lipgloss.NewStyle().
			Foreground(mutedColor).
			Padding(0, 1),
		link: lipgloss.NewStyle().
			Foreground(accentColor).
			Underline(true),
		star: lipgloss.NewStyle().
			Foreground(amberColor),
		modalBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accentColor),
		btnActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(btnActiveFg).
			Background(accentColor).
			Padding(0, 1),
		btnInactive: lipgloss.NewStyle().
			Foreground(mutedColor).
			Background(pillBg).
			Padding(0, 1),
		inputLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(textColor),
		footerKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(keyFg),
		footerText: lipgloss.NewStyle().
			Foreground(dimColor),
		footerSep: lipgloss.NewStyle().
			Foreground(borderColor),
		isDark: isDark,
	}
}
