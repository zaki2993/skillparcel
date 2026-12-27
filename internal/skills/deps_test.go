package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
)

func writeTestSkill(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := fmt.Sprintf("---\nname: %s\ndescription: Skill %s.\n---\n\n%s\n", name, name, body)
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestParseDepsFrontmatterAndLinks(t *testing.T) {
	raw := []byte(`---
name: phase-loop
description: Runs a phased workflow.
depends:
  - full-send
  - "owner/external-repo"
  - https://example.com/skill
  - 42
  - true
  - {bad: map}
---

Read [full-stop](../full-stop/SKILL.md) and [council](../council/SKILL.md#rules).
Check [nested](./nested-helper/SKILL.md "title").
Ignore [self](./SKILL.md), [image](../img/SKILL.md) -> ![alt](../img/SKILL.md).
Ignore [abs](/etc/SKILL.md) and [url](https://example.com/foo/SKILL.md).
Ignore inline ` + "`[ghost](../ghost/SKILL.md)`" + ` code.

` + "```markdown\n[fenced](../fenced/SKILL.md)\n```" + `

~~~
[tilde](../tilde/SKILL.md)
~~~
`)

	refs := ParseDeps(raw)
	gotNames := DeclaredDepNames("phase-loop", raw)
	// img appears once as a normal link too, so expect it; ghost/fenced/tilde/abs/url/self must not appear.
	for _, want := range []string{"council", "full-send", "full-stop", "img", "nested-helper"} {
		if !slices.Contains(gotNames, want) {
			t.Errorf("DeclaredDepNames missing %q in %v", want, gotNames)
		}
	}
	for _, forbid := range []string{"ghost", "fenced", "tilde", "phase-loop"} {
		if slices.Contains(gotNames, forbid) {
			t.Errorf("DeclaredDepNames unexpectedly included %q in %v", forbid, gotNames)
		}
	}

	var externals []string
	for _, r := range refs {
		if r.Source == "frontmatter" && r.Name == "" {
			externals = append(externals, r.Raw)
		}
	}
	wantExt := []string{"owner/external-repo", "https://example.com/skill"}
	if !reflect.DeepEqual(externals, wantExt) {
		t.Errorf("external refs = %v, want %v", externals, wantExt)
	}

	// Single-string frontmatter depends.
	single := []byte("---\nname: a\ndescription: A.\ndepends: helper-one\n---\n")
	if got := DeclaredDepNames("a", single); !reflect.DeepEqual(got, []string{"helper-one"}) {
		t.Errorf("single depends = %v, want [helper-one]", got)
	}

	// Escaping links (more than one parent up) must not enter DeclaredDepNames.
	escaped := []byte("---\nname: a\ndescription: A.\n---\nSee [etc](../../../etc/SKILL.md) and [ok](../ok-sib/SKILL.md).\n")
	if got := DeclaredDepNames("a", escaped); !reflect.DeepEqual(got, []string{"ok-sib"}) {
		t.Errorf("escaped DeclaredDepNames = %v, want [ok-sib]", got)
	}

	// C1 control characters (e.g. U+009B CSI) must be rejected in frontmatter depends.
	c1 := []byte("---\nname: a\ndescription: A.\ndepends: \"evil\u009b[31m/repo\"\n---\n")
	if got := ParseDeps(c1); len(got) != 0 {
		t.Errorf("ParseDeps accepted C1 control char: %+v", got)
	}

	// Invalid depends shape must not break Read.
	dir := filepath.Join(t.TempDir(), "weird")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	weird := "---\nname: weird\ndescription: Weird deps.\ndepends:\n  nested: [1, 2]\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(weird), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatalf("Read failed on unusual depends shape: %v", err)
	}
	if len(s.Depends) != 0 {
		t.Errorf("weird.Depends = %v, want empty", s.Depends)
	}
}

