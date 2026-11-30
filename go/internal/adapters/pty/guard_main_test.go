package pty

import (
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) {
	reexec := os.Getenv("TMT_TEST_MEMBER_START_BINARY") != "" && slices.Contains(os.Args, "__pty-serve")
	os.Exit(clitest.RunGuarded(m, reexec))
}
