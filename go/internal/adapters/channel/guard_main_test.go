package channel

import (
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) {
	reexec := os.Getenv("TMT_GO_CODEX_FIXTURE_LAUNCHER") != "" ||
		os.Getenv("TMT_GO_CODEX_TEST_MODE") != "" ||
		slices.Contains(os.Args, "__channel-server")
	os.Exit(clitest.RunGuarded(m, reexec))
}
