package verifiedstop

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestMain enters the host tmux guard: these tests start processes
// (archtest TestTmuxGuardedPackages).
func TestMain(m *testing.M) { os.Exit(tmuxtest.RunGuarded(m)) }
