package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/store"
)

// TestMain turns the menus off, so a test run in a terminal never opens one.
func TestMain(m *testing.M) {
	interactive = func() bool { return false }
	os.Exit(m.Run())
}

// fakeTerminal makes the CLI act as if it runs in a terminal, with choose
// and menu in place of the real menus.
func fakeTerminal(t *testing.T, choose func([]agentOption) ([]string, bool, error), menu func([]string) (string, bool, error)) {
	t.Helper()
	oldInteractive, oldChoose, oldMenu, oldCategory := interactive, chooseAgents, mainMenu, chooseCategory
	t.Cleanup(func() {
		interactive, chooseAgents, mainMenu, chooseCategory = oldInteractive, oldChoose, oldMenu, oldCategory
	})
	interactive = func() bool { return true }
	chooseAgents = func(_ string, options []agentOption) ([]string, bool, error) { return choose(options) }
	mainMenu = menu
	// The guided first use asks for a category after the agents. Cancel it.
	chooseCategory = func(string, []string) (string, bool, error) { return "", false, nil }
}

// newHome sets an empty home and config folder and returns the home path.
func newHome(t *testing.T) string {
	t.Helper()
	// Use the real path. On macOS the temp folder is behind a link.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	return home
}

func savedAgents(t *testing.T) (ids []string, found bool) {
	t.Helper()
	path, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	c, found, err := store.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Agents, found
}

func saveAgents(t *testing.T, ids ...string) {
	t.Helper()
	path, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(path, store.Config{Agents: ids}); err != nil {
		t.Fatal(err)
	}
}

func selectedIDs(options []agentOption) []string {
	var ids []string
	for _, o := range options {
		if o.Selected {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

func noMenu(t *testing.T) func([]string) (string, bool, error) {
	return func([]string) (string, bool, error) {
		t.Error("main menu opened, want no menu")
		return "", false, nil
	}
}

func TestFirstUseSavesChoice(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex", "pi")
	var menuAgents []string
	fakeTerminal(t,
		func(options []agentOption) ([]string, bool, error) {
			if got, want := selectedIDs(options), []string{"codex", "pi"}; !reflect.DeepEqual(got, want) {
				t.Errorf("first use preselects %q, want the installed agents %q", got, want)
			}
			return []string{"pi", "codex"}, true, nil
		},
		func(selected []string) (string, bool, error) {
			menuAgents = selected
			return menuQuit, true, nil
		})

	var stdout, stderr bytes.Buffer
	if code := Run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if ids, _ := savedAgents(t); !reflect.DeepEqual(ids, []string{"codex", "pi"}) {
		t.Errorf("saved agents = %q, want [codex pi]", ids)
	}
	if !reflect.DeepEqual(menuAgents, []string{"Codex", "Pi"}) {
		t.Errorf("main menu shows %q, want [Codex Pi]", menuAgents)
	}
	if !strings.Contains(stdout.String(), "Saved. Your agents: Codex, Pi\n") {
		t.Errorf("stdout = %q, want the saved agents", stdout.String())
	}
}

func TestFirstUseCanceled(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	fakeTerminal(t, func([]agentOption) ([]string, bool, error) { return nil, false, nil }, noMenu(t))

	var stdout, stderr bytes.Buffer
	if code := Run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if _, found := savedAgents(t); found {
		t.Error("canceled setup saved a config")
	}
	if !strings.Contains(stdout.String(), "Canceled. Nothing was saved.") {
		t.Errorf("stdout = %q, want a cancel message", stdout.String())
	}
}

func TestEmptySavedListOpensSetup(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t)
	fakeTerminal(t,
		func(options []agentOption) ([]string, bool, error) {
			if got, want := selectedIDs(options), []string{"codex"}; !reflect.DeepEqual(got, want) {
				t.Errorf("setup preselects %q, want the installed agents %q", got, want)
			}
			return []string{"pi"}, true, nil
		},
		func([]string) (string, bool, error) { return menuQuit, true, nil })

	var stdout, stderr bytes.Buffer
	if code := Run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if ids, _ := savedAgents(t); !reflect.DeepEqual(ids, []string{"pi"}) {
		t.Errorf("saved agents = %q, want [pi]", ids)
	}
}

// The phase example: choose two agents, restart, then cancel a change.
func TestNextVisitKeepsChoiceAfterCancel(t *testing.T) {
	newHome(t)
	fakeAgents(t)
	saveAgents(t, "codex", "pi")

	var menuCalls int
	fakeTerminal(t,
		func(options []agentOption) ([]string, bool, error) {
			if got, want := selectedIDs(options), []string{"codex", "pi"}; !reflect.DeepEqual(got, want) {
				t.Errorf("menu preselects %q, want the saved agents %q", got, want)
			}
			return nil, false, nil
		},
		func(selected []string) (string, bool, error) {
			menuCalls++
			if !reflect.DeepEqual(selected, []string{"Codex", "Pi"}) {
				t.Errorf("main menu shows %q, want [Codex Pi]", selected)
			}
			if menuCalls == 1 {
				return menuAgents, true, nil
			}
			return "", false, nil // Esc
		})

	var stdout, stderr bytes.Buffer
	if code := Run(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if ids, _ := savedAgents(t); !reflect.DeepEqual(ids, []string{"codex", "pi"}) {
		t.Errorf("saved agents = %q, want [codex pi]", ids)
	}
	if !strings.Contains(stdout.String(), "Canceled. Your agents did not change.") {
		t.Errorf("stdout = %q, want a cancel message", stdout.String())
	}
}

func TestAgentsDeselectDeletesNothing(t *testing.T) {
	home := newHome(t)
	fakeAgents(t)
	saveAgents(t, "codex", "pi")
	skill := filepath.Join(home, ".pi", "agent", "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeTerminal(t, func([]agentOption) ([]string, bool, error) { return []string{"codex"}, true, nil }, noMenu(t))

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"agents"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if ids, _ := savedAgents(t); !reflect.DeepEqual(ids, []string{"codex"}) {
		t.Errorf("saved agents = %q, want [codex]", ids)
	}
	if _, err := os.Stat(skill); err != nil {
		t.Errorf("deselect removed a skill: %v", err)
	}
	if !strings.Contains(stdout.String(), "Skills already installed for Pi stay in place.") {
		t.Errorf("stdout = %q, want a note that no files were deleted", stdout.String())
	}
}

func TestAgentsMenuError(t *testing.T) {
	newHome(t)
	fakeAgents(t)
	fakeTerminal(t, func([]agentOption) ([]string, bool, error) { return nil, false, errors.New("no tty") }, noMenu(t))

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"agents"}, &stdout, &stderr); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "cannot show the agent menu: no tty") {
		t.Errorf("stderr = %q, want the menu error", stderr.String())
	}
	if _, found := savedAgents(t); found {
		t.Error("failed menu saved a config")
	}
}

func TestAgentsReportShowsSavedChoice(t *testing.T) {
	newHome(t)
	fakeAgents(t)

	var stdout, stderr bytes.Buffer
	Run([]string{"agents"}, &stdout, &stderr)
	if want := "\nYour agents: none yet. Run 'skillparcel agents' in a terminal to choose.\n"; !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout.String(), want)
	}

	saveAgents(t, "pi", "codex")
	stdout.Reset()
	Run([]string{"agents"}, &stdout, &stderr)
	if want := "\nYour agents: Codex, Pi\n"; !strings.HasSuffix(stdout.String(), want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout.String(), want)
	}
}

