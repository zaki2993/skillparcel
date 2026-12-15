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
  skillparcel [flags]

Flags:
  -h, --help     Show this help.
  --version      Print the version.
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
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("unknown command %q", fs.Arg(0)))
	}

	if *version {
		fmt.Fprintf(stdout, "skillparcel %s\n", Version)
	} else {
		fmt.Fprint(stdout, helpText)
	}
	return 0
}

func usageError(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "skillparcel: %s\nRun 'skillparcel --help' for usage.\n", msg)
	return 2
}
