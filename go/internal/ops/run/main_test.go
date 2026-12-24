package run

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The clock runs tmt as a child: pin private provider homes and the host
// tmux guard first.
func TestMain(m *testing.M) {
	if os.Getenv(boardProcess) != "" {
		os.Exit(Main(os.Args, ops.Streams{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
	}
	os.Exit(clitest.RunGuarded(m, false))
}
