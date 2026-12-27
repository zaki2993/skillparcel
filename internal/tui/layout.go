package tui

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
)

// roomyH is the smallest details height that gets blank lines between sections.
const roomyH = 16

// maxDetailW keeps long text readable on wide terminals.
const maxDetailW = 76

// screenFrame says how the screen rows are split between header, body, and footer.
type screenFrame struct {
	padX   int
	innerW int
	rule   bool
	gap    bool
	status bool
	bodyH  int
}

func (m Model) screenFrame() screenFrame {
	w, h := m.width, m.height
	if w <= 0 {
		w = defaultWidth
	}
	if h <= 0 {
		h = defaultHeight
	}
	f := screenFrame{}
	switch {
	case w >= 60:
		f.padX = 2
	case w >= 32:
		f.padX = 1
	}
	f.innerW = max(1, w-2*f.padX)
	used := 2 // header and footer
	if h >= 8 {
		f.rule = true
		used++
	}
	if h >= 14 {
		f.gap = true
		used++
	}
	// Tall screens always keep the status row, so messages never move the content.
	if h >= 12 || (m.status != "" && h >= 5) {
		f.status = true
		used++
	}
	f.bodyH = max(1, h-used)
	return f
}

// rowWriter builds one list row. A focused row gets its background on every
// cell, because a nested style would otherwise reset it.
type rowWriter struct {
	t       theme
	focused bool
	width   int
	used    int
	b       strings.Builder
}

func (t theme) newRow(width int, focused bool) *rowWriter {
	r := &rowWriter{t: t, focused: focused, width: width}
	if focused {
		r.add(t.accent, "▌ ")
	} else {
		r.space(2)
	}
	return r
}

func (r *rowWriter) add(style lipgloss.Style, text string) {
	if text == "" {
		return
	}
	if r.focused {
		style = style.Background(r.t.rowBg)
	}
	r.b.WriteString(style.Render(text))
	r.used += lipgloss.Width(text)
}

func (r *rowWriter) space(n int) {
	if n > 0 {
		r.add(lipgloss.NewStyle(), strings.Repeat(" ", n))
	}
}

// cell writes text in a fixed-width column.
func (r *rowWriter) cell(style lipgloss.Style, text string, width int) {
	text = truncateWidth(text, width)
	r.add(style, text)
	r.space(width - lipgloss.Width(text))
}

// cellRight writes text at the right edge of a fixed-width column.
func (r *rowWriter) cellRight(style lipgloss.Style, text string, width int) {
	text = truncateWidth(text, width)
	r.space(width - lipgloss.Width(text))
	r.add(style, text)
}

// name writes the main text of the row, which is brighter in the focused row.
func (r *rowWriter) name(text string, width int) {
	style := r.t.body
	if r.focused {
		style = r.t.bodyBold
	}
	r.cell(style, text, width)
}

// quiet is the style for secondary text. The focused row needs more contrast.
func (r *rowWriter) quiet() lipgloss.Style {
	if r.focused {
		return r.t.body
	}
	return r.t.muted
}

func (r *rowWriter) checkbox(on bool) {
	if on {
		r.add(r.t.checkOn, "[x]")
	} else {
		r.add(r.t.checkOff, "[ ]")
	}
	r.space(1)
}

func (r *rowWriter) String() string {
	if r.focused {
		r.space(r.width - r.used)
	}
	return truncateStyledLine(r.b.String(), r.width)
}

// heading is the first line of a screen: a bold title and a quiet summary.
func (m Model) heading(title, meta string, width int) string {
	line := m.theme.title.Render(truncateWidth(title, width))
	if room := width - lipgloss.Width(title) - 2; meta != "" && room >= 6 {
		line += "  " + m.theme.muted.Render(truncateWidth(meta, room))
	}
	return line
}

func (m Model) hairline(width int) string {
	return m.theme.rule.Render(strings.Repeat("─", max(0, width)))
}

const paneGap = 5 // two spaces, the divider, two spaces

// joinPanes puts a list and its details side by side with one divider.
func (m Model) joinPanes(left, right string, leftW, height int) string {
	l, r := strings.Split(left, "\n"), strings.Split(right, "\n")
	div := "  " + m.theme.rule.Render("│") + "  "
	out := make([]string, height)
	for i := range out {
		var a, b string
		if i < len(l) {
			a = l[i]
		}
		if i < len(r) {
			b = r[i]
		}
		out[i] = a + strings.Repeat(" ", max(0, leftW-lipgloss.Width(a))) + div + b
	}
	return strings.Join(out, "\n")
}

// detailPane collects the lines of a details view and stops when it is full.
type detailPane struct {
	t     theme
	w, h  int
	lines []string
}

func (m Model) newDetail(width, height int) *detailPane {
	return &detailPane{t: m.theme, w: min(width, maxDetailW), h: height}
}

func (d *detailPane) room() int { return d.h - len(d.lines) }

func (d *detailPane) add(lines ...string) {
	for _, line := range lines {
		if d.room() <= 0 {
			return
		}
		d.lines = append(d.lines, truncateStyledLine(line, d.w))
	}
}

func (d *detailPane) text(style lipgloss.Style, text string) {
	d.add(styledLines(style, wrapWordsHard(text, d.w))...)
}

// section adds a labeled block. It skips the block when only the label fits.
func (d *detailPane) section(label string, body ...string) {
	gap := 0
	if len(d.lines) > 0 && d.h >= roomyH {
		gap = 1
	}
	if len(body) == 0 || d.room() < gap+2 {
		return
	}
	if gap == 1 {
		d.add("")
	}
	d.add(d.t.sectionLabel.Render(truncateWidth(label, d.w)))
	d.add(body...)
}

func (d *detailPane) String() string { return fitLines(d.lines, d.h) }

func styledLines(style lipgloss.Style, lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = style.Render(line)
	}
	return out
}

// wrapPath breaks a long path after a slash when it can, not inside a name.
func wrapPath(path string, width int) []string {
	if width <= 0 || lipgloss.Width(path) <= width {
		return []string{path}
	}
	var lines []string
	cur := ""
	for _, part := range strings.SplitAfter(path, "/") {
		if cur != "" && lipgloss.Width(cur+part) > width {
			lines = append(lines, cur)
			cur = ""
		}
		if lipgloss.Width(part) > width {
			pieces := softWrapWidth(part, width)
			lines = append(lines, pieces[:len(pieces)-1]...)
			part = pieces[len(pieces)-1]
		}
		cur += part
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// keyHint is one entry of the footer. Lower rank stays longer on narrow screens.
type keyHint struct {
	key  string
	desc string
	rank int
}

// renderHints shows as many hints as fit. It tightens the gaps first, then
// drops the least important hints. A shown key always has its full words.
func (m Model) renderHints(hints []keyHint, width int) string {
	draw := func(list []keyHint, gap string) string {
		parts := make([]string, len(list))
		for i, h := range list {
			parts[i] = m.theme.footerKey.Render(h.key) + " " + m.theme.footerText.Render(h.desc)
		}
		return strings.Join(parts, gap)
	}
	list := slices.Clone(hints)
	for {
		for _, gap := range []string{"   ", "  "} {
			if line := draw(list, gap); lipgloss.Width(line) <= width || (len(list) <= 1 && gap == "  ") {
				return truncateStyledLine(line, width)
			}
		}
		drop := 0
		for i, h := range list {
			if h.rank >= list[drop].rank {
				drop = i
			}
		}
		list = slices.Delete(list, drop, drop+1)
	}
}
