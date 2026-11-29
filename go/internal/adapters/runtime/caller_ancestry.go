//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"slices"
)

var errCallerAncestry = errors.New("caller process ancestry is unavailable")

// CallerAncestry reads one bounded process table and returns the exact chain
// from the supplied process through the last positive ancestor.
func (o Observer) CallerAncestry(ctx context.Context, processID int) ([]int, error) {
	if !validPID(processID) {
		return nil, errCallerAncestry
	}
	got, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
	if err != nil {
		return nil, err
	}
	if got.ExitCode != 0 {
		return nil, errCallerAncestry
	}
	rows := parseProcessRows(got.Stdout, false)
	chain := make([]int, 0, 16)
	for pid := processID; len(chain) < 64 && validPID(pid); {
		row := rows[pid]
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
