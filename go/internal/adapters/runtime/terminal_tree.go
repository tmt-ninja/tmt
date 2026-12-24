package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

// TerminalProcess is one process on a built-in terminal.
type TerminalProcess struct {
	Incarnation
	Name string
	// Job: the program at the head of the tree started it, in the foreground,
	// the background or paused.
	Job bool
	// Left: it runs on another terminal or on none.
	Left bool
	// group and foreground are its process group and the terminal's.
	group, foreground int
}

// ErrTerminalProcesses: the processes of a terminal could not be told apart.
var ErrTerminalProcesses = errors.New("the terminal's processes could not be read")

// TerminalTree reads what runs on the terminal of a built-in supervisor: its
// one child with a controlling terminal first, then that child's descendants
// on the same terminal. Of those that left the terminal it lists only the head's
// own children, for a shell with any child is not idle. An empty tree means that
// nothing runs there.
func (o Observer) TerminalTree(ctx context.Context, supervisor int) ([]TerminalProcess, error) {
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,pgid=,tpgid=,tty=,comm=")
	if err != nil {
		return nil, err
	}
	if got.ExitCode != 0 {
		return nil, ErrTerminalProcesses
	}
	tree, err := terminalTree(string(got.Stdout), supervisor)
	if err != nil || len(tree) == 0 {
		return nil, err
	}
	pids := make([]int, len(tree))
	for i, process := range tree {
		pids[i] = process.PID
	}
	starts, err := o.ObserveStarts(ctx, pids)
	if err != nil {
		return nil, err
	}
	live := tree[:0]
	for _, process := range tree {
		if start, ok := starts[process.PID]; ok && start.Valid() {
			process.Incarnation = start
			live = append(live, process)
		}
	}
	return live, nil
}

func terminalTree(snapshot string, supervisor int) ([]TerminalProcess, error) {
	type row struct {
		TerminalProcess
		tty string
	}
	children := map[int][]row{}
	for line := range strings.Lines(snapshot) {
		pidText, rest := splitPSField(line)
		parentText, rest := splitPSField(rest)
		groupText, rest := splitPSField(rest)
		foregroundText, rest := splitPSField(rest)
		tty, command := splitPSField(rest)
		pid, pidErr := strconv.Atoi(pidText)
		parent, parentErr := strconv.Atoi(parentText)
		group, groupErr := strconv.Atoi(groupText)
		foreground, foregroundErr := strconv.Atoi(foregroundText)
		if pidErr != nil || parentErr != nil || groupErr != nil || foregroundErr != nil {
			return nil, ErrTerminalProcesses
		}
		name := strings.TrimLeft(filepath.Base(strings.TrimSpace(command)), "-")
		children[parent] = append(children[parent], row{TerminalProcess{Incarnation: Incarnation{PID: pid}, Name: name, group: group, foreground: foreground}, tty})
	}
	var root *row
	for i, child := range children[supervisor] {
		if strings.Trim(child.tty, "?-") == "" {
			continue // The supervisor's own helper has no terminal.
		}
		if root != nil {
			return nil, ErrTerminalProcesses
		}
		root = &children[supervisor][i]
	}
	if root == nil {
		return nil, nil
	}
	tree := []TerminalProcess{root.TerminalProcess}
	for i := 0; i < len(tree) && len(tree) <= 256; i++ {
		if tree[i].Left {
			continue
		}
		for _, child := range children[tree[i].PID] {
			child.Job, child.Left = i == 0, child.tty != root.tty
			if child.Job || !child.Left {
				tree = append(tree, child.TerminalProcess)
			}
		}
	}
	if len(tree) > 256 {
		return nil, ErrTerminalProcesses
	}
	return tree, nil
}

// JobNames names what the head of the tree started, one name for each process
// group. No name means an idle shell: in the foreground, without any child.
func JobNames(tree []TerminalProcess) []string {
	var names []string
	seen := map[int]bool{}
	for _, process := range tree {
		if process.Job && !seen[process.group] {
			seen[process.group] = true
			names = append(names, process.Name)
		}
	}
	if len(names) == 0 && len(tree) > 0 && tree[0].foreground != tree[0].group {
		names = append(names, "another program")
	}
	return names
}
