//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrShellInFront says that nothing was typed: a shell has the keyboard of the
// terminal, and it would run the text as commands.
var ErrShellInFront = errors.New("a shell is in front in that terminal")

// ErrFrontUnknown says that nothing was typed, as TMT could not see what has the
// keyboard of the terminal.
var ErrFrontUnknown = errors.New("could not see what is in front in that terminal")

// RefuseShell is the last check before TMT types into the terminal that pid runs
// on. It sees only this computer: behind ssh, a container or another terminal
// program a shell stays unseen.
func RefuseShell(ctx context.Context, pid uint64) error {
	// Between two programs a terminal has no foreground group for a moment.
	for try := 0; ; try++ {
		if pid <= 1<<31-1 {
			if front, ok := sys.ForegroundProcesses(int(pid), agentLeads); ok {
				if shellInFront(front, sys.ProcessArgv) {
					return ErrShellInFront
				}
				return ctx.Err()
			}
		}
		if try == 9 {
			return ErrFrontUnknown
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// CallerAtPrompt reports that this very program was started at the prompt of a
// shell on the terminal of pid, so that shell is in front again once it ends.
func CallerAtPrompt(pid uint64) bool {
	if pid > 1<<31-1 {
		return false
	}
	front, ok := sys.ForegroundProcesses(int(pid), nil)
	if !ok || len(front) != 1 || front[0].PID != os.Getpid() {
		return false
	}
	words, status := sys.ProcessArgv(front[0].Parent)
	return status == sys.ArgsRead && len(words) != 0 && core.ShellCommand(filepath.Base(words[0])) && interactiveShell(words)
}

// agentLeads: this process leads the group in front and is no shell. A shell in
// its group is one of its tools.
func agentLeads(one sys.ForegroundProcess) bool {
	return one.Leader && one.Name != "login" && !core.ShellCommand(one.Name)
}

// shellInFront tells a shell that takes commands from the terminal from one that
// runs a script, and from an agent below such a script.
func shellInFront(front []sys.ForegroundProcess, argv func(int) ([]string, sys.ArgsStatus)) bool {
	takesCommands := func(pid int) ([]string, bool) {
		words, status := argv(pid)
		return words, status != sys.ArgsRead || interactiveShell(words)
	}
	var shell *sys.ForegroundProcess
	program := false
	for i, one := range front {
		switch {
		case agentLeads(one):
			return false
		case one.Name == "login": // It waits below the shell that it started.
		case !core.ShellCommand(one.Name):
			program = true
		case shell == nil || one.Leader:
			shell = &front[i]
		}
	}
	if shell == nil {
		return false
	}
	words, commands := takesCommands(shell.PID)
	if !commands || !program {
		return commands
	}
	// A program in the group of a shell: a helper of its prompt, unless this
	// shell is a copy that another one made for "(cd folder; agent)".
	if parent, status := argv(shell.Parent); status == sys.ArgsRead && slices.Equal(parent, words) {
		return false
	}
	return true
}

// interactiveShell reads the arguments of a shell: with a script or -c it takes
// no commands from the terminal.
func interactiveShell(words []string) bool {
	if len(words) == 0 {
		return true
	}
	for i := 1; i < len(words); i++ {
		word := words[i]
		if slices.Contains([]string{"-login", "-norc", "-noprofile", "-noediting", "-posix", "-rcfile", "-init-file"}, word) {
			word = "-" + word // bash takes its long options with one dash too.
		}
		switch {
		case word == "--command" || word == "--commands" || strings.HasPrefix(word, "--command="):
			return false
		case word == "--rcfile" || word == "--init-file" || word == "--init-command" || word == "--config" || word == "--env-config" || word == "--execute":
			i++
		case word == "--" || word == "-":
			return i+1 == len(words)
		case strings.HasPrefix(word, "--"):
		case strings.HasPrefix(word, "-") || strings.HasPrefix(word, "+"):
			switch {
			case strings.Contains(word, "c"):
				return false
			case strings.Contains(word, "s") || strings.Contains(word, "i"):
				return true
			case strings.HasSuffix(word, "o") || strings.HasSuffix(word, "O") || word == "-C" || word == "-e" && words[0] == "nu":
				i++
			}
		default:
			return false // A script.
		}
	}
	return true
}
