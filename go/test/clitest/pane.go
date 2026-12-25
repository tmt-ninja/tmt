package clitest

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// HostGuardEnv, HostPaneReport and CheckHostPane are tmuxtest's guard of a
// terminal host for a driver's tests, which import only this package.
func HostGuardEnv() []string { return tmuxtest.GuardEnv() }

func HostPaneReport(path string) string { return tmuxtest.PaneReport(path) }

func CheckHostPane(path string) error { return tmuxtest.CheckPane(path, "") }

// StartHostTmux gives cross-host driver tests a private default server and
// refuses calls outside the test namespace, including from the other host.
func StartHostTmux(t *testing.T, bin string) *tmuxtest.Server {
	t.Helper()
	tmuxtest.TraceWrapper(t, bin)
	return tmuxtest.StartDefault(t)
}
