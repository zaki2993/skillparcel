package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

// addRepo installs skills from a public GitHub repository. It resolves the
// repository to one commit and reads that commit's archive once, so the
// user approves and gets the same files.
func (s *session) addRepo(stdout, stderr io.Writer, statePath string, repo github.Repo) int {
	ctx := context.Background()
	fmt.Fprintf(stdout, "Reading %s from GitHub...\n", repo)
	sha, err := github.Resolve(ctx, repo)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read %s: %v. Nothing was installed.\n", repo, err)
		return 1
	}
	tmp, err := os.MkdirTemp("", "skillparcel-")
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot make a temporary folder: %v. Nothing was installed.\n", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	// A skill at the top of the repository takes the repository's name as
	// its folder name.
	root := filepath.Join(tmp, repo.Name)
	if err := github.Download(ctx, repo, sha, root); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read %s: %v. Nothing was installed.\n", repo, err)
		return 1
	}

	var list []*skills.Skill
	var labels, wheres, skipped []string
	for _, f := range skills.Find(root) {
		where := f.Path
		if where == "." {
			where = "(top folder)"
		}
		if f.Err != nil {
			reason, _, _ := strings.Cut(f.Err.Error(), "\n")
			skipped = append(skipped, where+": "+reason)
			continue
		}
		f.Skill.Source = repo.URL() + "/tree/" + sha
		if f.Path != "." {
			f.Skill.Source += "/" + f.Path
		}
		list = append(list, f.Skill)
		wheres = append(wheres, where)
		labels = append(labels, fmt.Sprintf("%s  %s", clean(f.Skill.Name), clean(where)))
	}

	fmt.Fprintf(stdout, "Repository:  %s\nCommit:      %s\n\n", repo.URL(), sha)
	switch {
	case len(list) == 0 && len(skipped) == 0:
		fmt.Fprintf(stdout, "Found no SKILL.md file in %s. Nothing was installed.\n", repo)
		return 1
	case len(list) == 0:
		fmt.Fprintln(stdout, "Found no valid skills in the repository.")
	default:
		fmt.Fprintln(stdout, "Skills in the repository:")
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		for i, skill := range list {
			fmt.Fprintf(tw, "  %s\t%s\n", clean(skill.Name), clean(wheres[i]))
		}
		tw.Flush()
		fmt.Fprint(stdout, buf.String())
	}
	if len(skipped) > 0 {
		fmt.Fprintln(stdout, "\nNot valid skills:")
		for _, line := range skipped {
			fmt.Fprintf(stdout, "  %s\n", clean(line))
		}
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "Nothing was installed.")
		return 1
	}

	picked, code := pickSkills(stdout, stderr, "Choose the skills to install", "Install", list, labels)
	if picked == nil {
		return code
	}
	return s.installAll(stdout, stderr, statePath, picked, "Skillparcel installs the files shown above, from commit "+sha[:12]+".", "Install")
}
