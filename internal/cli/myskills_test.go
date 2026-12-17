package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/store"
)

// fakeMySkills opens My skills from the menu, then quits. Each call of
// the skill list takes the next entry of picks: the labels to select, or
// nil to go back. Each call of the action list takes the next entry of
// actions. It returns the options of each skill list and of each action
// list that showed.
func fakeMySkills(t *testing.T, picks [][]string, actions []string) (lists, shown *[][]skillOption) {
	t.Helper()
	choices := []string{menuMine, menuQuit}
	fakeTerminal(t, nil, func([]string) (string, bool, error) {
		c := choices[0]
		choices = choices[1:]
		return c, true, nil
	})
	oldList, oldAction := chooseList, chooseAction
	t.Cleanup(func() { chooseList, chooseAction = oldList, oldAction })
	lists, shown = new([][]skillOption), new([][]skillOption)
	chooseList = func(_ string, options []skillOption, _ func([]string) error) ([]string, bool, error) {
		*lists = append(*lists, options)
		if len(picks) == 0 || picks[0] == nil {
			return nil, false, nil
		}
		var ids []string
		for _, o := range options {
			if slices.ContainsFunc(picks[0], func(p string) bool { return strings.HasPrefix(o.Label, p+" ") }) {
				ids = append(ids, o.ID)
			}
		}
		picks = picks[1:]
		return ids, true, nil
	}
	chooseAction = func(_ string, options []skillOption) (string, bool, error) {
		*shown = append(*shown, options)
		a := actions[0]
		actions = actions[1:]
		return a, true, nil
	}
	return lists, shown
}

// labels returns the labels of options, with the spaces joined.
func labels(options []skillOption) []string {
	var out []string
	for _, o := range options {
		out = append(out, strings.Join(strings.Fields(o.Label), " "))
	}
	return out
}

// My skills lists the recorded skills and the skills that the agents had
// before, with the state of each.
func TestMySkillsShowsAll(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	lists, _ := fakeMySkills(t, nil, nil)

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 1 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	options := (*lists)[0]
	want := []string{"demo ✓ 2 of 2 agents", "other not shared · 1 of 2 agents"}
	if got := labels(options); !slices.Equal(got, want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
	if d := options[0].Detail; !strings.Contains(d, "✓ Codex  ~/.agents/skills/demo") || !strings.Contains(d, "✓ Claude Code  ~/.claude/skills/demo") {
		t.Errorf("demo detail:\n%s", d)
	}
	if d := options[1].Detail; !strings.Contains(d, "never changes or removes it") || !strings.Contains(d, "Folder: ~/.claude/skills/other") {
		t.Errorf("other detail:\n%s", d)
	}
}

// Share copies a skill that only one agent had to the other agents and
// records it. The list then shows it as recorded.
func TestMySkillsShare(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	original := putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	fakeConfirm(t, true)
	lists, shown := fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	if got := labels((*shown)[0]); !slices.Equal(got, []string{"Share 1 skill with your agents", "Back to the list"}) {
		t.Errorf("actions = %q", got)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "other", "SKILL.md")) || !exists(filepath.Join(original, "SKILL.md")) {
		t.Errorf("the copy or the original is missing, output:\n%s", out)
	}
	if got := labels((*lists)[1]); !slices.Equal(got, []string{"other ✓ 2 of 2 agents"}) {
		t.Errorf("labels after share = %q\n%s", got, (*lists)[1][0].Detail)
	}
}

// A recorded skill with a missing copy offers repair. Remove deletes the
// copies, and then My skills has nothing to show.
func TestMySkillsRepairAndRemove(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	if err := os.RemoveAll(filepath.Join(home, ".agents", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	lists, shown := fakeMySkills(t, [][]string{{"demo"}}, []string{actionRemove})

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 1 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"demo 1 of 2 agents · repair needed"}) {
		t.Errorf("labels = %q", got)
	}
	want := []string{"Repair the missing copies of 1 skill", "Remove 1 skill", "Back to the list"}
	if got := labels((*shown)[0]); !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
	if exists(filepath.Join(home, ".claude", "skills", "demo")) || !strings.Contains(out, "Your agents have no skills yet.") {
		t.Errorf("remove did not finish, output:\n%s", out)
	}
}

