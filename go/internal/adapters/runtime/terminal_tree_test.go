package runtime

import (
	"errors"
	"reflect"
	"testing"
)

func TestTerminalTreeKeepsToOneTerminal(t *testing.T) {
	const rows = `  10     1    10 ??       /opt/tmt
  11    10    10 ??       /bin/ps
  20    10    20 ttys004  -zsh
  21    20    21 ttys004  /usr/bin/vim
  22    21    21 ttys004  /bin/sh
  23    22    23 ttys004  /bin/sleep
  24    20    20 ttys004  /usr/bin/helper
  25    20    25 ??       /opt/daemon
  26    20    26 ttys009  /bin/elsewhere
  30     1    30 ttys004  /bin/stranger
`
	tree, err := terminalTree(rows, 10)
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, process := range tree {
		pids = append(pids, process.PID)
	}
	if want := []int{20, 21, 24, 22, 23}; !reflect.DeepEqual(pids, want) || tree[0].Name != "zsh" {
		t.Fatalf("tree = %v, first %q", pids, tree[0].Name)
	}
	// What vim started belongs to vim; a helper in the shell's own group is
	// no job.
	if names := JobNames(tree); !reflect.DeepEqual(names, []string{"vim"}) {
		t.Fatalf("jobs = %v", names)
	}
	if tree, err := terminalTree(rows, 99); err != nil || tree != nil {
		t.Fatalf("no child: %v, %v", tree, err)
	}
	if _, err := terminalTree(rows+"  27    10    27 ttys005  /bin/second\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("two terminals: %v", err)
	}
	if _, err := terminalTree("broken\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("broken rows: %v", err)
	}
}
