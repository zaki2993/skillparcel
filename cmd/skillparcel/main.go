// Command skillparcel installs agent skills across AI coding agents.
package main

import (
	"os"

	"github.com/zaki2993/skillparcel/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
