//go:build darwin || linux

package headless

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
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
	commandNoteRead = 64 << 10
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

// commandsOf lists the processes below agent that have left its own group.
func commandsOf(ctx context.Context, observer runtime.Observer, agent int) ([]Command, error) {
	table, err := readProcesses(ctx, observer)
	if err != nil {
		return nil, err
	}
	own := table.rows[agent].group
	return table.commands(ctx, observer, table.below([]int{agent}, func(row processRow) bool {
		return row.group > 1 && row.group != own
	}))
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

func (t processTable) below(roots []int, keep func(processRow) bool) []int {
	var found []int
	seen := make(map[int]bool)
	for next := slices.Clone(roots); len(next) != 0 && len(seen) < 4096; next = next[1:] {
		for _, pid := range t.children[next[0]] {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			next = append(next, pid)
			if keep(t.rows[pid]) {
				found = append(found, pid)
			}
		}
	}
	return found
}

func (t processTable) commands(ctx context.Context, observer runtime.Observer, pids []int) ([]Command, error) {
	if len(pids) == 0 {
		return nil, nil
	}
	starts, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		return nil, err
	}
	var commands []Command
	for _, pid := range pids {
		if start := starts[pid]; start.Valid() {
			commands = append(commands, Command{PID: pid, Start: start.Start, Name: t.rows[pid].name})
		}
	}
	return commands, nil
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
	if table, err := readProcesses(ctx, observer); err == nil {
		roots := make([]int, 0, len(left))
		for _, command := range left {
			roots = append(roots, command.PID)
		}
		later, _ := table.commands(ctx, observer, table.below(roots, func(processRow) bool { return true }))
		for _, command := range later {
			if !slices.ContainsFunc(left, func(known Command) bool { return known.PID == command.PID }) {
				left = append(left, command)
			}
		}
	}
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
