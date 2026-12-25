package core

import (
	"slices"
	"strings"
)

// ShellCommand reports that a program name is that of an interactive shell. A
// login shell has a dash before its name.
func ShellCommand(command string) bool {
	return slices.Contains([]string{"sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "nu", "ash", "csh", "mksh"}, strings.TrimPrefix(command, "-"))
}
