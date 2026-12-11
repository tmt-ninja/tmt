package run

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The clock runs tmt as a child: pin private provider homes and the host
// tmux guard first.
func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }
