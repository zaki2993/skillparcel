package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/store"
)

func TestAddTracksNewAgentThatReadsAnExistingCopy(t *testing.T) {
	setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &out, &errBuf); code != 0 {
		t.Fatalf("add: %d %s", code, errBuf.String())
	}
	// Pi reads the same shared folder as Codex.
	cfgPath, _ := store.ConfigPath()
	if err := store.Save(cfgPath, store.Config{Agents: []string{"codex", "pi"}}); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"add", src, "--yes"}, &out, &errBuf); code != 0 {
		t.Fatalf("re-add: %d %s", code, errBuf.String())
	}
	statePath, _ := store.StatePath()
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.Skills[0].Agents, "pi") || !st.Skills[0].Results["pi"].Installed {
		t.Errorf("pi is not tracked: %+v", st.Skills[0])
	}
}

func TestAddLocalAcceptsFolderNameThatDiffersFromSkillName(t *testing.T) {
	home := setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	renamed := filepath.Join(filepath.Dir(src), "my-checkout")
	if err := os.Rename(src, renamed); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", renamed, "--yes"}, &out, &errBuf); code != 0 {
		t.Fatalf("add: %d %s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")); err != nil {
		t.Error(err)
	}
}

func TestAddGitHubLinkErrors(t *testing.T) {
	setupAgents(t, "codex")
	for src, want := range map[string]string{
		"https://github.com/acme/pack/tree/main/skills/demo": "skillparcel add acme/pack --skill demo",
		"github.com/acme/pack/tree/main/skills/demo":         "skillparcel add acme/pack --skill demo",
		"https://GitHub.com/acme/pack/tree/main/":            "Try: skillparcel add acme/pack\n",
		"https://github.com/acme":                            "is not a GitHub repository link",
	} {
		var out, errBuf bytes.Buffer
		if code := Run([]string{"add", src, "--yes"}, &out, &errBuf); code != 1 || !strings.Contains(errBuf.String(), want) {
			t.Errorf("%s: code=%d stderr=%q, want %q", src, code, errBuf.String(), want)
		}
	}
}

func TestAddPreviewIsSanitized(t *testing.T) {
	setupAgents(t, "codex")
	src := writeSkillDir(t, filepath.Join(t.TempDir(), "evil\x1b[2J"), "demo", "Demo.", nil, nil)
	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", src}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "Source:") {
		t.Fatalf("add preview: %d %s", code, errBuf.String())
	}
	if strings.ContainsRune(out.String(), '\x1b') {
		t.Errorf("raw escape in %q", out.String())
	}
	out.Reset()
	if code := Run([]string{"add", src, "--yes"}, &bytes.Buffer{}, &errBuf); code != 0 {
		t.Fatalf("add: %d %s", code, errBuf.String())
	}
	if code := Run([]string{"list"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "Source:") || strings.ContainsRune(out.String(), '\x1b') {
		t.Errorf("list: code=%d out=%q", code, out.String())
	}
}

func TestRemovePreviewIsSanitized(t *testing.T) {
	var out bytes.Buffer
	printRemovePreview(&out, "/home/x", cliRemovePlan{Name: "demo", Source: "https://e.com/\x1b[2Jx", Dependents: []string{"a\x1b[2J"}})
	if strings.ContainsRune(out.String(), '\x1b') {
		t.Errorf("raw escape in %q", out.String())
	}
}
