//go:build darwin || linux

package api

import (
	"context"
	"math"
	"os/exec"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const opsIdentitiesStatus = "identities.status"

type identityStatusEvidence struct {
	id       core.IdentityID
	identity *core.Identity
	status   *core.IdentityStatus
	binding  *core.Binding
	display  *core.RuntimeDisplay
}

func (s *requestSession) respondIdentitiesStatus(ctx context.Context, request Request, now uint64) (any, *Fault) {
	var wire struct {
		IdentityIDs []core.IdentityID `json:"identityIds"`
	}
	if !decodeObject(request.Input, &wire) || wire.IdentityIDs == nil || len(wire.IdentityIDs) > opsReferenceLimit {
		return nil, invalid()
	}
	for _, id := range wire.IdentityIDs {
		if !validOpsReferenceID(string(id)) {
			return nil, invalid()
		}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	rows := make([]identityStatusEvidence, 0, len(wire.IdentityIDs))
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		for _, id := range wire.IdentityIDs {
			row, err := readIdentityStatusEvidence(tx, id)
			if err != nil {
				return err
			}
			rows = append(rows, row)
		}
		return nil
	})
	if err != nil {
		return nil, unavailable()
	}

	// One deadline covers host and process observations for the entire page.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	identities := make([]orderedObject, 0, len(rows))
	for _, row := range rows {
		identities = append(identities, s.projectIdentityStatus(ctx, row, now))
	}
	return map[string]any{"identities": identities}, nil
}

func readIdentityStatusEvidence(tx ports.StoreTx, id core.IdentityID) (identityStatusEvidence, error) {
	row := identityStatusEvidence{id: id}
	identity, retired, err := tx.Identities().FindHistoricalIdentity(id)
	row.identity = identity
	if err != nil || identity == nil || retired {
		return row, err
	}
	row.status, err = tx.Identities().ReadStatus(id)
	if err != nil {
		return row, err
	}
	row.binding, err = tx.Bindings().FindByIdentity(id)
	if err != nil || row.binding == nil {
		return row, err
	}
	row.display, err = tx.Bindings().ReadRuntimeDisplay(id)
	return row, err
}

// projectIdentityStatus follows native api/identities.rs status order: id,
// found, status, canPassthrough, session, then plainProgram, paused and the
// terminal fields (ended, foreground) as native appends them.
func (s *requestSession) projectIdentityStatus(ctx context.Context, row identityStatusEvidence, now uint64) orderedObject {
	out := orderedObject{{"id", row.id}, {"found", row.identity != nil}}
	if row.identity == nil {
		return out
	}
	reason := passthroughReason(row.binding, row.display)
	can := statusPassthrough{Available: reason == "", Reason: reason}
	extra := map[string]any{}
	activity := s.projectStatusActivity(ctx, row, extra)
	out = append(out, orderedField{"status", projectOpsStatus(row.status, now)}, orderedField{"canPassthrough", can},
		orderedField{"session", statusSession{Activity: activity}})
	for _, key := range []string{"plainProgram", "paused", "ended", "foreground"} {
		if value, ok := extra[key]; ok {
			out = append(out, orderedField{key, value})
		}
	}
	return out
}

// statusPassthrough is native passthrough.rs Can::to_json.
type statusPassthrough struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type statusSession struct {
	Activity statusActivity `json:"activity"`
}

// statusActivity is native runtime.rs activity_document, in its field order.
type statusActivity struct {
	State          any      `json:"state"`
	SinceMs        any      `json:"sinceMs"`
	LastActivityMs any      `json:"lastActivityMs"`
	Providers      struct{} `json:"providers"`
}

