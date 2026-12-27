//go:build darwin || linux

package headless

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/privatedir"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Codex gives each command a process group of its own, so a command outlives
// the agent that began it. The runner notes them while the agent lives, for
// afterwards nothing ties them to it. The note is a file: whoever finds a
// runner dead can still end what it left.

const (
	commandGrace    = 2 * time.Second
	commandListRead = 4 << 20
	commandNoteRead = 4 << 20
	commandLimit    = 4096 // with commandName, a note is always shorter than that
	commandName     = 128
)

// Command is one process that an agent began, by its exact start.
type Command struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Name  string `json:"name"`
}

func (c Command) incarnation() runtime.Incarnation {
	return runtime.Incarnation{PID: c.PID, Start: c.Start}
}

// commandLog knows every process that the agent began in a group of its own,
// until that process is gone. A process stays known when nothing above it ties
// it to the agent any more.
type commandLog struct {
	observer runtime.Observer
	dir      *privatedir.Dir
	pane     string
	agent    runtime.Incarnation
	known    []Command
	// unwritten: the note is not what is known. told: the person knows of it.
	unwritten, told bool
	survivors       []Command
	reported        int
}

// Only processes first seen during the interrupted turn belong in its
// warning. A server already present before the turn can stay for hours.
func (l *commandLog) interrupted(before []Command) {
	for _, c := range l.known {
		if !slices.Contains(before, c) {
			l.survivors = append(l.survivors, c)
		}
	}
}

// look adds what is new and drops what is gone. It answers what the person has
// to know, once.
func (l *commandLog) look(ctx context.Context) string {
	left := living(ctx, verifiedstop.Stopper{Observer: l.observer}, l.known)
	found, err := newBelow(ctx, l.observer, append([]runtime.Incarnation{l.agent}, incarnations(left)...), left, true)
	next := append(left, found...)
	if len(next) > commandLimit {
		next, err = next[:commandLimit], errors.New("there are too many")
	}
	if l.unwritten || !slices.Equal(next, l.known) {
		l.known = next
		l.survivors = slices.DeleteFunc(l.survivors, func(c Command) bool { return !slices.Contains(next, c) })
		failed := writeCommands(l.dir, l.pane, next)
		l.unwritten, err = failed != nil, cmp.Or(err, failed)
	}
	if !l.agent.Valid() {
		err = cmp.Or(err, errors.New("the agent's process could not be read"))
	}
	if err == nil || l.told || ctx.Err() != nil {
		return ""
	}
	l.told = true
	return "TMT cannot keep track of every command that the agent runs (" + err.Error() + "). One may go on after the agent."
}

func incarnations(commands []Command) []runtime.Incarnation {
	all := make([]runtime.Incarnation, 0, len(commands))
	for _, command := range commands {
		all = append(all, command.incarnation())
	}
	return all
}

// newBelow lists the processes below roots that are not known yet. A number
// can go to another process between two looks. So the starts are read before
// and after the table that says who is below whom, and only a process that is
// the same in both counts, on every step down from a root. With ownGroup, what
// shares the process group of the first root is left out.
func newBelow(ctx context.Context, observer runtime.Observer, roots []runtime.Incarnation, known []Command, ownGroup bool) ([]Command, error) {
	numbers := make([]int, 0, len(roots))
	for _, root := range roots {
		if root.Valid() {
			numbers = append(numbers, root.PID)
		}
	}
	keep := func(table processTable) func(int) bool {
		return func(pid int) bool {
			group := table.rows[pid].group
			return !slices.ContainsFunc(known, func(seen Command) bool { return seen.PID == pid }) &&
				(!ownGroup || group > 1 && group != table.rows[roots[0].PID].group)
		}
	}
	if len(numbers) == 0 {
		return nil, errors.New("the agent's process could not be read")
	}
	first, err := readProcesses(ctx, observer)
	if err != nil {
		return nil, err
	}
	all := first.below(numbers, nil)
	if !slices.ContainsFunc(all, keep(first)) {
		return nil, nil
	}
	watched := append(slices.Clone(numbers), all...)
	before, err := startsOf(ctx, observer, watched)
	if err != nil {
		return nil, err
	}
	table, err := readProcesses(ctx, observer)
	if err != nil {
		return nil, err
	}
	after, err := startsOf(ctx, observer, watched)
	if err != nil {
		return nil, err
	}
	same := func(pid int) bool { return before[pid].Valid() && before[pid].Same(after[pid]) }
	numbers = slices.DeleteFunc(numbers, func(pid int) bool {
		return !same(pid) || !slices.ContainsFunc(roots, before[pid].Same)
	})
	if len(numbers) == 0 {
		return nil, nil // It ended meanwhile; what is known stays known.
	}
	wanted := keep(table)
	var commands []Command
	for _, pid := range table.below(numbers, same) {
		if wanted(pid) {
			name := table.rows[pid].name
			commands = append(commands, Command{PID: pid, Start: before[pid].Start, Name: strings.ToValidUTF8(name[:min(len(name), commandName)], "")})
		}
	}
	return commands, nil
}

