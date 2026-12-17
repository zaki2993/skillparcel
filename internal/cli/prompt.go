package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

// The terminal functions are variables so tests can replace them.

// interactive reports whether the CLI can show menus.
var interactive = func() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// agentOption is one entry in the agent menu.
type agentOption struct {
	ID, Label string
	Selected  bool
}

// chooseAgents shows the agent menu under title. It returns the selected
// IDs, or ok false if the user cancels.
var chooseAgents = func(title string, options []agentOption) (ids []string, ok bool, err error) {
	opts := make([]huh.Option[string], len(options))
	for i, o := range options {
		opts[i] = huh.NewOption(o.Label, o.ID)
		if o.Selected {
			ids = append(ids, o.ID)
		}
	}
	field := newListField(title, "Space selects. Enter saves. Esc cancels.", opts, &ids, len(options), nil,
		func(v []string) error {
			if len(v) == 0 {
				return errors.New("select at least one agent")
			}
			return nil
		})
	ok, err = runField(field)
	return ids, ok, err
}

const (
	menuAdd    = "add"
	menuMine   = "mine"
	menuAgents = "agents"
	menuQuit   = "quit"
)

// mainMenu shows the main menu and returns the chosen entry, or ok false
// if the user cancels.
var mainMenu = func(selected []string) (choice string, ok bool, err error) {
	field := huh.NewSelect[string]().
		Title("Skillparcel").
		Description("Your agents: "+strings.Join(selected, ", ")+"\nEnter opens. Esc quits.").
		Options(
			huh.NewOption("Add skills", menuAdd),
			huh.NewOption("My skills", menuMine),
			huh.NewOption("Agents", menuAgents),
			huh.NewOption("Quit", menuQuit),
		).
		Value(&choice)
	ok, err = runField(field)
	return choice, ok, err
}

// chooseAction shows the actions under title and returns the ID of the
// chosen one, or ok false if the user cancels.
var chooseAction = func(title string, actions []skillOption) (id string, ok bool, err error) {
	opts := make([]huh.Option[string], len(actions))
	for i, a := range actions {
		opts[i] = huh.NewOption(a.Label, a.ID)
	}
	field := huh.NewSelect[string]().
		Title(title).
		Description("Enter chooses. Esc goes back to the list.").
		Options(opts...).
		Value(&id)
	ok, err = runField(field)
	return id, ok, err
}

// chooseSkills shows a list of skill names to remove. It returns the
// selected names, or ok false if the user cancels.
var chooseSkills = func(names []string) (picked []string, ok bool, err error) {
	field := newListField("Choose the skills to remove", "Space selects. Enter continues. Esc cancels.",
		huh.NewOptions(names...), &picked, min(len(names), 10), nil,
		func(v []string) error {
			if len(v) == 0 {
				return errors.New("select at least one skill")
			}
			return nil
		})
	ok, err = runField(field)
	return picked, ok, err
}

// categoryHints tell what each choice of the category list holds.
var categoryHints = map[string]string{
	"Frontend":   "UI design, React, web testing",
	"Backend":    "APIs, databases, auth, servers",
	allChoice:    "every reviewed skill",
	searchChoice: "describe your task in a few words",
}

// chooseCategory shows the catalog categories under title. It returns the
// chosen one, or ok false if the user cancels.
var chooseCategory = func(title string, categories []string) (choice string, ok bool, err error) {
	opts := make([]huh.Option[string], len(categories))
	for i, c := range categories {
		label := c
		if hint := categoryHints[c]; hint != "" {
			label = fmt.Sprintf("%-15s  %s", c, hint)
		}
		opts[i] = huh.NewOption(label, c)
	}
	field := huh.NewSelect[string]().
		Title(title).
		Description("Enter opens it. Esc cancels.").
		Options(opts...).
		Value(&choice)
	ok, err = runField(field)
	return choice, ok, err
}

// askTask asks for a task to search for. It returns the task, or ok false
// if the user cancels.
var askTask = func() (task string, ok bool, err error) {
	field := huh.NewInput().
		Title("Describe your task").
		Description("For example: speed up Postgres queries. Enter searches. Esc cancels.").
		Validate(func(s string) error {
			if strings.TrimSpace(s) == "" {
				return errors.New("enter a few words about your task")
			}
			return nil
		}).
		Value(&task)
	ok, err = runField(field)
	return strings.TrimSpace(task), ok, err
}

// The answers of askShare.
const (
	shareAll  = "all"
	shareSome = "some"
	shareNone = "none"
)

// askShare asks which saved skills new agents get: all, a selection, or
// none. It returns the answer, or ok false if the user cancels.
var askShare = func(question string) (choice string, ok bool, err error) {
	field := huh.NewSelect[string]().
		Title(question).
		Description("Enter chooses. Esc cancels.").
		Options(
			huh.NewOption("All saved skills", shareAll),
			huh.NewOption("Choose skills", shareSome),
			huh.NewOption("None", shareNone),
		).
		Value(&choice)
	ok, err = runField(field)
	return choice, ok, err
}

// confirm asks a yes or no question. action is the label of the yes button.
// It returns false if the user picks Cancel or cancels with Esc.
var confirm = func(question, action string) (bool, error) {
	var yes bool
	field := huh.NewConfirm().
		Title(question).
		Description("Left and right choose. Enter accepts. Esc cancels.").
		Affirmative(action).
		Negative("Cancel").
		Value(&yes)
	ok, err := runField(field)
	return ok && yes, err
}

