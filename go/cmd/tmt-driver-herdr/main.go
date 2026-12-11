// tmt-driver-herdr is the standalone companion executable.
package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/herdr"
)

// Version is the companion's version, independent of the CLI archive's version.
var Version = "0.1.0-alpha.0"

func main() {
	os.Exit(herdr.Serve(os.Args[1:], os.Stdin, os.Stdout, Version))
}