func (s *requestSession) projectStatusActivity(ctx context.Context, row identityStatusEvidence, out map[string]any) statusActivity {
	var state, sinceMs, lastActivityMs any = "unknown", nil, nil
	activity := func() statusActivity {
		return statusActivity{State: state, SinceMs: sinceMs, LastActivityMs: lastActivityMs}
	}
	binding := row.binding
	if binding == nil {
		return activity()
	}
	if binding.Session.PlainProgram != nil {
		out["plainProgram"] = *binding.Session.PlainProgram
	}
	active := s.observeIdentityStatusPane(ctx, *row.identity, *binding, out)
	observed := runtime.Unknown
	if active {
		observed = observeIdentityStatusRuntime(ctx, *binding)
	}
	if observed == runtime.Gone {
		state = "ended"
	}
	if recorded := matchingStatusActivity(binding, row.display); recorded != nil {
		lastActivityMs = recorded.LastActivityMs
		if observed == runtime.Alive {
			state, sinceMs = recorded.Phase, recorded.SinceMs
		}
	}
	return activity()
}

func (s *requestSession) observeIdentityStatusPane(ctx context.Context, identity core.Identity, binding core.Binding, out map[string]any) bool {
	if ctx.Err() != nil {
		return false
	}
	switch binding.Server.Host {
	case "pty":
		state, err := pty.ReadTerminalState(ctx, s.root, identity, binding)
		if err != nil {
			return false
		}
		doc := opsTerminalStreamDocument(identity, binding, state)
		if state.Paused {
			out["paused"] = true
		}
		if doc.Ended != nil {
			out["ended"] = doc.Ended
		}
		if doc.Foreground != "" {
			out["foreground"] = doc.Foreground
		}
		evidence, _ := core.EvaluateBinding(identity, &binding, state.Probe)
		return evidence == core.BindingActive
	case "tmux":
		path, err := exec.LookPath("tmux")
		if err != nil {
			return false
		}
		client := tmux.Client{Path: path, Process: process.Runner{}}
		probe, err := client.ProbeBindings(ctx, binding.Server, []string{binding.PaneID})
		if err != nil {
			return false
		}
		evidence, _ := core.EvaluateBinding(identity, &binding, probe)
		return evidence == core.BindingActive
	default:
		_, start, err := host.ObserveExternalCommandDirectory(ctx, s.root, process.Runner{}, identity, binding)
		return err == nil && start != ""
	}
}

func observeIdentityStatusRuntime(ctx context.Context, binding core.Binding) runtime.State {
	observer := runtime.Observer{Process: process.Runner{}}
	match := func(expected *core.ProcessIncarnation) runtime.State {
		if expected == nil || expected.PID == 0 || expected.PID > math.MaxInt32 {
			return runtime.Unknown
		}
		pid := int(expected.PID)
		value, err := observer.Observe(ctx, pid)
		if err != nil {
			return runtime.Unknown
		}
		return value.Match(runtime.Incarnation{PID: pid, Start: expected.StartIdentity})
	}
	state := match(binding.Session.Runtime)
	if state != runtime.Alive {
		return state
	}
	if binding.Session.RuntimeState != "running" {
		if binding.Session.LastTransition == nil || *binding.Session.LastTransition != "ended" ||
			binding.PanePID == 0 || binding.PanePID > math.MaxInt32 {
			return runtime.Unknown
		}
		chain, err := observer.CallerAncestry(ctx, int(binding.Session.Runtime.PID))
		if err != nil || !slices.Contains(chain, int(binding.PanePID)) {
			return runtime.Unknown
		}
	}
	if binding.Session.LaunchOwner != nil && match(binding.Session.LaunchOwner) != runtime.Alive {
		return runtime.Unknown
	}
	return runtime.Alive
}

func matchingStatusActivity(binding *core.Binding, display *core.RuntimeDisplay) *core.RuntimeActivity {
	if binding == nil || display == nil || display.Activity == nil || binding.Session.Runtime == nil ||
		binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != display.Session ||
		display.Activity.Session != display.Session || *binding.Session.Runtime != display.Activity.Runtime {
		return nil
	}
	return display.Activity
}

func passthroughReason(binding *core.Binding, display *core.RuntimeDisplay) string {
	switch {
	case binding == nil:
		return "no_pane"
	case binding.Session.RuntimeState == "ended":
		return "not_running"
	}
	if activity := matchingStatusActivity(binding, display); activity != nil && activity.Phase == core.DigestPhaseWaiting {
		return "awaiting_approval"
	}
	return ""
}
