package parcel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/off"
)

func TestNamesAndSave(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	var f File
	for _, bad := range []string{"", "  ", strings.Repeat("a", 41), "a\tb", "a\x1b[31m"} {
		if err := f.Put("", Parcel{Name: bad}); err == nil {
			t.Errorf("name %q passed", bad)
		}
	}
	if err := f.Put("", Parcel{Name: "Web", Skills: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.Put("", Parcel{Name: "web", Skills: []string{"b"}}); err != nil || len(f.Parcels) != 1 {
		t.Fatalf("%v %+v", err, f)
	}
	if err := f.Put("", Parcel{Name: "text"}); err != nil {
		t.Fatal(err)
	}
	if err := f.Put("text", Parcel{Name: "WEB"}); err == nil {
		t.Error("a parcel took the name of another")
	}
	if err := Save(statePath, f); err != nil {
		t.Fatal(err)
	}
	got, err := Load(statePath)
	if err != nil || len(got.Parcels) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestPlanWithSharedSkills(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"both", "onlyb", "loose"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	all := []agents.Agent{{Name: "one", Folders: []string{dir}}}
	ix := off.Index{Skills: []off.Skill{{Name: "onlya", Entries: []off.Entry{{}}}}}
	f := File{Parcels: []Parcel{
		{Name: "a", Skills: []string{"both", "onlya", "gone"}},
		{Name: "b", Skills: []string{"both", "onlyb", "gone"}},
	}}
	turnOff, turnOn := f.Plan(0, ix, all)
	if !slices.Equal(turnOff, []string{"onlyb"}) || !slices.Equal(turnOn, []string{"onlya"}) {
		t.Errorf("off %v, on %v", turnOff, turnOn)
	}
	for name, want := range map[string]Status{"both": On, "onlya": Off, "gone": Missing} {
		if got := StatusOf(ix, all, name); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
