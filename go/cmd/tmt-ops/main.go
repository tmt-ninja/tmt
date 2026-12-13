// Command tmt-ops is the Go port of the tmt-ops extension (`tmt ops`).
// It ships with the release only once the port is complete; until then the
// Rust tmt-ops is the product.
package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/ops/run"
)

func main() {
	os.Exit(run.Main(os.Args, ops.Streams{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
}
