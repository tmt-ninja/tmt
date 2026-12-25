package runtime

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/test/clitest"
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
	tree, err := treeUnder(rows, 10)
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
		alone, err := treeUnder("  10     1    10    0 ??       /opt/tmt\n  20    10    20   "+foreground+" ttys004  -zsh\n", 10)
		if names := JobNames(alone); err != nil || !reflect.DeepEqual(names, want) {
			t.Fatalf("a shell alone, foreground %s: %v, %v", foreground, names, err)
		}
	}
	if tree, err := treeUnder(rows, 99); err != nil || tree != nil {
		t.Fatalf("no child: %v, %v", tree, err)
	}
	if _, err := treeUnder(rows+"  28    10    28   28 ttys005  /bin/second\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("two terminals: %v", err)
	}
	if _, err := treeUnder("broken\n", 10); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("broken rows: %v", err)
	}
}

func TestWithoutPrograms(t *testing.T) {
	// The agent 22 and its launcher 21 are one job of the shell 20.
	const rows = `  10     1    10    0 ??       /opt/tmt
  20    10    20   21 ttys004  -zsh
  21    20    21   21 ttys004  /opt/tmt
  22    21    21   21 ttys004  /opt/claude
`
	for more, want := range map[string][]string{"": nil, "  30    20    30   21 ttys004  /usr/bin/make\n": {"make"}} {
		tree, err := treeUnder(rows+more, 10)
		if err != nil {
			t.Fatal(err)
		}
		before := slices.Clone(tree)
		left := WithoutPrograms(tree, 22, 99)
		if names := JobNames(left); !slices.Equal(names, want) || left[0].PID != 20 || !reflect.DeepEqual(tree, before) {
			t.Fatalf("beside the agent: %v in %+v", names, left)
		}
	}
}

func treeUnder(snapshot string, supervisor int) ([]TerminalProcess, error) {
	processes, err := readProcessTable(snapshot)
	if err != nil {
		return nil, err
	}
	head, err := processes.onTerminalOf(supervisor)
	if err != nil || head == nil {
		return nil, err
	}
	return processes.tree(*head)
}

func TestProgramTreeOfAKnownHead(t *testing.T) {
	shell := exec.Command("/bin/sh", "-c", "/bin/sleep 60 & echo ready; wait")
	home := t.TempDir()
	shell.Env = []string{"HOME=" + home, "PATH=" + clitest.ToolPath, "XDG_CONFIG_HOME=" + home + "/config", "TMT_HOME=" + home + "/tmt", "TMT_GO_HOME=" + home + "/go"}
	out, err := shell.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(shell); err != nil {
		t.Fatal(err)
	}
	observer := Observer{Process: process.Runner{}}
	observed, err := observer.Observe(t.Context(), shell.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("%q, %v", line, err)
	}
	tree, err := observer.ProgramTree(t.Context(), observed.Incarnation)
	if len(tree) == 2 {
		// Only this test's own child gets the signal.
		t.Cleanup(func() {
			if child, err := os.FindProcess(tree[1].PID); err == nil {
				_ = child.Kill()
			}
			_ = shell.Wait()
		})
	} else {
		t.Cleanup(func() { _ = shell.Process.Kill(); _ = shell.Wait() })
		t.Fatalf("tree %+v, %v", tree, err)
	}
	seen := SeenPrograms(tree)
	if names := JobNames(tree); err != nil || !slices.Equal(names, []string{"sleep"}) || !slices.Equal(seen, []string{observed.Incarnation.Seen(), tree[1].Seen()}) {
		t.Fatalf("names %q, seen %q, %v", names, seen, err)
	}
	if NewSince(seen, append([]string{"1 gone"}, seen...)) || !NewSince(seen, seen[:1]) {
		t.Fatal("only a program that was not seen is new")
	}
	if _, err := observer.ProgramTree(t.Context(), Incarnation{PID: shell.Process.Pid, Start: "an earlier one"}); !errors.Is(err, ErrTerminalProcesses) {
		t.Fatalf("another process with the head's number: %v", err)
	}
}
