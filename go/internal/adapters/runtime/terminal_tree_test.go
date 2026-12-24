package runtime

import (
	"errors"
	"reflect"
	"testing"
)

func TestTerminalTreeKeepsToOneTerminal(t *testing.T) {
	const rows = `  10     1    10    0 ??       /opt/tmt
  11    10    10    0 ??       /bin/ps
  20    10    20   21 ttys004  -zsh
  21    20    21   21 ttys004  /usr/bin/vim
  22    21    21   21 ttys004  /bin/sh
  23    22    23   21 ttys004  /bin/sleep
  24    20    20   21 ttys004  /usr/bin/helper
  25    20    25    0 ??       /opt/daemon
  27    25    25    0 ??       /opt/worker
  30     1    30   21 ttys004  /bin/stranger
`
	tree, err := terminalTree(rows, 10)
	if err != nil {
		t.Fatal(err)
	}
	var pids []int
	for _, process := range tree {
		pids = append(pids, process.PID)
	}
	if want := []int{20, 21, 24, 25, 22, 23}; !reflect.DeepEqual(pids, want) || tree[0].Name != "zsh" {
		t.Fatalf("tree = %v, first %q", pids, tree[0].Name)
	}
	// What vim started belongs to vim. A shell with any child is not idle, also
	// when the child left the terminal.
	if names := JobNames(tree); !reflect.DeepEqual(names, []string{"vim", "helper", "daemon"}) || !tree[3].Left || tree[2].Left {
		t.Fatalf("jobs = %v in %+v", names, tree)
	}
	for foreground, want := range map[string][]string{"20": nil, "77": {"another program"}} {
		alone, err := terminalTree("  10     1    10    0 ??       /opt/tmt\n  20    10    20   "+foreground+" ttys004  -zsh\n", 10)
		if names := JobNames(alone); err != nil || !reflect.DeepEqual(names, want) {
			t.Fatalf("a shell alone, foreground %s: %v, %v", foreground, names, err)
		}
	}
	if tree, err := terminalTree(rows, 99); err != nil || tree != nil {
		t.Fatalf("no child: %v, %v", tree, err)
	}
	if _, err := terminalTree(rows+"  28    10    28   28 ttys005  /bin/second\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("two terminals: %v", err)
	}
	if _, err := terminalTree("broken\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("broken rows: %v", err)
	}
}
