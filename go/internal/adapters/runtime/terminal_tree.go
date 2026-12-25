package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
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
	return o.liveTree(ctx, func(processes processTable) ([]TerminalProcess, error) {
		head, err := processes.onTerminalOf(supervisor)
		if err != nil || head == nil {
			return nil, err
		}
		return processes.tree(*head)
	})
}

// ProgramTree is the same tree for a known head, such as a member's shell on a
// host without a supervisor. It fails once another process has the head's number.
func (o Observer) ProgramTree(ctx context.Context, head Incarnation) ([]TerminalProcess, error) {
	tree, err := o.liveTree(ctx, func(processes processTable) ([]TerminalProcess, error) {
		for _, siblings := range processes {
			for _, process := range siblings {
				if process.PID == head.PID {
					return processes.tree(process)
				}
			}
		}
		return nil, nil
	})
	if err == nil && (len(tree) == 0 || !tree[0].Same(head)) {
		err = ErrTerminalProcesses
	}
	return tree, err
}

// treeBudget bounds the one read of the whole process table. It starts ps,
// which takes 0.4 s on a quiet Mac and seconds on a busy one.
const treeBudget = 10 * time.Second

// liveTree reads the process table once and adds the start of each process
// that build takes from it.
func (o Observer) liveTree(ctx context.Context, build func(processTable) ([]TerminalProcess, error)) ([]TerminalProcess, error) {
	ctx, cancel := context.WithTimeout(ctx, treeBudget)
	defer cancel()
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,pgid=,tpgid=,tty=,comm=")
	if err != nil {
		return nil, err
	}
	if got.ExitCode != 0 {
		return nil, ErrTerminalProcesses
	}
	processes, err := readProcessTable(string(got.Stdout))
	if err != nil {
		return nil, err
	}
	tree, err := build(processes)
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

// processTable holds the processes by their parent.
type processTable map[int][]terminalRow

type terminalRow struct {
	TerminalProcess
	tty string
}

func readProcessTable(snapshot string) (processTable, error) {
	children := processTable{}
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
		children[parent] = append(children[parent], terminalRow{TerminalProcess{Incarnation: Incarnation{PID: pid}, Name: name, group: group, foreground: foreground}, tty})
	}
	return children, nil
}

// onTerminalOf is the supervisor's one child with a controlling terminal.
func (children processTable) onTerminalOf(supervisor int) (*terminalRow, error) {
	var root *terminalRow
	for i, child := range children[supervisor] {
		if strings.Trim(child.tty, "?-") == "" {
			continue // The supervisor's own helper has no terminal.
		}
		if root != nil {
			return nil, ErrTerminalProcesses
		}
		root = &children[supervisor][i]
	}
	return root, nil
}

func (children processTable) tree(root terminalRow) ([]TerminalProcess, error) {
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

// WithoutPrograms is the tree without the head's jobs that these processes belong
// to, such as the member's own agent and its launcher.
func WithoutPrograms(tree []TerminalProcess, own ...int) []TerminalProcess {
	groups := map[int]bool{}
	for _, process := range tree {
		if slices.Contains(own, process.PID) {
			groups[process.group] = true
		}
	}
	left := make([]TerminalProcess, 0, len(tree))
	for i, process := range tree {
		if i == 0 && groups[process.foreground] {
			process.foreground = process.group // An own job in front is no other program.
		}
		if !process.Job || !groups[process.group] {
			left = append(left, process)
		}
	}
	return left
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

// SeenPrograms names, by process number and start, what a person is asked about:
// the head of the tree and what it started. What those start in turn belongs to
// them.
func SeenPrograms(tree []TerminalProcess) []string {
	var seen []string
	for i, process := range tree {
		if i == 0 || process.Job {
			seen = append(seen, process.Seen())
		}
	}
	return seen
}

// Seen names the process for SeenPrograms.
func (i Incarnation) Seen() string { return strconv.Itoa(i.PID) + " " + i.Start }

// NewSince: something runs now that is not in seen. Less than that is no change.
func NewSince(now, seen []string) bool {
	return slices.ContainsFunc(now, func(process string) bool { return !slices.Contains(seen, process) })
}
