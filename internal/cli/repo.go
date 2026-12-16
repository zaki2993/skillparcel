package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

// addRepo installs skills from a public GitHub repository. It resolves the
// repository to one commit and reads that commit's archive once, so the
// user approves and gets the same files.
func (s *session) addRepo(stdout, stderr io.Writer, statePath string, repo github.Repo) int {
	// Catch a signal, so that the temporary folder is removed. The terminal
	// prompts read Ctrl+C as a key.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	canceled := func() int {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}
	fmt.Fprintf(stdout, "Reading %s from GitHub...\n", repo)
	sha, err := github.Resolve(ctx, repo)
	if ctx.Err() != nil {
		return canceled()
	}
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
	root := filepath.Join(tmp, repo.Name)
	err = github.Download(ctx, repo, sha, root)
	if ctx.Err() != nil {
		return canceled()
	}
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read %s: %v. Nothing was installed.\n", repo, err)
		return 1
	}
	// A skill at the top of the repository needs a folder with its own name.
	if name := skills.Name(root); name != "" && name != repo.Name {
		if err := os.Rename(root, filepath.Join(tmp, name)); err == nil {
			root = filepath.Join(tmp, name)
		}
	}

	found := skills.Find(root)
	// The prompts handle Ctrl+C themselves, and an install must not stop
	// halfway, so stop catching signals here.
	if ctx.Err() != nil {
		return canceled()
	}
	stop()

	var list []*skills.Skill
	var labels, wheres, skipped []string
	for _, f := range found {
		where := f.Path
		if where == "." {
			where = "(top folder)"
		}
		if f.Err != nil {
			reason, _, _ := strings.Cut(f.Err.Error(), "\n")
			skipped = append(skipped, where+": "+reason)
			continue
		}
		// The source stays the same across commits, so a later install of
		// the same version updates its record.
		// GitHub names ignore case, so the source does too.
		f.Skill.Source = strings.ToLower(repo.URL())
		if f.Path != "." {
			parts := strings.Split(f.Path, "/")
			for i, p := range parts {
				parts[i] = url.PathEscape(p)
			}
			f.Skill.Source += "/tree/HEAD/" + strings.Join(parts, "/")
		}
		f.Skill.Revision = sha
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
