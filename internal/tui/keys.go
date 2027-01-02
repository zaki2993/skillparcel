package tui

import "charm.land/bubbles/v2/key"

type keyMap struct {
	Tab1         key.Binding
	Tab2         key.Binding
	Tab3         key.Binding
	Tab4         key.Binding
	Tab5         key.Binding
	Off          key.Binding
	New          key.Binding
	Open         key.Binding
	Pack         key.Binding
	NextTab      key.Binding
	PrevTab      key.Binding
	Up           key.Binding
	Down         key.Binding
	Left         key.Binding
	Right        key.Binding
	Toggle       key.Binding
	SelectAll    key.Binding
	Save         key.Binding
	Add          key.Binding
	Edit         key.Binding
	Delete       key.Binding
	Undo         key.Binding
	Share        key.Binding
	Repair       key.Binding
	InstDeps     key.Binding
	Update       key.Binding
	CheckUpdates key.Binding
	View         key.Binding
	Top          key.Binding
	Bottom       key.Binding
	Search       key.Binding
	Sort         key.Binding
	PrevCat      key.Binding
	NextCat      key.Binding
	PgUp         key.Binding
	PgDown       key.Binding
	Cancel       key.Binding
	ForceQ       key.Binding
	Quit         key.Binding
}

func newKeyMap() keyMap {
	return keyMap{
		Tab1: key.NewBinding(
			key.WithKeys("1"),
			key.WithHelp("1", "discover"),
		),
		Tab2: key.NewBinding(
			key.WithKeys("2"),
			key.WithHelp("2", "installed"),
		),
		Tab3: key.NewBinding(
			key.WithKeys("3"),
			key.WithHelp("3", "agents"),
		),
		Tab4: key.NewBinding(
			key.WithKeys("4"),
			key.WithHelp("4", "health"),
		),
		Tab5: key.NewBinding(
			key.WithKeys("5"),
			key.WithHelp("5", "parcels"),
		),
		Off: key.NewBinding(
			key.WithKeys("o"),
			key.WithHelp("o", "off or on"),
		),
		Open: key.NewBinding(
			key.WithKeys("O"),
			key.WithHelp("O", "open a parcel"),
		),
		Pack: key.NewBinding(
			key.WithKeys("p"),
			key.WithHelp("p", "pack"),
		),
		New: key.NewBinding(
			key.WithKeys("n"),
			key.WithHelp("n", "new parcel"),
		),
		NextTab: key.NewBinding(
			key.WithKeys("tab"),
			key.WithHelp("tab", "next"),
		),
		PrevTab: key.NewBinding(
			key.WithKeys("shift+tab"),
			key.WithHelp("shift+tab", "prev"),
		),
		Up: key.NewBinding(
			key.WithKeys("up", "k"),
			key.WithHelp("↑/k", "up"),
		),
		Down: key.NewBinding(
			key.WithKeys("down", "j"),
			key.WithHelp("↓/j", "down"),
		),
		Left: key.NewBinding(
			key.WithKeys("left", "h"),
			key.WithHelp("←/h", "left"),
		),
		Right: key.NewBinding(
			key.WithKeys("right", "l"),
			key.WithHelp("→/l", "right"),
		),
		Toggle: key.NewBinding(
			key.WithKeys("space", "x"),
			key.WithHelp("space", "toggle"),
		),
		SelectAll: key.NewBinding(
			key.WithKeys("a"),
			key.WithHelp("a", "select all"),
		),
		Save: key.NewBinding(
			key.WithKeys("enter"),
			key.WithHelp("enter", "save"),
		),
		Add: key.NewBinding(
			key.WithKeys("a"),
			key.WithHelp("a", "add custom"),
		),
		Edit: key.NewBinding(
			key.WithKeys("e"),
			key.WithHelp("e", "edit custom"),
		),
		Undo: key.NewBinding(
			key.WithKeys("z"),
			key.WithHelp("z", "undo"),
		),
		Delete: key.NewBinding(
			key.WithKeys("d", "backspace"),
			key.WithHelp("d", "remove custom"),
		),
		Share: key.NewBinding(
			key.WithKeys("s"),
			key.WithHelp("s", "share"),
		),
		Repair: key.NewBinding(
			key.WithKeys("r"),
			key.WithHelp("r", "repair"),
		),
		InstDeps: key.NewBinding(
			key.WithKeys("i"),
			key.WithHelp("i", "install deps"),
		),
		Update: key.NewBinding(
			key.WithKeys("u"),
			key.WithHelp("u", "update"),
		),
		CheckUpdates: key.NewBinding(
			key.WithKeys("U"),
			key.WithHelp("U", "check all"),
		),
		View: key.NewBinding(
			key.WithKeys("v"),
			key.WithHelp("v", "view files"),
		),
		Top: key.NewBinding(
			key.WithKeys("g", "home"),
			key.WithHelp("g", "top"),
		),
		Bottom: key.NewBinding(
			key.WithKeys("G", "end"),
			key.WithHelp("G", "end"),
		),
		Search: key.NewBinding(
			key.WithKeys("/"),
			key.WithHelp("/", "search"),
		),
		Sort: key.NewBinding(
			key.WithKeys("s"),
			key.WithHelp("s", "sort"),
		),
		PrevCat: key.NewBinding(
			key.WithKeys("["),
			key.WithHelp("[", "prev category"),
		),
		NextCat: key.NewBinding(
			key.WithKeys("]"),
			key.WithHelp("]", "next category"),
		),
		PgUp: key.NewBinding(
			key.WithKeys("pgup"),
			key.WithHelp("pgup", "page up"),
		),
		PgDown: key.NewBinding(
			key.WithKeys("pgdown"),
			key.WithHelp("pgdn", "page down"),
		),
		Cancel: key.NewBinding(
			key.WithKeys("esc"),
			key.WithHelp("esc", "cancel"),
		),
		ForceQ: key.NewBinding(
			key.WithKeys("ctrl+c"),
		),
		Quit: key.NewBinding(
			key.WithKeys("q", "ctrl+c"),
			key.WithHelp("q", "quit"),
		),
	}
}
