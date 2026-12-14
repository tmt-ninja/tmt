// Command tmt-ops runs the independent Ops extension and terminal board.
package main

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/ops/run"
)

func main() {
	os.Exit(run.Main(os.Args, ops.Streams{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
}