func TestResolveRepoDepsTransitiveDiamondCycleAndSafety(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	// Chain + diamond: phase-loop -> full-stop -> full-send -> shared, and phase-loop -> council -> shared.
	// Cycle: full-send -> full-stop.
	seed := writeTestSkill(t, filepath.Join(root, "skills", "phase-loop"), "phase-loop",
		"Read [full-stop](../full-stop/SKILL.md) and [council](../council/SKILL.md).")
	writeTestSkill(t, filepath.Join(root, "skills", "full-stop"), "full-stop",
		"Read [full-send](../full-send/SKILL.md).")
	writeTestSkill(t, filepath.Join(root, "skills", "full-send"), "full-send",
		"Loop [full-stop](../full-stop/SKILL.md) and [shared](../shared-dir/SKILL.md).")
	writeTestSkill(t, filepath.Join(root, "skills", "council"), "council",
		"Use [shared](../shared-dir/SKILL.md).")
	// Mismatched folder name vs frontmatter name.
	writeTestSkill(t, filepath.Join(root, "skills", "shared-dir"), "shared-tool",
		"Base helper.")

	// Escaping link must never be read and must NOT fall back to a same-name sibling.
	escapedDir := writeTestSkill(t, filepath.Join(outside, "escape-me"), "escape-me", "Secret.")
	_ = writeTestSkill(t, filepath.Join(root, "skills", "escape-me"), "escape-me", "Decoy sibling.")
	_ = writeTestSkill(t, filepath.Join(root, "skills", "symlink-dep"), "symlink-dep", "Should be rejected.")
	symPath := filepath.Join(root, "skills", "sym-link")
	if err := os.Symlink(escapedDir, symPath); err != nil {
		t.Fatal(err)
	}

	// Add escaping link + symlink link + external ref onto phase-loop.
	relEsc, _ := filepath.Rel(seed, filepath.Join(escapedDir, "SKILL.md"))
	escBody := fmt.Sprintf("---\nname: phase-loop\ndescription: Skill phase-loop.\ndepends:\n  - ext/repo\n---\n\n"+
		"Read [full-stop](../full-stop/SKILL.md), [council](../council/SKILL.md), [esc](%s), [sym](../sym-link/SKILL.md).\n",
		filepath.ToSlash(relEsc))
	if err := os.WriteFile(filepath.Join(seed, "SKILL.md"), []byte(escBody), 0o644); err != nil {
		t.Fatal(err)
	}

	graph := ResolveRepoDeps(root, []string{seed}, nil)
	if graph.Capped {
		t.Fatal("unexpected Capped = true")
	}

	byName := make(map[string]ResolvedDep, len(graph.Resolved))
	for _, d := range graph.Resolved {
		byName[d.Name] = d
	}
	for _, want := range []string{"full-stop", "council", "full-send", "shared-tool"} {
		if _, ok := byName[want]; !ok {
			t.Errorf("resolved deps missing %q (got %+v)", want, graph.Resolved)
		}
	}
	if _, bad := byName["escape-me"]; bad {
		t.Errorf("escaped link unexpectedly fell back to sibling: %+v", byName["escape-me"])
	}
	if _, bad := byName["sym-link"]; bad {
		t.Errorf("symlink dep unexpectedly resolved: %+v", byName["sym-link"])
	}

	// Diamond dependency appears once with both requirers.
	shared := byName["shared-tool"]
	if !slices.Contains(shared.RequiredBy, "full-send") || !slices.Contains(shared.RequiredBy, "council") {
		t.Errorf("shared-tool RequiredBy = %v, want full-send and council", shared.RequiredBy)
	}

	// Mismatched folder name resolves to frontmatter name in DepsBySkill.
	if !slices.Contains(graph.DepsBySkill["council"], "shared-tool") {
		t.Errorf("DepsBySkill[council] = %v, want shared-tool", graph.DepsBySkill["council"])
	}

	var missingRaw []string
	for _, m := range graph.Missing {
		missingRaw = append(missingRaw, m.Raw)
	}
	if !slices.Contains(missingRaw, "ext/repo") {
		t.Errorf("Missing missing ext/repo: %+v", graph.Missing)
	}
	if !slices.Contains(missingRaw, filepath.ToSlash(relEsc)) {
		t.Errorf("Missing missing escaped link %q: %+v", relEsc, graph.Missing)
	}
	if !slices.Contains(missingRaw, "../sym-link/SKILL.md") {
		t.Errorf("Missing missing symlink link: %+v", graph.Missing)
	}
}

