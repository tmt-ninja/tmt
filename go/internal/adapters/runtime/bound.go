//go:build darwin || linux

package runtime

import (
	"context"
	"fmt"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// BoundProvider identifies an observed foreground runtime. The zero value
// represents unknown evidence and never allows choosing a delivery driver.
type BoundProvider struct {
	Name        string
	Incarnation Incarnation
}

// ProveBoundMain checks an exact Go binding and its recorded live main
// provider. It observes placement and the terminal foreground group, then
// checks the recorded incarnation and any recorded launch owner.
// This does not establish Idle, permission or channel readiness.
func (o Observer) ProveBoundMain(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe) (BoundProvider, error) {
	session := binding.Session
	if !mayStillRun(session) || session.Runtime == nil || session.PlainProgram != nil {
		return BoundProvider{}, nil
	}
	return o.provePaneProcess(ctx, identity, binding, probe, *session.Runtime, session.LaunchOwner, false)
}

// mayStillRun is the stored state native process/runtime.rs
// binding_runtime (:253-297) lets an observation of the recorded key turn
// into Running: running itself, or a provider session that ended (stored
// ended, or unknown after an ended transition) while its process may still
// accept input in the pane. The pane proof that follows decides.
func mayStillRun(session core.BindingSessionState) bool {
	switch session.RuntimeState {
	case "running", "ended":
		return true
	case "unknown":
		return session.LastTransition != nil && *session.LastTransition == string(core.LaunchTransitionEnded)
	}
	return false
}

// ProveBoundLaunchChild verifies that the recorded runtime is still the
// exact direct foreground child of the recorded launch owner.
func (o Observer) ProveBoundLaunchChild(ctx context.Context, identity core.Identity, binding core.Binding, probe core.EndpointProbe) (bool, error) {
	session := binding.Session
	if session.RuntimeState != "running" || session.Runtime == nil || session.LaunchOwner == nil || session.PlainProgram != nil {
		return false, nil
	}
	proven, err := o.provePaneProcess(ctx, identity, binding, probe, *session.Runtime, session.LaunchOwner, true)
	return proven.Incarnation.Valid(), err
}

// ProveLaunchChild checks the captured child of this launch against a fresh
// exact binding probe and the selected driver. It needs no recorded runtime
// because it runs before admission. An interpreter, background process, or
// different process with the same name cannot satisfy the proof.
func (o Observer) ProveLaunchChild(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, child core.ProcessIncarnation, driver core.DriverName,
) (bool, error) {
	if !driver.Valid() || (binding.Session.RuntimeState != "unknown" && binding.Session.RuntimeState != "ended") {
		return false, nil
	}
	proven, err := o.provePaneProcess(ctx, identity, binding, probe, child, nil, false)
	return err == nil && proven.Name == string(driver), err
}

func (o Observer) provePaneProcess(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, process core.ProcessIncarnation, owner *core.ProcessIncarnation, direct bool,
) (BoundProvider, error) {
	probeDiag("prove.enter", "direct", direct, "session", binding.Session, "panePID", binding.PanePID, "process", process, "owner", owner)
	if binding.PanePID == 0 || binding.PanePID > math.MaxInt32 || process.PID == 0 || process.PID > math.MaxInt32 {
		probeDiag("prove.refuse", "branch", "pids")
		return BoundProvider{}, nil
	}
	owned, pane := core.EvaluateBinding(identity, &binding, probe)
	if owned != core.BindingActive || binding.PaneIncarnation == nil || pane.Incarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		probeDiag("prove.refuse", "branch", "binding", "owned", owned)
		return BoundProvider{}, nil
	}
	expected := Incarnation{PID: int(process.PID), Start: process.StartIdentity}
	if !expected.Valid() {
		probeDiag("prove.refuse", "branch", "expected")
		return BoundProvider{}, nil
	}
	ps, err := o.queryPS(ctx, ancestryLimit, "-A", "-o", "pid=,ppid=,pgid=,tpgid=,comm=")
	if err != nil || ps.ExitCode != 0 {
		probeDiag("prove.refuse", "branch", "ps", "err", err)
		return BoundProvider{}, err
	}
	rows := parseProcessRows(ps.Stdout, true)
	probeDiag("prove.rows", "process", fmt.Sprintf("%+v", rows[expected.PID]), "pane", fmt.Sprintf("%+v", rows[int(binding.PanePID)]), "ps", string(ps.Stdout))
	var name string
	if direct {
		row, panePID := rows[expected.PID], int(binding.PanePID)
		if owner.PID == 0 || owner.PID > math.MaxInt32 || row.parent != int(owner.PID) ||
			row.group <= 0 || row.group != row.foreground || row.group != rows[panePID].foreground ||
			!processDescends(rows, int(owner.PID), panePID) {
			return BoundProvider{}, nil
		}
	} else {
		name = foregroundProvider(rows, expected.PID, int(binding.PanePID))
		if name == "" {
			probeDiag("prove.refuse", "branch", "foregroundProvider", "main", findMain(rows, expected.PID, int(binding.PanePID), rows[expected.PID].command))
			return BoundProvider{}, nil
		}
	}
	if owner != nil {
		if owner.PID == 0 || owner.PID > math.MaxInt32 {
			return BoundProvider{}, nil
		}
		want := Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
		live, err := o.Observe(ctx, want.PID)
		if err != nil || live.Match(want) != Alive {
			probeDiag("prove.refuse", "branch", "owner", "live", fmt.Sprintf("%+v", live), "err", err)
			return BoundProvider{}, err
		}
	}
	live, err := o.Observe(ctx, expected.PID)
	if err != nil || live.Match(expected) != Alive {
		probeDiag("prove.refuse", "branch", "runtime", "live", fmt.Sprintf("%+v", live), "err", err)
		return BoundProvider{}, err
	}
	probeDiag("prove.ok", "name", name)
	return BoundProvider{Name: name, Incarnation: live.Incarnation}, nil
}

func foregroundProvider(rows map[int]processRow, process, pane int) string {
	row := rows[process]
	// Native talk verifies the recorded runtime of every registered harness
	// (process/runtime.rs binding_runtime), so Pi and Agy are named too.
	if name := core.DriverName(row.command); name != core.DriverGemini && !name.HasNativeResumeRuntime() {
		return ""
	}
	if row.group <= 0 || row.group != row.foreground || row.foreground != rows[pane].foreground ||
		findMain(rows, process, pane, row.command) != process {
		return ""
	}
	return row.command
}
