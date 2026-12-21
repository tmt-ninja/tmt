//go:build darwin || linux

package runtime

import (
	"context"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ObserveReplacement is native runtime/evidence.rs observe_replacement as each
// driver's RuntimeLifecycle::observe_replacement calls it: the one live
// process of driver's executable under the pane, from one bounded ps snapshot
// (native keeps ps here, #7371). Uniqueness is proved by absence, so any bad
// row refuses (#5354). A driver with no native runtime has no replacement.
// Codex (drivers/codex.rs observe_replacement) also requires that process to
// be its own independent host. Callers check that the incumbent is gone
// (native delivery.rs recover) and fence their write.
func (o Observer) ObserveReplacement(ctx context.Context, panePID uint64, driver core.DriverName) (core.ProcessIncarnation, error) {
	found, err := o.ObserveReplacements(ctx, panePID, []core.DriverName{driver})
	return found[driver], err
}

// ObserveReplacements evaluates several drivers against one bounded ps
// snapshot so bind completion does not spawn a full process-table scan per
// harness inside its 500 ms budget.
func (o Observer) ObserveReplacements(ctx context.Context, panePID uint64, drivers []core.DriverName) (map[core.DriverName]core.ProcessIncarnation, error) {
	if panePID == 0 || panePID > math.MaxInt32 {
		return nil, nil
	}
	var eligible []core.DriverName
	for _, driver := range drivers {
		if driver.HasNativeResumeRuntime() {
			eligible = append(eligible, driver)
		}
	}
	if len(eligible) == 0 {
		return nil, nil
	}
	snapshot, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,comm=")
	if err != nil || snapshot.ExitCode != 0 || snapshot.Truncated {
		return nil, err
	}
	rows := parseProcessRows(snapshot.Stdout, false)
	var found map[core.DriverName]core.ProcessIncarnation
	for _, driver := range eligible {
		pid := uniqueReplacement(rows, int(panePID), string(driver))
		if pid == 0 {
			continue
		}
		candidate, err := o.Observe(ctx, pid)
		if err != nil || ctx.Err() != nil || candidate.State != Alive || !candidate.Incarnation.Valid() {
			if len(eligible) == 1 {
				return nil, err
			}
			continue
		}
		if driver == core.DriverCodex {
			// Native CodexCaller::observe_host bounds its own read at a fresh 3 s,
			// whatever the caller's deadline.
			host, err := o.ObserveCodexDigestHost(context.WithoutCancel(ctx), pid)
			if err != nil || host.Kind != CodexDigestHostIndependent || host.PID != pid {
				continue
			}
		}
		if found == nil {
			found = make(map[core.DriverName]core.ProcessIncarnation, 1)
		}
		found[driver] = core.ProcessIncarnation{PID: uint64(pid), StartIdentity: candidate.Incarnation.Start}
	}
	return found, nil
}

// uniqueReplacement is the candidate loop of native observe_replacement: every
// row usable, and exactly one process named executable whose own walk
// (named_ancestor with include_caller) reaches the pane.
func uniqueReplacement(rows map[int]processRow, pane int, executable string) int {
	if rows == nil {
		return 0
	}
	candidate := 0
	for pid, row := range rows {
		if row.command == "" {
			return 0
		}
		if row.command == executable && reachesReplacementPane(rows, pid, pane) {
			if candidate != 0 {
				return 0
			}
			candidate = pid
		}
	}
	return candidate
}

// reachesReplacementPane is native named_ancestor_in's walk: every row present,
// no cycle, and the pane reached before a parent of 0 or 1.
func reachesReplacementPane(rows map[int]processRow, pid, pane int) bool {
	seen := make(map[int]bool, 16)
	for range 64 {
		row, ok := rows[pid]
		if !ok || seen[pid] {
			return false
		}
		seen[pid] = true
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