// startsOf reads any number of starts, in batches that the observer takes.
func startsOf(ctx context.Context, observer runtime.Observer, pids []int) (map[int]runtime.Incarnation, error) {
	starts := make(map[int]runtime.Incarnation, len(pids))
	for batch := range slices.Chunk(pids, 256) {
		read, err := observer.ObserveStarts(ctx, batch)
		if err != nil {
			return nil, err
		}
		maps.Copy(starts, read)
	}
	return starts, nil
}

type processRow struct {
	group int
	name  string
}

type processTable struct {
	rows     map[int]processRow
	children map[int][]int
}

func readProcesses(ctx context.Context, observer runtime.Observer) (processTable, error) {
	table := processTable{rows: make(map[int]processRow), children: make(map[int][]int)}
	listed, err := observer.Process.Run(ctx, ports.ProcessSpec{Path: "/bin/ps",
		Args: []string{"-A", "-o", "pid=,ppid=,pgid=,comm="}, Timeout: 3 * time.Second, MaxOut: commandListRead})
	if err != nil {
		return table, err
	}
	for line := range strings.Lines(string(listed.Stdout)) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		group, e3 := strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		table.rows[pid] = processRow{group, strings.Join(fields[3:], " ")}
		table.children[parent] = append(table.children[parent], pid)
	}
	return table, nil
}

// below lists what is below roots. With through, a process that it refuses is
// left out with all that is below it.
func (t processTable) below(roots []int, through func(int) bool) []int {
	var found []int
	seen := make(map[int]bool)
	for next := slices.Clone(roots); len(next) != 0 && len(seen) < commandLimit; next = next[1:] {
		for _, pid := range t.children[next[0]] {
			if seen[pid] || through != nil && !through(pid) {
				continue
			}
			seen[pid] = true
			next, found = append(next, pid), append(found, pid)
		}
	}
	return found
}

// endCommands ends exactly the noted processes and what they began since, and
// returns those that it could not end. Each is proved to be the noted one
// right before its signal, so a number that another process has by now is
// left alone.
func endCommands(ctx context.Context, observer runtime.Observer, commands []Command) []Command {
	stopper := verifiedstop.Stopper{Observer: observer}
	left := living(ctx, stopper, commands)
	if len(left) == 0 {
		return nil
	}
	later, _ := newBelow(ctx, observer, incarnations(left), left, false)
	left = append(left, later...)
	for _, force := range []bool{false, true} {
		for _, command := range left {
			if force {
				_ = stopper.End(ctx, command.incarnation())
			} else {
				_, _ = stopper.Send(ctx, command.incarnation(), verifiedstop.Term)
			}
		}
		for until := time.Now().Add(commandGrace); len(left) != 0 && ctx.Err() == nil && time.Now().Before(until); {
			if left = living(ctx, stopper, left); len(left) != 0 {
				time.Sleep(25 * time.Millisecond)
			}
		}
	}
	return left
}

// living keeps what still runs, and what cannot be seen: that is told as
// left, never as ended.
func living(ctx context.Context, stopper verifiedstop.Stopper, commands []Command) []Command {
	var alive []Command
	for _, command := range commands {
		if runs, err := stopper.Live(ctx, command.incarnation()); err != nil || runs {
			alive = append(alive, command)
		}
	}
	return alive
}

func noteName(pane string) string { return pane + ".commands" }

func writeCommands(dir *privatedir.Dir, pane string, commands []Command) error {
	if len(commands) == 0 {
		if err := dir.Remove(noteName(pane)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	body, err := json.Marshal(commands)
	if err != nil {
		return err
	}
	return dir.Replace(noteName(pane), body)
}

func readCommands(dir *privatedir.Dir, pane string) ([]Command, error) {
	file, err := dir.Open(noteName(pane), os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, commandNoteRead))
	if err != nil {
		return nil, err
	}
	var commands []Command
	return commands, json.Unmarshal(body, &commands)
}

// NoteFailure keeps why a runner did not start, for the launcher above it.
func NoteFailure(root home.Root, pane, reason string) {
	if dir, err := privatedir.Open(root.Dir, directory, true); err == nil {
		_ = dir.Replace(pane+".failed", []byte(reason))
		_ = dir.Close()
	}
}

// TakeFailure is that reason, once; empty when the runner did start.
func TakeFailure(root home.Root, pane string) string {
	dir, err := privatedir.Open(root.Dir, directory, false)
	if err != nil {
		return ""
	}
	defer dir.Close()
	file, err := dir.Open(pane+".failed", os.O_RDONLY)
	if err != nil {
		return ""
	}
	defer file.Close()
	reason, _ := io.ReadAll(io.LimitReader(file, 4096))
	_ = dir.Remove(pane + ".failed")
	return string(reason)
}
