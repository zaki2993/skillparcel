// Package cli parses commands and writes their output.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

// Version is the release version. Release builds set it with
// -ldflags "-X github.com/zaki2993/skillparcel/internal/cli.Version=v1.2.3".
var Version = "dev"

const helpText = `Skillparcel installs agent skills across your AI coding agents.

Usage:
  skillparcel            Choose your agents on first use, then open the menu.
  skillparcel <command>
  skillparcel [flags]

Commands:
  agents           Choose your agents, or show them without a terminal.
  add              Browse the reviewed skills by category.
  add <task words> Search the reviewed skills by task.
  add <folder>     Install a skill from a local folder for your agents.
  add <owner/repo> Install skills from a public GitHub repository.
  import           Share skills from your agents' folders with your other agents.
  list             Show your skills and what each agent can use.
  remove [name]    Remove skills and the unchanged copies Skillparcel made.
  sync             Repair absent copies of your saved skills.

Flags:
  -h, --help       Show this help.
  --version        Print the version.
`

// Run executes the command in args and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("skillparcel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	version := fs.Bool("version", false, "")

	if err := fs.Parse(args); err != nil {
		// flag returns ErrHelp for -h, -help, and --help because none is defined.
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, helpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	// --version wins over a command, as --help does.
	if *version {
		fmt.Fprintf(stdout, "skillparcel %s\n", Version)
		return 0
	}
	if fs.NArg() > 0 {
		switch cmd := fs.Arg(0); cmd {
		case "agents":
			return runAgents(fs.Args()[1:], stdout, stderr)
		case "add":
			return runAdd(fs.Args()[1:], stdout, stderr)
		case "import":
			return runImport(fs.Args()[1:], stdout, stderr)
		case "list":
			return runList(fs.Args()[1:], stdout, stderr)
		case "remove":
			return runRemove(fs.Args()[1:], stdout, stderr)
		case "sync":
			return runSync(fs.Args()[1:], stdout, stderr)
		default:
			return usageError(stderr, fmt.Sprintf("unknown command %q", cmd))
		}
	}

	if !interactive() {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	return runMenu(stdout, stderr)
}

// runMenu guides the user through the first use, then shows the main menu
// until the user quits.
func runMenu(stdout, stderr io.Writer) int {
	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	failed := false
	if !s.chosen() {
		fmt.Fprintln(stdout, "Welcome to Skillparcel. It installs reviewed skills for your AI coding agents.")
		fmt.Fprintln(stdout, "Setup has 3 steps: choose your agents, choose what you build, and pick skills.")
		fmt.Fprintln(stdout)
		s.setup = true
		saved, code := s.changeAgents(stdout, stderr)
		if !saved || code != 0 {
			return code
		}
		fmt.Fprintln(stdout)
		// If step 3 fails, it prints the error. Show the menu anyway, so
		// that the user can try again.
		failed = s.browse(stdout, stderr) != 0
		s.setup = false
		fmt.Fprintln(stdout, "\nSetup is complete. Use the menu to add more skills or to manage them.")
	}
	for {
		fmt.Fprintln(stdout)
		choice, ok, err := mainMenu(s.names(s.config.Agents))
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the menu: %v\n", err)
			return 1
		}
		if !ok || choice == menuQuit {
			if failed {
				return 1
			}
			return 0
		}
		code := 0
		switch choice {
		case menuBrowse:
			code = s.browse(stdout, stderr)
		case menuSearch:
			code = s.askSearch(stdout, stderr)
		case menuList:
			code = runList(nil, stdout, stderr)
		case menuRemove:
			code = runRemove(nil, stdout, stderr)
		case menuSync:
			code = runSync(nil, stdout, stderr)
		case menuImport:
			code = runImport(nil, stdout, stderr)
		case menuAgents:
			_, code = s.changeAgents(stdout, stderr)
		}
		// The action printed its error. Return to the menu, so that the
		// user can try something else.
		if code != 0 {
			failed = true
		}
	}
}

func usageError(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "skillparcel: %s\nRun 'skillparcel --help' for usage.\n", msg)
	return 2
}