// Two versions of one skill show their versions, so that each row has its
// own label. They cannot be shared together.
func TestMySkillsOneVersion(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude", "pi")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	lists, _ := fakeMySkills(t, [][]string{{"demo"}}, nil)

	code, _, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 || !strings.Contains(errOut, "choose one version of demo") {
		t.Errorf("exit code = %d, lists = %d, stderr = %q", code, len(*lists), errOut)
	}
	got := labels((*lists)[0])
	if len(got) != 2 || got[0] == got[1] || !strings.Contains((*lists)[0][0].Detail, "Share only one.") ||
		!strings.Contains((*lists)[0][0].Detail, "Cannot share with Pi: a different copy of demo is already there") {
		t.Errorf("labels = %q", got)
	}
}

// Remove deletes only the selected record, also when another record has
// the same name.
func TestMySkillsRemovesOnlySelected(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex")
	installDemo(t)
	saveAgents(t, "claude")
	other := skillDir(t, "demo")
	writeFile(t, filepath.Join(other, "notes.md"), "second version")
	if code, _, errOut := runAddCmd(t, other); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	saveAgents(t, "codex", "claude")
	state, _ := loadState(t)
	if len(state.Skills) != 2 {
		t.Fatalf("records = %+v", state.Skills)
	}
	keep := state.Skills[1].Hash[:7]
	lists, shown := fakeMySkills(t, [][]string{{"demo " + state.Skills[0].Hash[:7]}}, []string{actionRemove, actionBack})
	// The second pass of the list selects nothing and goes back.
	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	if got := labels((*shown)[0]); got[0] != "Remove 1 skill" {
		t.Errorf("actions = %q", got)
	}
	state, _ = loadState(t)
	if len(state.Skills) != 1 || !strings.HasPrefix(state.Skills[0].Hash, keep) {
		t.Errorf("records after remove = %+v", state.Skills)
	}
	if exists(filepath.Join(home, ".agents", "skills", "demo")) || !exists(filepath.Join(home, ".claude", "skills", "demo", "notes.md")) {
		t.Errorf("remove deleted the wrong copy, output:\n%s", out)
	}
}

// Repair puts back a missing copy. Back and Esc on the actions return to
// the list.
func TestMySkillsRepair(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	copy := filepath.Join(home, ".agents", "skills", "demo")
	if err := os.RemoveAll(copy); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, [][]string{{"demo"}, {"demo"}, {"demo"}}, []string{actionBack, "", actionRepair})
	oldAction := chooseAction
	chooseAction = func(title string, options []skillOption) (string, bool, error) {
		id, _, err := oldAction(title, options)
		return id, id != "", err // An empty ID stands for Esc.
	}

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 4 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	if !exists(filepath.Join(copy, "SKILL.md")) {
		t.Errorf("repair did not put the copy back, output:\n%s", out)
	}
	if got := labels((*lists)[3]); !slices.Equal(got, []string{"demo ✓ 2 of 2 agents"}) {
		t.Errorf("labels after repair = %q", got)
	}
}

// A copy that an agent skipped, because another skill has the name, is not
// shown as a repair.
func TestMySkillsSkippedAgentIsNoRepair(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	theirs := filepath.Join(home, ".claude", "skills", "demo")
	writeFile(t, filepath.Join(theirs, "README"), "not a skill")
	fakeConfirm(t, true)
	runAddCmd(t, skillDir(t, "demo")) // Exit code 1: Claude Code skipped it.
	lists, shown := fakeMySkills(t, [][]string{{"demo"}}, []string{actionBack})

	code, out, errOut := runCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"demo 1 of 2 agents · see details"}) {
		t.Errorf("labels = %q", got)
	}
	if got := labels((*shown)[0]); !slices.Equal(got, []string{"Remove 1 skill", "Back to the list"}) {
		t.Errorf("actions = %q", got)
	}
}