// runField shows one field. Esc and Ctrl+C cancel it.
func runField(field huh.Field) (ok bool, err error) {
	keys := huh.NewDefaultKeyMap()
	keys.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"))
	keys.Select.Filter.SetEnabled(false) // In filter mode, Esc would quit.
	// Huh writes to stderr by default, but interactive checks stdout.
	// Huh cancels with an interrupt, and then Bubble Tea skips the last
	// redraw, so the field stays on the screen. A quit clears it. Huh
	// still reports the cancel. A signal also sends an interrupt, but it
	// does not abort the form, so it stays an interrupt.
	var form *huh.Form
	quit := tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if _, ok := msg.(tea.InterruptMsg); ok && form.State == huh.StateAborted {
			return tea.QuitMsg{}
		}
		return msg
	})
	form = huh.NewForm(huh.NewGroup(field)).WithKeyMap(keys).WithProgramOptions(tea.WithOutput(os.Stdout), quit)
	// The input reader of an earlier form can stay blocked after the form
	// ends, and then it takes the next key. A new terminal handle for each
	// form, closed after it, keeps such a reader away from later keys.
	if tty, err := os.Open("/dev/tty"); err == nil {
		defer tty.Close()
		form = form.WithInput(tty)
	}
	err = form.Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return false, nil
	}
	return err == nil, err
}

// skillOption is one entry in a skill list. Detail, if set, shows while
// the cursor is on the entry.
type skillOption struct {
	ID, Label, Detail string
}

// chooseList shows a list of skills under title. It returns the IDs of the
// selected entries, or ok false if the user cancels. check rejects a
// selection that cannot work.
var chooseList = func(title string, options []skillOption, check func(ids []string) error) (ids []string, ok bool, err error) {
	opts := make([]huh.Option[string], len(options))
	details := map[string]string{}
	for i, o := range options {
		opts[i] = huh.NewOption(o.Label, o.ID)
		if o.Detail != "" {
			details[o.ID] = o.Detail
		}
	}
	field := newListField(title, "Space selects. Enter continues. Esc cancels.", opts, &ids, min(len(options), 10), details, check)
	ok, err = runField(field)
	return ids, ok, err
}

// listField is a multi-select that fits the terminal. It shows the detail
// of the entry under the cursor below the hint, and hides its error until
// the first key press.
type listField struct {
	*huh.MultiSelect[string]
	title, hint string
	details     map[string]string // The detail of each option ID, if any.
	rows        int               // The option rows to show.
	width       int               // The field width, or 0 until Huh sets it.
	limit       int               // The height limit from Huh, or 0.
	pressed     bool
}

func newListField(title, hint string, opts []huh.Option[string], value *[]string, rows int, details map[string]string, check func([]string) error) *listField {
	l := &listField{title: title, hint: hint, details: details, rows: rows}
	l.MultiSelect = huh.NewMultiSelect[string]().
		Title(title).
		Value(value). // Set before Options, so the given values start selected.
		Options(opts...).
		Filterable(false).
		Validate(func(v []string) error {
			// Huh also validates when the list opens. Wait for a key, so
			// that the list does not open with an error.
			if !l.pressed || check == nil {
				return nil
			}
			return check(v)
		})
	l.fit()
	return l
}

func (l *listField) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		l.pressed = true
	case tea.WindowSizeMsg:
		// Huh shrinks a field only if it is too tall, and it leaves out the
		// blank line above its help. Keep 2 lines for the blank line and
		// the help.
		l.limit = max(msg.Height-2, 1)
	}
	_, cmd := l.MultiSelect.Update(msg)
	l.fit()
	// Huh keeps the model that Update returns, so return the wrapper.
	return l, cmd
}

// WithWidth and WithHeight let Huh fit the field to the terminal. The
// height limit comes from the terminal size in Update.

func (l *listField) WithWidth(width int) huh.Field {
	l.width = width
	l.MultiSelect.WithWidth(width)
	l.fit()
	return l
}

func (l *listField) WithHeight(int) huh.Field {
	l.fit()
	return l
}

// fit sets the description and the height. Huh sizes the list only when
// the height is set, so fit sets it again after each change.
func (l *listField) fit() {
	desc := l.hint
	height := l.rows + 3 // Title, hint, and one spare line if the hint wraps.
	if l.width > 0 {
		frame := huh.ThemeCharm(false).Focused.Base.GetHorizontalFrameSize()
		// Wrap the text before Huh does, so that each line count here is
		// the count that Huh shows.
		wrap := func(s string) string { return lipgloss.Wrap(s, l.width-frame, "") }
		lines := func(s string) int { return lipgloss.Height(wrap(s)) }
		desc = wrap(l.hint)
		height = lines(l.title) + lines(l.hint) + l.rows
		most := 0
		for _, d := range l.details {
			most = max(most, lines(d))
		}
		// Show the detail only if 3 rows of the list still fit below it.
		if most > 0 && (l.limit == 0 || height-l.rows+1+most+min(l.rows, 3) <= l.limit) {
			id, _ := l.Hovered()
			d := l.details[id]
			// Each detail takes the same lines, so the list stays in place.
			desc += "\n\n" + wrap(d) + strings.Repeat("\n", most-lines(d))
			height += 1 + most
		}
	} else if len(l.details) > 0 {
		height += 8 // Until Huh sets the width: a blank line and up to 7 detail lines.
	}
	if l.limit > 0 {
		height = min(height, l.limit)
	}
	l.Description(desc)
	l.MultiSelect.Height(height)
}
