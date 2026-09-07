// Command treblle is the Treblle Platform CLI.
package main

import (
	"os"
	"runtime/debug"

	"github.com/Treblle/cli/internal/cli"
)

// version is set at build time via -ldflags by the Makefile and by releases.
// It stays empty for `go install`, which applies no ldflags; buildVersion falls
// back to the module version the toolchain records instead.
var version string

func main() {
	os.Exit(cli.Execute(buildVersion()))
}

// buildVersion reports the most specific version available: an explicit
// -ldflags value first, then the module version stamped into the binary by
// `go install`, then a placeholder for a plain `go build` from a checkout.
func buildVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}
