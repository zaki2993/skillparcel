package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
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
	field := huh.NewMultiSelect[string]().
		Title(title).
		Description("Space selects. Enter saves. Esc cancels.").
		Value(&ids). // Set before Options, so the saved choices start selected.
		Options(opts...).
		Filterable(false).
		Height(len(options) + 3). // Title, hint, and one spare line if the hint wraps.
		Validate(func(v []string) error {
			if len(v) == 0 {
				return errors.New("select at least one agent")
			}
			return nil
		})
	ok, err = runField(field)
	return ids, ok, err
}

const (
	menuBrowse = "browse"
	menuSearch = "search"
	menuList   = "list"
	menuRemove = "remove"
	menuSync   = "sync"
	menuImport = "import"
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
			huh.NewOption("Install skills by category", menuBrowse),
			huh.NewOption("Search skills by task", menuSearch),
			huh.NewOption("Show my skills", menuList),
			huh.NewOption("Remove skills", menuRemove),
			huh.NewOption("Repair missing copies", menuSync),
			huh.NewOption("Share skills from one agent with the others", menuImport),
			huh.NewOption("Change agents", menuAgents),
			huh.NewOption("Quit", menuQuit),
		).
		Value(&choice)
	ok, err = runField(field)
	return choice, ok, err
}

// chooseSkills shows a list of skill names to remove. It returns the
// selected names, or ok false if the user cancels.
var chooseSkills = func(names []string) (picked []string, ok bool, err error) {
	field := huh.NewMultiSelect[string]().
		Title("Choose the skills to remove").
		Description("Space selects. Enter continues. Esc cancels.").
		Options(huh.NewOptions(names...)...).
		Value(&picked).
		Filterable(false).
		Height(min(len(names), 10) + 3). // Title, hint, and one spare line if the hint wraps.
		Validate(func(v []string) error {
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
	form := huh.NewForm(huh.NewGroup(field)).WithKeyMap(keys).WithOutput(os.Stdout)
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
	for i, o := range options {
		opts[i] = huh.NewOption(o.Label, o.ID)
	}
	const hint = "Space selects. Enter continues. Esc cancels."
	field := huh.NewMultiSelect[string]().
		Title(title).
		Description(hint).
		Options(opts...).
		Value(&ids).
		Filterable(false).
		Height(min(len(options), 10) + 3). // Title, hint, and one spare line if the hint wraps.
		Validate(check)
	details := map[string]string{}
	for _, o := range options {
		if o.Detail != "" {
			details[o.ID] = hint + "\n\n" + o.Detail
		}
	}
	if len(details) == 0 {
		ok, err = runField(field)
		return ids, ok, err
	}
	// Room for a blank line and a detail of up to 7 lines after wrapping.
	field.Height(min(len(options), 10) + 3 + 8)
	d := &detailSelect{MultiSelect: field, details: details}
	d.showDetail()
	ok, err = runField(d)
	return ids, ok, err
}

// detailSelect is a multi-select that shows the detail of the entry under
// the cursor in place of its description.
type detailSelect struct {
	*huh.MultiSelect[string]
	details map[string]string
}

func (d *detailSelect) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	_, cmd := d.MultiSelect.Update(msg)
	d.showDetail()
	// Huh keeps the model that Update returns, so return the wrapper.
	return d, cmd
}

func (d *detailSelect) showDetail() {
	if id, ok := d.Hovered(); ok {
		d.Description(d.details[id])
	}
}
