package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/zaki2993/skillparcel/internal/store"
)

func layoutTestModel(t *testing.T, tab Tab) Model {
	t.Helper()
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	return NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound:  true,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Codex", "Claude Code"},
		Catalog:      sampleDiscoverCatalog(),
		InitialTab:   tab,
	})
}

func TestScreensFitEveryTerminalSize(t *testing.T) {
	dialogs := map[string]func(*Model){
		"none":   func(*Model) {},
		"custom": func(m *Model) { m.modal = modalState{kind: modalAddCustom} },
		"status": func(m *Model) { m.setStatus(strings.Repeat("long message ", 30), statusToneWarn) },
	}
	for _, tab := range []Tab{TabDiscover, TabInstalled, TabAgents, TabHealth} {
		t.Run(tab.Title(), func(t *testing.T) {
			t.Parallel()
			base := layoutTestModel(t, tab)
			for name, open := range dialogs {
				m := base
				open(&m)
				for _, w := range []int{1, 5, 12, 24, 33, 40, 52, 60, 80, 99, 120, 156} {
					for _, h := range []int{1, 3, 6, 8, 12, 14, 24, 38} {
						m.width, m.height = w, h
						assertBounds(t, fmt.Sprintf("%s %dx%d", name, w, h), m.render(), w, h)
					}
				}
			}
		})
	}
}

// Text without its own background inside a focused row shows as a dark hole.
func TestFocusedRowHasBackgroundOnEveryCell(t *testing.T) {
	th := newTheme(true)
	r := th.newRow(40, true)
	r.checkbox(true)
	r.name("full-stop", 14)
	r.cellRight(r.quiet(), "3.1k", 8)
	line := r.String()
	if got := lipgloss.Width(line); got != 40 {
		t.Fatalf("row width = %d, want 40", got)
	}
	background := regexp.MustCompile(`^\x1b\[[0-9;]*48;2;`)
	for _, part := range regexp.MustCompile(`\x1b\[[0-9;]*m[^\x1b]+`).FindAllString(line, -1) {
		if !background.MatchString(part) {
			t.Errorf("cell without background: %q", part)
		}
	}
	if plain := ansiSeq.ReplaceAllString(regexp.MustCompile(`\x1b\[[0-9;]+m[^\x1b]+\x1b\[m`).ReplaceAllString(line, ""), ""); plain != "" {
		t.Errorf("unstyled text in focused row: %q", plain)
	}
}

func TestFooterDropsWholeHints(t *testing.T) {
	m := layoutTestModel(t, TabInstalled)
	hints := m.footerHints()
	for w := 14; w <= 140; w++ {
		line := stripStyles(m.renderHints(hints, w))
		if got := lipgloss.Width(line); got > w {
			t.Errorf("width %d: footer is %d wide", w, got)
		}
		for _, h := range hints {
			line = strings.Replace(line, h.key+" "+h.desc, "", 1)
		}
		if rest := strings.TrimSpace(line); rest != "" {
			t.Errorf("width %d: footer shows a partial hint %q", w, rest)
		}
	}
	if line := stripStyles(m.renderHints(hints, 76)); !strings.Contains(line, "s share") || !strings.Contains(line, "r repair") {
		t.Errorf("80-column footer lost share or repair: %q", line)
	}
}

func TestMissingDependencyShowsAt80x24(t *testing.T) {
	m := layoutTestModel(t, TabInstalled)
	m.installedItems = ghInstalledItem("lint-rules")
	m.width, m.height = 80, 24
	if view := squeeze(m.render()); !strings.Contains(view, "✗ lint-rules") {
		t.Errorf("80x24 hides the missing dependency:\n%s", stripStyles(m.render()))
	}
}

func TestShortAgentsScreenListsEveryAgent(t *testing.T) {
	m := layoutTestModel(t, TabAgents)
	m.width, m.height = 40, 13
	view := stripStyles(m.render())
	for _, a := range m.allAgents {
		if !strings.Contains(view, a.Name) {
			t.Errorf("40x13 Agents tab hides %s:\n%s", a.Name, view)
		}
	}
}

func TestCompactLineCountsHiddenItems(t *testing.T) {
	m := layoutTestModel(t, TabDiscover)
	tokens := []string{"○ Codex", "○ Claude Code", "○ OpenCode", "○ Antigravity CLI"}
	if got := stripStyles(m.compactLine("Agents ", tokens, 46)); got != "Agents ○ Codex  ○ Claude Code  +2 more" {
		t.Errorf("compact line = %q", got)
	}
}

func TestSoftWrapKeepsEveryCharacter(t *testing.T) {
	for _, s := range []string{
		"Run the tests and then open a pull request with the result.",
		"averyveryverylongwordwithoutanyspaces and more",
		"    indented code stays   as it is, with   gaps",
		"日本語のテキスト と mixed text",
	} {
		for w := 2; w < 50; w++ {
			lines := softWrapWidth(s, w)
			if got := strings.Join(lines, ""); got != s {
				t.Fatalf("width %d: got %q, want %q", w, got, s)
			}
			for _, line := range lines {
				if lipgloss.Width(line) > w {
					t.Errorf("width %d: line %q is too wide", w, line)
				}
			}
		}
	}
}

func TestDialogScrollReachesFirstAndLastLine(t *testing.T) {
	m := layoutTestModel(t, TabDiscover)
	var body []string
	for i := range 40 {
		body = append(body, fmt.Sprintf("line-%02d", i))
	}
	d := dialog{title: "Long", content: func(int) []string { return body }}
	if v := stripStyles(m.renderDialog(90, 20, d)); !strings.Contains(v, "line-00") || strings.Contains(v, "line-39") {
		t.Errorf("top of dialog is wrong:\n%s", v)
	}
	d.scroll = 1000
	if v := stripStyles(m.renderDialog(90, 20, d)); !strings.Contains(v, "line-39") || strings.Contains(v, "line-00") {
		t.Errorf("end of dialog is wrong:\n%s", v)
	}
}

func TestTabSwitchClearsNeutralMessageOnly(t *testing.T) {
	m := layoutTestModel(t, TabInstalled)
	m.setStatus("Share canceled.", statusToneMuted)
	next, _ := m.switchTab(TabAgents)
	if got := next.(Model).status; got != "" {
		t.Errorf("neutral status stayed after a tab switch: %q", got)
	}
	m.setStatus("Cannot read state.", statusToneErr)
	next, _ = m.switchTab(TabAgents)
	if got := next.(Model).status; got != "Cannot read state." {
		t.Errorf("error status was lost after a tab switch: %q", got)
	}
}

func TestNarrowHeaderKeepsOpenTabName(t *testing.T) {
	for _, tab := range []Tab{TabDiscover, TabInstalled, TabAgents} {
		m := layoutTestModel(t, tab)
		for w := 24; w <= 120; w++ {
			if got := stripStyles(m.renderHeader(w)); !strings.Contains(got, tab.Title()) {
				t.Errorf("width %d: header %q does not name the %s tab", w, got, tab.Title())
			}
		}
	}
}
