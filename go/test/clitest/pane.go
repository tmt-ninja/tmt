package clitest

import "github.com/tmt-ninja/tmt/go/test/tmuxtest"

// HostGuardEnv, HostPaneReport and CheckHostPane are tmuxtest's guard of a
// terminal host for a driver's tests, which import only this package.
func HostGuardEnv() []string { return tmuxtest.GuardEnv() }

func HostPaneReport(path string) string { return tmuxtest.PaneReport(path) }

func CheckHostPane(path string) error { return tmuxtest.CheckPane(path, "") }
