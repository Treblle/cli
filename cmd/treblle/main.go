// Command treblle is the Treblle Platform CLI.
package main

import (
	"os"

	"github.com/Treblle/cli/internal/cli"
)

// version is overridden at build time via -ldflags.
var version = "dev"

func main() {
	os.Exit(cli.Execute(version))
}
