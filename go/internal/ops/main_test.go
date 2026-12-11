package ops

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// Ops runs tmt as a child: its tests pin private provider homes and the host
// tmux guard first.
// TestMain keeps every test off the tmux server this process runs in:
// with no TMUX, copying and pane effects never reach the host server.
func TestMain(m *testing.M) {
	os.Unsetenv("TMUX")
	os.Unsetenv("TMUX_PANE")
	os.Exit(clitest.RunGuarded(m, false))
}