func TestResolveRepoDepsRespectsCap(t *testing.T) {
	root := t.TempDir()
	var links []string
	for i := 0; i < MaxResolvedDeps+5; i++ {
		name := fmt.Sprintf("dep-%02d", i)
		writeTestSkill(t, filepath.Join(root, name), name, "Helper.")
		links = append(links, fmt.Sprintf("[%s](../%s/SKILL.md)", name, name))
	}
	seed := writeTestSkill(t, filepath.Join(root, "root-skill"), "root-skill", strings.Join(links, " "))
	graph := ResolveRepoDeps(root, []string{seed}, nil)
	if !graph.Capped {
		t.Errorf("Capped = false, want true")
	}
	if len(graph.Resolved) != MaxResolvedDeps {
		t.Errorf("len(Resolved) = %d, want %d", len(graph.Resolved), MaxResolvedDeps)
	}
}

func TestResolveLocalSiblingDepsAndSafetyGuards(t *testing.T) {
	home := t.TempDir()
	pack := filepath.Join(home, "my-pack")
	seed := writeTestSkill(t, filepath.Join(pack, "main-skill"), "main-skill", "Read [sub](../sub-skill/SKILL.md).")
	writeTestSkill(t, filepath.Join(pack, "sub-skill"), "sub-skill", "Sub.")

	graph := ResolveLocalSiblingDeps(seed, pack, home)
	if len(graph.Resolved) != 1 || graph.Resolved[0].Name != "sub-skill" {
		t.Fatalf("ResolveLocalSiblingDeps = %+v, want [sub-skill]", graph.Resolved)
	}

	// Refuses to scan home directory directly.
	topSeed := writeTestSkill(t, filepath.Join(home, "top-skill"), "top-skill", "Read [other](../other-skill/SKILL.md).")
	writeTestSkill(t, filepath.Join(home, "other-skill"), "other-skill", "Other.")
	homeGraph := ResolveLocalSiblingDeps(topSeed, home, home)
	if len(homeGraph.Resolved) != 0 {
		t.Errorf("ResolveLocalSiblingDeps scanned home dir: %+v", homeGraph.Resolved)
	}

	// Refuses to scan filesystem root.
	rootGraph := ResolveLocalSiblingDeps(seed, string(filepath.Separator), home)
	if len(rootGraph.Resolved) != 0 {
		t.Errorf("ResolveLocalSiblingDeps scanned root dir: %+v", rootGraph.Resolved)
	}
}

func TestPresentSkillPathsCheckDepsAndDependents(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".agents", "skills")
	claudeDir := filepath.Join(home, ".claude", "skills")
	piDir := filepath.Join(home, ".pi", "agent", "skills")
	writeTestSkill(t, filepath.Join(codexDir, "shared-a"), "shared-a", "A.")
	writeTestSkill(t, filepath.Join(piDir, "pi-only"), "pi-only", "Pi.")
	targetB := writeTestSkill(t, filepath.Join(home, "dotfiles", "linked-b"), "linked-b", "B.")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetB, filepath.Join(claudeDir, "linked-b")); err != nil {
		t.Fatal(err)
	}

	all := agents.Known(home, func(string) string { return "" })
	var selected []agents.Agent
	for _, a := range all {
		if a.Command == "codex" || a.Command == "claude" {
			selected = append(selected, a)
		}
	}
	found := Scan([]string{codexDir, claudeDir, piDir})
	present := PresentSkillPaths(selected, found)

	statuses := CheckDeps("main", []string{"shared-a", "linked-b", "pi-only", "nope"}, present)
	wantPresent := map[string]bool{
		"shared-a": true,
		"linked-b": true,
		"pi-only":  false, // Unselected agent copy does not satisfy selected agents.
		"nope":     false,
	}
	for _, s := range statuses {
		if s.Present != wantPresent[s.Name] {
			t.Errorf("CheckDeps[%s].Present = %v, want %v", s.Name, s.Present, wantPresent[s.Name])
		}
	}

	depsMap := map[string][]string{
		"phase-loop": {"full-stop", "council"},
		"full-stop":  {"full-send"},
		"unrelated":  {"other"},
		"full-send":  {"full-send"},
	}
	if got := Dependents("full-stop", depsMap); !reflect.DeepEqual(got, []string{"phase-loop"}) {
		t.Errorf("Dependents(full-stop) = %v, want [phase-loop]", got)
	}
}

func TestParseDepsAliasesFolderLinksAndSiblingMentions(t *testing.T) {
	raw := []byte(`---
name: runner
description: Uses multiple dep styles.
requires:
  - git
  - node
dependencies:
  - pandas
depends:
  - alpha-one
---

See [gamma](../gamma-three) and [docs](../docs/) and [explicit](../beta-two/SKILL.md).
Ignore [file](../notes.md) and [bad](../bad.dir).
`)
	// DeclaredDepNames includes only explicit depends: and SKILL.md links (never tool lists or bare folder links).
	got := DeclaredDepNames("runner", raw)
	want := []string{"alpha-one", "beta-two"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("DeclaredDepNames = %v, want %v", got, want)
	}

	// AliasDepNames exposes candidate names so resolvers match only real siblings.
	aliasGot := AliasDepNames("runner", raw)
	wantAlias := []string{"git", "node", "pandas"}
	if !reflect.DeepEqual(aliasGot, wantAlias) {
		t.Errorf("AliasDepNames = %v, want %v", aliasGot, wantAlias)
	}

	// SiblingMentions: tstack-style backticks, args, bold/colon slash commands, and hyphenated prose slugs.
	body := []byte(`---
name: full-stop
description: Stop at PR gate.
---

Use ` + "`babysit-pr,`" + ` and ` + "`/babysit-pr 123`" + ` and ` + "`deploy-check <env>`" + ` and ` + "`/council:`" + `.
Run **/council** now or Run:/review-tool.
In prose, leaving-pr-comments handles feedback.
Do not match plain English word test or plan, or backticked single word ` + "`plan`" + ` / ` + "`test`" + ` / ` + "`docs`" + `.
Do not match shell ` + "`go test ./...`" + ` or filename full-send.md.
Do not match URL https://example.com/?q=url-skill or https://example.com/#frag-skill or https://github.com/o/r/tree/main/skills/file-pr.
Do not match link target [see](/link-only) or [guide](https://example.com/a_(b)/nested-only) or html href="/html-only".
Do not match self full-stop or ` + "`full-stop`" + `.

` + "```sh\n/modernize\nbabysit-other\n```" + `
`)
	siblings := []string{
		"full-stop", "babysit-pr", "deploy-check", "council", "review-tool", "leaving-pr-comments",
		"test", "plan", "docs", "full-send", "url-skill", "frag-skill", "file-pr", "link-only", "nested-only", "html-only",
		"modernize", "babysit-other",
	}
	mentions := SiblingMentions("full-stop", body, siblings)
	wantMentions := []string{"babysit-pr", "council", "deploy-check", "leaving-pr-comments", "review-tool"}
	if !reflect.DeepEqual(mentions, wantMentions) {
		t.Errorf("SiblingMentions = %v, want %v", mentions, wantMentions)
	}

	// ResolveSkillDeps keeps folder links and aliases only when matching real siblings.
	combo := []byte("---\nname: runner\ndescription: Combo.\nrequires: [git, real-alias]\ndepends: [explicit-dep]\n---\nSee [c](../council) and [d](../docs).\n")
	comboGot := ResolveSkillDeps("runner", combo, []string{"real-alias", "council"})
	comboWant := []string{"council", "explicit-dep", "real-alias"}
	if !reflect.DeepEqual(comboGot, comboWant) {
		t.Errorf("ResolveSkillDeps = %v, want %v", comboGot, comboWant)
	}
}

