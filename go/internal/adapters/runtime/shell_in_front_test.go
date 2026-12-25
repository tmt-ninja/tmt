//go:build darwin || linux

package runtime

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestShellInFrontReadsWhoTakesTheText(t *testing.T) {
	type process struct {
		pid, parent int
		name        string
		argv        []string
	}
	for _, tc := range []struct {
		name  string
		front []process
		above []string // the arguments of process 1
		want  bool
	}{
		{"a shell", []process{{10, 1, "zsh", []string{"zsh"}}}, nil, true},
		{"a login shell", []process{{10, 1, "zsh", []string{"-zsh"}}}, nil, true},
		{"/bin/sh on macOS", []process{{10, 1, "bash", []string{"/bin/sh", "-i"}}}, nil, true},
		{"a shell below login", []process{{9, 1, "login", nil}, {10, 9, "zsh", []string{"-zsh"}}}, nil, true},
		{"a shell with start files of its own", []process{{10, 1, "bash", []string{"bash", "--rcfile", "/x", "-i"}}}, nil, true},
		{"a shell with a one-dash long option", []process{{10, 1, "bash", []string{"bash", "-norc"}}}, nil, true},
		{"a shell with an option", []process{{10, 1, "zsh", []string{"zsh", "-o", "vi"}}}, nil, true},
		{"a shell whose arguments cannot be read", []process{{10, 1, "zsh", nil}}, nil, true},
		{"the prompt of a shell runs a helper", []process{{10, 1, "zsh", []string{"-zsh"}}, {11, 10, "git", nil}}, []string{"tmux"}, true},
		{"an agent", []process{{10, 1, "claude", nil}}, []string{"-zsh"}, false},
		{"an agent below the launcher runs a shell tool", []process{{10, 1, "tmt", nil}, {11, 10, "claude", nil}, {12, 11, "bash", []string{"bash", "-c", "ls"}}}, nil, false},
		{"an agent gives a script to a shell", []process{{10, 1, "claude", nil}, {12, 10, "bash", []string{"bash"}}}, nil, false},
		{"an agent below a script", []process{{10, 1, "sh", []string{"sh", "/bin/claude"}}, {11, 10, "node", nil}}, nil, false},
		{"an agent below sh -c", []process{{10, 1, "sh", []string{"sh", "-c", "claude; exec zsh"}}, {11, 10, "node", nil}}, nil, false},
		{"an agent below zsh -ic", []process{{10, 1, "zsh", []string{"zsh", "-ic", "claude"}}, {11, 10, "node", nil}}, nil, false},
		{"an agent in (cd folder; agent)", []process{{10, 1, "zsh", []string{"-zsh"}}, {11, 10, "node", nil}}, []string{"-zsh"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			argv := map[int][]string{1: tc.above}
			var front []sys.ForegroundProcess
			for _, one := range tc.front {
				argv[one.pid] = one.argv
				front = append(front, sys.ForegroundProcess{PID: one.pid, Parent: one.parent, Name: one.name, Leader: one.pid == tc.front[0].pid})
			}
			got := shellInFront(front, func(pid int) ([]string, sys.ArgsStatus) {
				if argv[pid] == nil {
					return nil, sys.ArgsDenied
				}
				return argv[pid], sys.ArgsRead
			})
			if got != tc.want {
				t.Fatalf("shell in front = %v", got)
			}
		})
	}
}
