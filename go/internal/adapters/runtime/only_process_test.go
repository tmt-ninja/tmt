//go:build darwin || linux

package runtime

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A shell is alone only when no process below it and none on its terminal runs.
func TestOnlyProcess(t *testing.T) {
	const pane = "  100     1 ttys001  Ss+  -zsh\n"
	const others = "    1     0 ??       Ss   /sbin/launchd\n  200     1 ttys002  Ss+  -zsh\n  201   200 ttys002  S+   claude\n"
	for name, test := range map[string]struct {
		table string
		want  bool
	}{
		"a shell and nothing else":           {others + pane, true},
		"a shell by its path":                {others + "  100     1 pts/1    Ss+  /bin/my shells/bash\n", true},
		"an agent below it":                  {others + pane + "  101   100 ttys001  S+   claude\n", false},
		"a suspended agent below it":         {others + pane + "  101   100 ttys001  T    claude\n", false},
		"an agent that lost its launcher":    {others + pane + "  101     1 ttys001  S    claude\n", false},
		"a child without a terminal":         {others + pane + "  101   100 ??       S    node\n", false},
		"a child that has ended":             {others + pane + "  101   100 ttys001  Z+   <defunct>\n", true},
		"the agent is the pane's program":    {others + "  100     1 ttys001  Ss+  claude\n", false},
		"a shell without a terminal, Darwin": {others + "  100     1 ??       Ss   -zsh\n", false},
		"a shell without a terminal, Linux":  {others + "  100     1 ?        Ss   zsh\n", false},
		"the shell is gone":                  {others, false},
		"nothing was read":                   {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			observer := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{Stdout: []byte(test.table)} })}
			only, err := observer.OnlyProcess(t.Context(), 100, func(command string) bool { return command == "-zsh" || command == "zsh" || command == "bash" })
			if err != nil || only != test.want {
				t.Errorf("only = %t, %v; want %t", only, err, test.want)
			}
		})
	}
	failed := Observer{Process: ancestryRunner(func(ports.ProcessSpec) ports.Bounded { return ports.Bounded{ExitCode: 1, Stdout: []byte(pane)} })}
	if only, err := failed.OnlyProcess(t.Context(), 100, func(string) bool { return true }); err == nil || only {
		t.Errorf("a table that ps did not finish: only = %t, %v", only, err)
	}
}