// A skill that every selected agent reads is not offered for sharing. A
// mixed selection offers each action for its part only.
func TestMySkillsMixedSelection(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "pi", "claude")
	saveAgents(t, "codex", "pi")
	installDemo(t)
	putSkill(t, filepath.Join(home, ".agents", "skills"), "everyone", "")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	lists, shown := fakeMySkills(t, [][]string{{"demo", "everyone", "other"}}, []string{actionBack})

	if code, out, errOut := runCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	want := []string{"demo ✓ 2 of 2 agents", "everyone ✓ all your agents have it", "other not shared · 0 of 2 agents"}
	if got := labels((*lists)[0]); !slices.Equal(got, want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
	want = []string{"Share 1 skill with your agents", "Remove 1 skill that Skillparcel installed", "Back to the list"}
	if got := labels((*shown)[0]); !slices.Equal(got, want) {
		t.Errorf("actions = %q, want %q", got, want)
	}
}

// A failed action returns to the list, and the exit code at quit is 1.
func TestMySkillsFailedAction(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	lists, _ := fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})
	old := confirm
	t.Cleanup(func() { confirm = old })
	confirm = func(string, string) (bool, error) { return false, errors.New("broken terminal") }

	code, _, errOut := runCmd(t)
	if code != 1 || len(*lists) != 2 || !strings.Contains(errOut, "Nothing was shared.") {
		t.Errorf("exit code = %d, lists = %d, stderr = %q", code, len(*lists), errOut)
	}
}

// The first use tells about the skills that the agents had before.
func TestFirstUseHintsFoundSkills(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	fakeTerminal(t,
		func([]agentOption) ([]string, bool, error) { return []string{"codex", "claude"}, true, nil },
		func([]string) (string, bool, error) { return menuQuit, true, nil })
	code, out, _ := runCmd(t)
	if code != 0 || !strings.Contains(out, "Your agents have 1 skill that some of your agents lack. Open My skills to share it.") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
}

// The first use gives no hint when no other agent could get a skill.
func TestFirstUseNoHint(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	fakeTerminal(t,
		func([]agentOption) ([]string, bool, error) { return []string{"claude"}, true, nil },
		func([]string) (string, bool, error) { return menuQuit, true, nil })
	code, out, _ := runCmd(t)
	if code != 0 || strings.Contains(out, "Open My skills") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
}

// After a share, a record covers every folder that held the skill, so the
// list does not show it twice.
func TestMySkillsShareTwoIdenticalCopies(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude", "pi")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "other", "")
	fakeConfirm(t, true)
	lists, _ := fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	// Pi now reads 2 copies, so the status asks to see the details.
	if got := labels((*lists)[1]); !slices.Equal(got, []string{"other ✓ 3 of 3 agents · see details"}) {
		t.Errorf("labels after share = %q", got)
	}
}

// A link to a skill folder counts as a copy of the skill, not as a
// different skill.
func TestMySkillsLinkedCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	real := putSkill(t, filepath.Join(home, ".agents", "skills"), "other", "")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".claude", "skills", "other")); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"other ✓ all your agents have it"}) {
		t.Errorf("labels = %q\n%s", got, (*lists)[0][0].Detail)
	}
}

// Entries that are not valid skills do not hide behind "no skills yet".
func TestMySkillsOnlyInvalidEntries(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude")
	saveAgents(t, "claude")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeMySkills(t, nil, nil)

	_, out, _ := runCmd(t)
	if !strings.Contains(out, "hold 1 entry that Skillparcel cannot use") || strings.Contains(out, "no skills yet") {
		t.Errorf("output:\n%s", out)
	}
}

// An edit to the original after a share shows as its own row.
func TestMySkillsEditedOriginal(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	original := putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	fakeConfirm(t, true)
	fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})
	if code, out, errOut := runCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}

	writeFile(t, filepath.Join(original, "notes.md"), "edited")
	lists, _ := fakeMySkills(t, nil, nil)
	runCmd(t)
	if got := labels((*lists)[0]); len(got) != 2 {
		t.Errorf("labels = %q", got)
	}
}

