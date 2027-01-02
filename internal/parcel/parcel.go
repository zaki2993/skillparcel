// Package parcel keeps named groups of skills.
package parcel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/store"
)

const maxName = 40

// Parcel is a named group of skills.
type Parcel struct {
	Name   string   `json:"name"`
	Skills []string `json:"skills"`
}

// File is the content of parcels.json.
type File struct {
	Parcels []Parcel `json:"parcels"`
}

func path(statePath string) string { return filepath.Join(filepath.Dir(statePath), "parcels.json") }

// Load reads the parcels. A missing file gives none.
func Load(statePath string) (File, error) {
	var f File
	if statePath == "" {
		return f, nil
	}
	data, err := os.ReadFile(path(statePath))
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	} else if err != nil {
		return f, err
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("cannot read %s: %w", path(statePath), err)
	}
	return f, nil
}

// Save writes the parcels.
func Save(statePath string, f File) error {
	if statePath == "" {
		return errors.New("there is no config folder")
	}
	if f.Parcels == nil {
		f.Parcels = []Parcel{}
	}
	return store.WriteJSON(path(statePath), f)
}

// CheckName returns why name cannot be a parcel name, or nil.
func CheckName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("a parcel name cannot be empty")
	case name != strings.TrimSpace(name):
		return errors.New("a parcel name cannot start or end with a space")
	case utf8.RuneCountInString(name) > maxName:
		return fmt.Errorf("a parcel name has %d characters at most", maxName)
	case strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return errors.New("a parcel name can have only visible characters")
	}
	return nil
}

// Index returns the position of the parcel with this name without case, or -1.
func (f File) Index(name string) int {
	return slices.IndexFunc(f.Parcels, func(p Parcel) bool { return strings.EqualFold(p.Name, name) })
}

// Put adds p, or replaces the parcel named old. It refuses a name that another
// parcel has. An empty old replaces the parcel with the same name.
func (f *File) Put(old string, p Parcel) error {
	if err := CheckName(p.Name); err != nil {
		return err
	}
	at := f.Index(p.Name)
	if old != "" {
		if at >= 0 && !strings.EqualFold(old, p.Name) {
			return fmt.Errorf("there is a parcel %q already", f.Parcels[at].Name)
		}
		at = f.Index(old)
	}
	if at < 0 {
		f.Parcels = append(f.Parcels, p)
		return nil
	}
	f.Parcels[at] = p
	return nil
}

// Status is where one skill of a parcel is.
type Status int

const (
	Missing Status = iota // It is in no agent folder and it is not off.
	On
	Off
)

// StatusOf finds one skill.
func StatusOf(ix off.Index, all []agents.Agent, name string) Status {
	switch {
	case ix.Has(name):
		return Off
	case len(off.Present(all, name)) > 0:
		return On
	}
	return Missing
}

// Plan says what Use of parcel i changes. It turns on the off skills of the
// parcel. It turns off the skills of the other parcels that are not in this
// one. Skills in no parcel do not change.
func (f File) Plan(i int, ix off.Index, all []agents.Agent) (turnOff, turnOn []string) {
	in := map[string]bool{}
	for _, name := range f.Parcels[i].Skills {
		if !in[name] && ix.Has(name) {
			turnOn = append(turnOn, name)
		}
		in[name] = true
	}
	for _, p := range f.Parcels {
		for _, name := range p.Skills {
			if !in[name] && len(off.Present(all, name)) > 0 {
				turnOff = append(turnOff, name)
			}
			in[name] = true
		}
	}
	slices.Sort(turnOff)
	slices.Sort(turnOn)
	return turnOff, turnOn
}
