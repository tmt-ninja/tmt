// tmt-driver-herdr is the standalone companion executable.
package main

import (
	_ "embed"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/herdr"
)

// Both the companion and the standalone driver embed the driver release version.
//
//go:embed VERSION
var versionFile string

func main() {
	os.Exit(herdr.Serve(os.Args[1:], os.Stdin, os.Stdout, strings.TrimSuffix(versionFile, "\n")))
}
