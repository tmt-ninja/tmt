package ops

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// Ops runs tmt as a child: its tests pin private provider homes and the host
// tmux guard first.
func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }
