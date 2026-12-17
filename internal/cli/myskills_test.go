package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
	want := []string{"demo ✓ 2 of 2 agents", "other not shared · only Claude Code"}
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
	if got := labels((*shown)[0]); !slices.Equal(got, []string{"Share 1 skill with your other agents", "Back to the list"}) {
		t.Errorf("actions = %q", got)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "other", "SKILL.md")) || !exists(filepath.Join(original, "SKILL.md")) {
		t.Errorf("the copy or the original is missing, output:\n%s", out)
	}
	if got := labels((*lists)[1]); !slices.Equal(got, []string{"other ✓ 2 of 2 agents"}) {
		t.Errorf("labels after share = %q", got)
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
	if got := labels((*lists)[0]); !slices.Equal(got, []string{"demo ✓ 1 of 2 agents · repair needed"}) {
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

// Two versions of one skill cannot be shared together.
func TestMySkillsOneVersion(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude", "pi")
	saveAgents(t, "claude", "pi")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	lists, _ := fakeMySkills(t, [][]string{{"demo"}}, nil)

	code, _, errOut := runCmd(t)
	if code != 1 || len(*lists) != 2 || !strings.Contains(errOut, "choose one version of demo") {
		t.Errorf("exit code = %d, lists = %d, stderr = %q", code, len(*lists), errOut)
	}
	if got := labels((*lists)[0]); len(got) != 2 || !strings.HasSuffix(got[0], "versions differ") {
		t.Errorf("labels = %q", got)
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
	if code != 0 || !strings.Contains(out, "Your agents already have 1 skill that Skillparcel did not install.") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
}