// After a share, an identical copy in the folder of an agent that the user
// did not choose stays a row, with only its own folder.
func TestMySkillsShareKeepsOtherCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "other", "")
	fakeConfirm(t, true)
	lists, _ := fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})

	if code, out, errOut := runCmd(t); code != 0 || len(*lists) != 2 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	after := (*lists)[1]
	i := slices.IndexFunc(after, func(o skillOption) bool { return strings.Contains(o.Label, "all your agents have it") })
	if i < 0 || len(after) != 2 {
		t.Fatalf("labels after share = %q", labels(after))
	}
	if d := after[i].Detail; strings.Contains(d, ".claude") || !strings.Contains(d, "Folder: ~/.pi/agent/skills/other") {
		t.Errorf("detail:\n%s", d)
	}
}

// A selection with no possible action returns to the list with a reason.
func TestMySkillsNoAction(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude")
	saveAgents(t, "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	lists, shown := fakeMySkills(t, [][]string{{"other"}}, nil)

	code, out, _ := runCmd(t)
	if code != 0 || len(*lists) != 2 || len(*shown) != 0 || !strings.Contains(out, "No action fits the selected skills.") {
		t.Errorf("exit code = %d, lists = %d, actions = %d, output:\n%s", code, len(*lists), len(*shown), out)
	}
}

// The hint counts skill names, not versions.
func TestFirstUseHintCountsNames(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	fakeTerminal(t,
		func([]agentOption) ([]string, bool, error) { return []string{"codex", "claude", "pi"}, true, nil },
		func([]string) (string, bool, error) { return menuQuit, true, nil })
	_, out, _ := runCmd(t)
	if !strings.Contains(out, "Your agents have 1 skill that some of your agents lack.") {
		t.Errorf("output:\n%s", out)
	}
}

// An agent with no install result and no copy does not count, and Repair
// is offered.
func TestMySkillsNoResultNeedsRepair(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	delete(state.Skills[0].Results, "claude")
	if err := store.SaveState(path, state); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(home, ".claude", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"demo 1 of 2 agents · repair needed"}) {
		t.Errorf("labels = %q", got)
	}
}

// A link to a missing folder is no copy.
func TestMySkillsDanglingLink(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	copy := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.RemoveAll(copy); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone"), copy); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"demo 1 of 2 agents · see details"}) {
		t.Errorf("labels = %q", got)
	}
}

// Share succeeds when another agent reads the skill through a link to it.
func TestMySkillsShareWithLinkedAgent(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude", "pi")
	real := putSkill(t, filepath.Join(home, ".claude", "skills"), "other", "")
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".pi", "agent", "skills", "other")); err != nil {
		t.Fatal(err)
	}
	fakeConfirm(t, true)
	lists, _ := fakeMySkills(t, [][]string{{"other"}}, []string{actionShare})

	code, out, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 {
		t.Fatalf("exit code = %d, lists = %d, stderr = %q, output:\n%s", code, len(*lists), errOut, out)
	}
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"other not shared · 2 of 3 agents"}) {
		t.Errorf("labels before share = %q", got)
	}
	if got := labels((*lists)[1]); len(got) != 1 || !strings.HasPrefix(got[0], "other ✓ 3 of 3 agents") {
		t.Errorf("labels after share = %q\n%s", got, (*lists)[1][0].Detail)
	}
}

// Repair puts back only the copies of the selected records.
func TestMySkillsRepairsOnlySelected(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	if code, _, errOut := runAddCmd(t, skillDir(t, "other")); code != 0 {
		t.Fatalf("add other: exit code = %d, stderr = %q", code, errOut)
	}
	for _, name := range []string{"demo", "other"} {
		if err := os.RemoveAll(filepath.Join(home, ".agents", "skills", name)); err != nil {
			t.Fatal(err)
		}
	}
	fakeMySkills(t, [][]string{{"demo"}}, []string{actionRepair})

	if code, out, errOut := runCmd(t); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")) || exists(filepath.Join(home, ".agents", "skills", "other")) {
		t.Error("repair did not act on the selected record only")
	}
}

