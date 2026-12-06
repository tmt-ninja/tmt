//go:build darwin || linux

package runtime

import (
	"context"
	"math"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ObserveClaudeReplacement looks for a live replacement only after the exact
// incumbent is gone. The caller must verify the pane and fence the later write.
func (o Observer) ObserveClaudeReplacement(ctx context.Context, panePID uint64, incumbent core.ProcessIncarnation) (core.ProcessIncarnation, error) {
	if panePID == 0 || panePID > math.MaxInt32 || incumbent.PID == 0 || incumbent.PID > math.MaxInt32 {
		return core.ProcessIncarnation{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	previous := Incarnation{PID: int(incumbent.PID), Start: incumbent.StartIdentity}
	observed, err := o.Observe(ctx, previous.PID)
	if err != nil || observed.Match(previous) != Gone {
		return core.ProcessIncarnation{}, err
	}

	// Native runtime/evidence.rs observe_replacement keeps the bounded ps
	// snapshot (#7371). Uniqueness requires every PID row to be usable.
	snapshot, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
	if err != nil || snapshot.ExitCode != 0 || snapshot.Truncated {
		return core.ProcessIncarnation{}, err
	}
	pid := uniqueClaudeReplacement(parseProcessRows(snapshot.Stdout, false), int(panePID))
	if pid == 0 {
		return core.ProcessIncarnation{}, nil
	}
	candidate, err := o.Observe(ctx, pid)
	if err != nil || ctx.Err() != nil || candidate.State != Alive || !candidate.Incarnation.Valid() || candidate.Incarnation == previous {
		return core.ProcessIncarnation{}, err
	}
	return core.ProcessIncarnation{PID: uint64(pid), StartIdentity: candidate.Incarnation.Start}, nil
}

func uniqueClaudeReplacement(rows map[int]processRow, pane int) int {
	candidate := 0
	for pid, row := range rows {
		if row.command == "" {
			return 0
		}
		if row.command == string(core.DriverClaude) && reachesReplacementPane(rows, pid, pane) {
			if candidate != 0 {
				return 0
			}
			candidate = pid
		}
	}
	return candidate
}

func reachesReplacementPane(rows map[int]processRow, pid, pane int) bool {
	for range 64 {
		row, ok := rows[pid]
		if !ok {
			return false
		}
		if pid == pane {
			return true
		}
		if row.parent <= 1 {
			return false
		}
		pid = row.parent
	}
	return false
}
