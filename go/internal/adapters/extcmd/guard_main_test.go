package extcmd

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, os.Getenv("TMT_GO_EXTCMD_TEST") != "")) }