func TestInvalidConfig(t *testing.T) {
	newHome(t)
	fakeAgents(t)
	path, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"agents"}, &stdout, &stderr); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "Fix or delete "+path) {
		t.Errorf("stderr = %q, want the config path", stderr.String())
	}
}

// The skill list shows the detail of the entry under the cursor, keeps
// its height, and drops the detail if the terminal is too short.
func TestListFieldDetail(t *testing.T) {
	long := strings.Repeat("second detail is longer ", 8)
	newField := func() *listField {
		opts := []huh.Option[string]{huh.NewOption("a", "0"), huh.NewOption("b", "1")}
		var ids []string
		l := newListField("Title", "Hint", opts, &ids, 2, map[string]string{"0": "first", "1": long}, nil)
		l.WithKeyMap(huh.NewDefaultKeyMap())
		l.WithWidth(40)
		l.Focus()
		return l
	}
	l := newField()
	before := plain(l.View())
	if !strings.Contains(before, "first") {
		t.Fatalf("view lacks the first detail:\n%s", before)
	}
	m, _ := l.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m != l {
		t.Fatal("Update returned another model, so Huh would drop the wrapper")
	}
	after := plain(l.View())
	if !strings.Contains(after, "second") || strings.Contains(after, "first") {
		t.Errorf("view after Down:\n%s", after)
	}
	if a, b := strings.Count(before, "\n"), strings.Count(after, "\n"); a != b {
		t.Errorf("view has %d lines before Down and %d after", a+1, b+1)
	}
	if !strings.Contains(after, "> • b") {
		t.Errorf("view after Down lacks the cursor row:\n%s", after)
	}

	l = newField()
	l.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	if view := plain(l.View()); strings.Contains(view, "first") || !strings.Contains(view, "• a") || !strings.Contains(view, "• b") {
		t.Errorf("view in a short terminal:\n%s", view)
	}
}

// With the real catalog, the skill list keeps one height for each skill
// and leaves 2 lines for the help in the terminal.
func TestListFieldFitsCatalog(t *testing.T) {
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	opts := make([]huh.Option[string], len(cat.Skills))
	details := map[string]string{}
	for i, e := range cat.Skills {
		opts[i] = huh.NewOption(e.Name, e.Name)
		details[e.Name] = detail(e)
	}
	for _, width := range []int{48, 60, 80, 120} {
		for _, height := range []int{14, 19, 20, 24} {
			var ids []string
			l := newListField("Step 3 of 3 · Pick the Backend skills to install.", "Space selects. Enter continues. Esc cancels.",
				opts, &ids, 10, details, nil)
			l.WithKeyMap(huh.NewDefaultKeyMap())
			l.WithWidth(width)
			l.Update(tea.WindowSizeMsg{Width: width, Height: height})
			l.Focus()
			first := lipgloss.Height(l.View())
			for i := range cat.Skills {
				if got := lipgloss.Height(l.View()); got != first || got > height-2 {
					t.Fatalf("%dx%d, skill %d: view has %d lines, first had %d", width, height, i, got, first)
				}
				l.Update(tea.KeyPressMsg{Code: tea.KeyDown})
			}
		}
	}
}

// plain removes the colors from a view.
func plain(view string) string {
	return regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(view, "")
}

// The list opens without an error, and shows one after a key press.
func TestListFieldQuietError(t *testing.T) {
	var ids []string
	l := newListField("Title", "Hint", []huh.Option[string]{huh.NewOption("a", "0")}, &ids, 1, nil,
		func(v []string) error { return errors.New("select at least one") })
	l.WithKeyMap(huh.NewDefaultKeyMap())
	l.Focus()
	if err := l.Error(); err != nil {
		t.Errorf("error before a key press: %v", err)
	}
	l.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if l.Error() == nil {
		t.Error("no error after Enter with nothing selected")
	}
}
