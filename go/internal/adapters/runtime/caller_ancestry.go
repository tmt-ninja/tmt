//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errCallerAncestry = errors.New("caller process ancestry is unavailable")

// CallerProcessTable holds one bounded observation for related ancestry
// checks in the same operation.
type CallerProcessTable struct {
	rows map[int]processRow
}

func (o Observer) ReadCallerProcessTable(ctx context.Context) (CallerProcessTable, error) {
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
	if err != nil {
		return CallerProcessTable{}, err
	}
	if got.ExitCode != 0 {
		return CallerProcessTable{}, errCallerAncestry
	}
	return CallerProcessTable{rows: parseProcessRows(got.Stdout, false)}, nil
}

// CallerAncestry reads one bounded process table and returns the exact chain
// from the supplied process through the last positive ancestor.
func (o Observer) CallerAncestry(ctx context.Context, processID int) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	table, err := o.ReadCallerProcessTable(ctx)
	if err != nil {
		return nil, err
	}
	return table.Ancestry(processID)
}

func (table CallerProcessTable) Ancestry(processID int) ([]int, error) {
	return table.chain(processID, false)
}

// Commands returns the basename at each hop of the complete native command
// chain. PID 1 is the boundary, not runtime evidence.
func (table CallerProcessTable) Commands(processID int) ([]string, error) {
	chain, err := table.chain(processID, true)
	if err != nil {
		return nil, err
	}
	commands := make([]string, 0, len(chain))
	for _, pid := range chain {
		commands = append(commands, table.rows[pid].command)
	}
	return commands, nil
}

func (table CallerProcessTable) chain(processID int, beforeInit bool) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	chain := make([]int, 0, 16)
	for pid := processID; len(chain) < 64; {
		if beforeInit && pid <= 1 {
			return chain, nil
		}
		if !validPID(pid) {
			return nil, errCallerAncestry
		}
		row := table.rows[pid]
		if row.command == "" || slices.Contains(chain, pid) {
			return nil, errCallerAncestry
		}
		chain = append(chain, pid)
		if !beforeInit && row.parent == 0 {
			return chain, nil
		}
		pid = row.parent
	}
	return nil, errCallerAncestry
}

// PinnedCallerAncestry reads parent and incarnation together for each link
// before any host probe can decide which pane owns the caller.
func (o Observer) PinnedCallerAncestry(ctx context.Context, pid int) ([]Incarnation, error) {
	chain := make([]Incarnation, 0, 16)
	var childStart time.Time
	for len(chain) < 64 {
		if !validPID(pid) || slices.ContainsFunc(chain, func(link Incarnation) bool { return link.PID == pid }) {
			break
		}
		observed, parent, err := o.observeCallerLink(ctx, pid)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil || (observed.State != Alive && observed.State != Suspended) || !observed.Incarnation.Valid() {
			break
		}
		stamp, err := time.Parse("Mon Jan 2 15:04:05 2006", strings.TrimPrefix(observed.Incarnation.Start, "ps-v1:"))
		if err != nil || !childStart.IsZero() && stamp.After(childStart) {
			break
		}
		chain = append(chain, observed.Incarnation)
		if parent == 0 {
			return chain, nil
		}
		pid, childStart = parent, stamp
	}
	return nil, errCallerAncestry
}

func (o Observer) observeCallerLink(ctx context.Context, pid int) (Observation, int, error) {
	if reader, ok := o.Process.(nativeProcessReader); ok {
		raw, ok := reader.NativeProcessStarts(ctx, []int{pid})
		if ok && len(raw) == 1 {
			return nativeProcessObservation(pid, raw[0], false), raw[0].Parent, nil
		}
	}
	got, err := o.queryPS(ctx, probeLimit, "-p", strconv.Itoa(pid), "-o", "pid=", "-o", "ppid=", "-o", "lstart=", "-o", "stat=")
	if err != nil {
		return Observation{}, 0, err
	}
	line := strings.TrimSpace(string(got.Stdout))
	if got.ExitCode != 0 || strings.ContainsRune(line, '\n') {
		return Observation{}, 0, errCallerAncestry
	}
	rawPID, remainder := splitPSField(line)
	rawParent, start := splitPSField(remainder)
	parent, err := strconv.ParseUint(rawParent, 10, 31)
	if err != nil || rawPID != strconv.Itoa(pid) {
		return Observation{}, 0, errCallerAncestry
	}
	return parse(pid, []byte(start), false), int(parent), nil
}
