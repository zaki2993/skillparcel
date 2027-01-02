package history

import (
	"fmt"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/store"
)

// SwitchResult tells what Switch did.
type SwitchResult struct {
	Off      []string // Skills that are off now.
	On       []string // Skills with at least one copy back.
	Problems []string // One line for each part that did not work.
	Saved    bool     // There is a history entry for Undo.
	Err      error    // The history entry could not be saved.
}

// Switch turns skills off and on and records it as one entry. Off goes first.
func Switch(statePath, title string, all []agents.Agent, turnOff, turnOn []string) SwitchResult {
	var res SwitchResult
	tx := Begin(statePath, title)
	for _, name := range turnOff {
		paths, err := off.TurnOff(statePath, all, name, nil)
		if err != nil {
			res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		for _, p := range paths {
			tx.add(FileChange{Path: p, Kind: TurnedOff})
		}
		res.Off = append(res.Off, name)
	}
	for _, name := range turnOn {
		paths, problems, err := off.TurnOn(statePath, all, name, nil)
		for _, p := range paths {
			tx.add(FileChange{Path: p, Kind: TurnedOn})
		}
		if len(paths) > 0 {
			res.On = append(res.On, name)
		}
		for _, p := range problems {
			res.Problems = append(res.Problems, fmt.Sprintf("%s stays off: %s (%s)", name, p.Reason, p.Path))
		}
		if err != nil {
			res.Problems = append(res.Problems, fmt.Sprintf("%s: %v", name, err))
		}
	}
	res.Err = tx.Commit(store.State{}, store.State{})
	res.Saved = tx.Saved()
	return res
}
