//go:build darwin || linux

package runtime

import (
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Beside shells nothing may run in the terminal or below its first process.
func TestOtherInTerminal(t *testing.T) {
	const pane = "  100     1 ttys001  Ss+  -zsh\n"
	const others = "    1     0 ??       Ss   /sbin/launchd\n  200     1 ttys002  Ss+  -zsh\n  201   200 ttys002  S+   claude\n"
	const failed = "error"
	for name, test := range map[string]struct{ table, want string }{
		"a shell and nothing else":           {others + pane, ""},
		"a shell by its path":                {others + "  100     1 pts/1    Ss+  /bin/my shells/bash\n", ""},
		"a shell in a shell":                 {others + "  100     1 pts/1    Ss   sh\n  101   100 pts/1    S+   sh\n", ""},
		"an agent below it":                  {others + pane + "  101   100 ttys001  S+   claude\n", "claude (process 101)"},
		"an agent in a shell in a shell":     {others + pane + "  101   100 ttys001  S    bash\n  102   101 ttys001  S+   /opt/bin/codex\n", "codex (process 102)"},
		"a suspended agent below it":         {others + pane + "  101   100 ttys001  T    claude\n", "claude (process 101)"},
		"an agent that lost its launcher":    {others + pane + "  101     1 ttys001  S    claude\n", "claude (process 101)"},
		"a child without a terminal":         {others + pane + "  101   100 ??       S    node\n", "node (process 101)"},
		"a child that has ended":             {others + pane + "  101   100 ttys001  Z+   <defunct>\n", ""},
		"the agent is the pane's program":    {others + "  100     1 ttys001  Ss+  claude\n", "claude (process 100)"},
		"a shell without a terminal, Darwin": {others + "  100     1 ??       Ss   -zsh\n", failed},
		"a shell without a terminal, Linux":  {others + "  100     1 ?        Ss   zsh\n", failed},
		"the shell is gone":                  {others, failed},
		"nothing was read":                   {"", failed},
	} {
		t.Run(name, func(t *testing.T) {
			observer := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{Stdout: []byte(test.table)} })}
			other, err := observer.OtherInTerminal(t.Context(), 100, func(command string) bool {
				return slices.Contains([]string{"-zsh", "zsh", "bash", "sh"}, command)
			})
			if err != nil {
				other = failed
			}
			if other != test.want {
				t.Errorf("found %q, want %q", other, test.want)
			}
		})
	}
	broken := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{ExitCode: 1, Stdout: []byte(pane)} })}
	if other, err := broken.OtherInTerminal(t.Context(), 100, func(string) bool { return true }); err == nil {
		t.Errorf("a table that ps did not finish answered %q", other)
	}
}

// Only login hands its pane to the one program that it started.
func TestLoginShell(t *testing.T) {
	const others = "    1     0 /sbin/launchd\n  200     1 -zsh\n  201   200 zsh\n"
	for name, test := range map[string]struct {
		table string
		want  int
	}{
		"login and its shell":        {others + "  100     1 /usr/bin/login\n  101   100 -zsh\n", 101},
		"a job below that shell":     {others + "  100     1 login\n  101   100 -zsh\n  102   101 vim\n", 101},
		"a shell that somebody left": {others + "  100     1 -zsh\n  101   100 zsh\n", 0},
		"login before its shell":     {others + "  100     1 /usr/bin/login\n", 0},
		"login with two programs":    {others + "  100     1 /usr/bin/login\n  101   100 -zsh\n  102   100 sh\n", 0},
		"the pane is gone":           {others, 0},
	} {
		t.Run(name, func(t *testing.T) {
			observer := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{Stdout: []byte(test.table)} })}
			if shell, err := observer.LoginShell(t.Context(), 100); err != nil || shell != test.want {
				t.Errorf("shell = %d, %v; want %d", shell, err, test.want)
			}
		})
	}
	broken := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{ExitCode: 1} })}
	if shell, err := broken.LoginShell(t.Context(), 100); err == nil {
		t.Errorf("a table that ps did not finish answered %d", shell)
	}
}
