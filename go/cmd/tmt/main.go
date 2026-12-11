// Command tmt is the tmt executable (#6938). The shipped build is
// `-tags nativecompat`; the default (isolated) build is the dev-only tmt-go,
// which keeps its own names and data root and is never shipped.
package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/cli"
)

func main() {
	os.Exit(cli.ProcessMain(os.Args[1:], os.Stdout, os.Stderr))
}