// A recorded skill and another version of it cannot be selected together,
// so that Share cannot put another version in the record's folders.
func TestMySkillsRecordAndOtherVersion(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	lists, _ := fakeMySkills(t, [][]string{{"demo"}}, nil)

	code, _, errOut := runCmd(t)
	if code != 0 || len(*lists) != 2 || !strings.Contains(errOut, "choose one version of demo") {
		t.Errorf("exit code = %d, lists = %d, stderr = %q", code, len(*lists), errOut)
	}
}

func TestMySkillsShareWaitsForRepair(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	if err := os.RemoveAll(filepath.Join(home, ".claude", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	var other *skillOption
	for i, o := range (*lists)[0] {
		if !strings.Contains(o.Label, "repair needed") {
			other = &(*lists)[0][i]
		}
	}
	if other == nil || !strings.Contains(other.Label, "cannot share") || !strings.Contains(other.Detail, "Repair or remove it first") {
		t.Errorf("labels = %q", labels((*lists)[0]))
	}
}

func TestMySkillsSkippedWithRows(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude")
	saveAgents(t, "claude")
	installDemo(t)
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, [][]string{{"demo"}, nil}, []string{actionBack})

	_, out, _ := runCmd(t)
	if len(*lists) != 2 || strings.Count(out, "also hold 1 entry that Skillparcel cannot use") != 1 {
		t.Errorf("lists = %d, output:\n%s", len(*lists), out)
	}
}

func TestProblemsForRecordAgents(t *testing.T) {
	s := &session{all: agents.Known(t.TempDir(), func(string) string { return "" })}
	r := store.SkillRecord{Name: "demo", Agents: []string{"codex"}}
	problems := []string{"demo for Claude Code: no copy", "demo for Codex: no copy", "demo: no source", "other: no source"}
	got := s.problemsFor(r, problems)
	if want := []string{"demo for Codex: no copy", "demo: no source"}; !slices.Equal(got, want) {
		t.Errorf("problemsFor = %q, want %q", got, want)
	}
}

func TestMySkillsShareWaitsForTwoSavedVersions(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	other := state.Skills[0]
	other.Hash = strings.Repeat("0", len(other.Hash))
	state.Skills = append(state.Skills, other)
	if err := store.SaveState(path, state); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(home, ".claude", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	var foundBlocked bool
	for _, o := range (*lists)[0] {
		if strings.Contains(o.Label, "not shared") {
			t.Errorf("labels = %q\n%s", labels((*lists)[0]), o.Detail)
		}
		if strings.Contains(o.Label, "cannot share") && strings.Contains(o.Detail, "Repair or remove it first") {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Errorf("expected cannot share row, labels = %q", labels((*lists)[0]))
	}
}

func TestMySkillsShareWaitsForSameVersionRepair(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	if err := os.RemoveAll(filepath.Join(home, ".claude", "skills", "demo")); err != nil {
		t.Fatal(err)
	}
	// The identical Codex copy becomes a skill that no record names.
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	state.Skills[0].Agents = []string{"claude"}
	delete(state.Skills[0].Results, "codex")
	state.Skills[0].Owned = slices.DeleteFunc(state.Skills[0].Owned, func(p string) bool { return strings.Contains(p, ".agents") })
	if err := store.SaveState(path, state); err != nil {
		t.Fatal(err)
	}
	lists, _ := fakeMySkills(t, nil, nil)

	runCmd(t)
	var foundBlocked bool
	for _, o := range (*lists)[0] {
		if strings.Contains(o.Label, "not shared") {
			t.Errorf("labels = %q\n%s", labels((*lists)[0]), o.Detail)
		}
		if strings.Contains(o.Label, "cannot share") && strings.Contains(o.Detail, "Repair or remove it first") {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Errorf("expected cannot share row, labels = %q", labels((*lists)[0]))
	}
}