func TestResolveRepoDepsHandlesAliasesAndIgnoresNonSkillFolders(t *testing.T) {
	root := t.TempDir()
	seed := writeTestSkill(t, filepath.Join(root, "skills", "runner"), "runner",
		"See [docs](../docs) and [real](../real-folder/).")
	// Add requires: [git, real-alias] onto runner.
	md := "---\nname: runner\ndescription: Runner.\nrequires:\n  - git\n  - real-alias\n---\n\nSee [docs](../docs) and [real](../real-folder/).\n"
	if err := os.WriteFile(filepath.Join(seed, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-skill docs folder (no SKILL.md).
	if err := os.MkdirAll(filepath.Join(root, "skills", "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, filepath.Join(root, "skills", "real-folder"), "real-folder", "Folder linked.")
	writeTestSkill(t, filepath.Join(root, "skills", "real-alias"), "real-alias", "Alias linked.")

	graph := ResolveRepoDeps(root, []string{seed}, nil)
	if len(graph.Missing) != 0 {
		t.Errorf("unexpected Missing deps (git or docs leaked): %+v", graph.Missing)
	}
	names := make([]string, 0, len(graph.Resolved))
	for _, r := range graph.Resolved {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	want := []string{"real-alias", "real-folder"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("ResolveRepoDeps names = %v, want %v", names, want)
	}
}

func TestResolveRepoDepsDetectsTstackStyleMentions(t *testing.T) {
	root := t.TempDir()
	seed := writeTestSkill(t, filepath.Join(root, "skills", "full-stop"), "full-stop",
		"Once the PR is filed, use `babysit-pr`.")
	writeTestSkill(t, filepath.Join(root, "skills", "babysit-pr"), "babysit-pr",
		"Delegate replies to leaving-pr-comments.")
	writeTestSkill(t, filepath.Join(root, "skills", "leaving-pr-comments"), "leaving-pr-comments",
		"Write short comments.")
	writeTestSkill(t, filepath.Join(root, "skills", "unrelated"), "unrelated",
		"Nothing here.")

	graph := ResolveRepoDeps(root, []string{seed}, nil)
	if len(graph.Missing) != 0 {
		t.Errorf("unexpected Missing deps: %+v", graph.Missing)
	}
	names := make([]string, 0, len(graph.Resolved))
	for _, r := range graph.Resolved {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	want := []string{"babysit-pr", "leaving-pr-comments"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("ResolveRepoDeps names = %v, want %v", names, want)
	}
	if !slices.Equal(graph.DepsBySkill["full-stop"], []string{"babysit-pr"}) {
		t.Errorf("DepsBySkill[full-stop] = %v, want [babysit-pr]", graph.DepsBySkill["full-stop"])
	}
	if !slices.Equal(graph.DepsBySkill["babysit-pr"], []string{"leaving-pr-comments"}) {
		t.Errorf("DepsBySkill[babysit-pr] = %v, want [leaving-pr-comments]", graph.DepsBySkill["babysit-pr"])
	}
}

func TestSymlinkedSourceKeepsDeclaredDeps(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(t.TempDir(), "main-skill")
	writeTestSkill(t, real, "main-skill", "Main.")
	pack := filepath.Join(home, "pack")
	if err := os.MkdirAll(pack, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(pack, "main-skill")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if g := ResolveLocalSiblingDeps(link, pack, home); g.DepsBySkill != nil {
		t.Errorf("DepsBySkill = %v, want nil so callers keep declared names", g.DepsBySkill)
	}
}
