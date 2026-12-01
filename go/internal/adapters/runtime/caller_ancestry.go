//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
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
	chain := make([]int, 0, 16)
	for pid := processID; len(chain) < 64 && validPID(pid); {
		row := table.rows[pid]
		if row.command == "" || slices.Contains(chain, pid) {
			return nil, errCallerAncestry
		}
		chain = append(chain, pid)
		if row.parent == 0 {
			return chain, nil
		}
		pid = row.parent
	}
	return nil, errCallerAncestry
}
