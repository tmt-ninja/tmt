package cli

import (
	"context"
	"errors"
	"math"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/verifiedstop"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var (
	errAgentReplaced   = errors.New("the member got another agent or terminal")
	errTerminalChanged = errors.New("the agent's terminal could not be verified")
	errAgentUnproven   = errors.New("the agent could not be proven to be the program of its terminal")
)

// provenAgent is what proveAgent found: the records as they are now, which hold
// the current conversation, and whether the agent has ended.
type provenAgent struct {
	binding core.Binding
	resume  core.ResumeSnapshot
	gone    bool
}

// proveAgent is the one proof before TMT signals or replaces a member's agent.
// known is the binding that the caller decided on. Only its binding, terminal
// and process with its start have to be the same: a new turn, activity, a
// preference or another conversation of that process is no other agent. Call it
// under the binding writer, right before each signal. An observer that does not
// accept a suspended process refuses it.
func proveAgent(ctx context.Context, tx ports.StoreTx, observer runtime.Observer,
	endpoint func(context.Context) core.BindingEvidence, known core.Binding,
) (provenAgent, error) {
	resume, err := tx.Bindings().ReadResume(known.IdentityID)
	if err != nil {
		return provenAgent{}, err
	}
	binding, err := tx.Bindings().FindByIdentity(known.IdentityID)
	if err != nil {
		return provenAgent{}, err
	}
	if resume == nil || !sameAgent(binding, &known) || known.Session.Runtime.PID > math.MaxInt32 {
		return provenAgent{}, errAgentReplaced
	}
	found := provenAgent{binding: *binding, resume: *resume}
	if endpoint(ctx) != core.BindingActive {
		return provenAgent{}, errTerminalChanged
	}
	expected := runtime.Incarnation{PID: int(known.Session.Runtime.PID), Start: known.Session.Runtime.StartIdentity}
	alive, err := verifiedstop.Stopper{Observer: observer}.Live(ctx, expected)
	if err != nil || !alive {
		found.gone = err == nil
		return found, err
	}
	main, err := terminalProgram(ctx, observer, resume.Selected, *binding, expected)
	if err != nil || !main.Same(expected) {
		return provenAgent{}, errAgentUnproven
	}
	return found, nil
}

// sameAgent: one process in one place. What its hooks report may differ.
func sameAgent(a, b *core.Binding) bool {
	return a != nil && b != nil && a.ID == b.ID && a.Server == b.Server && a.PaneID == b.PaneID && a.PanePID == b.PanePID &&
		reflect.DeepEqual(a.PaneIncarnation, b.PaneIncarnation) && a.Session.Runtime != nil &&
		reflect.DeepEqual(a.Session.Runtime, b.Session.Runtime) && reflect.DeepEqual(a.Session.LaunchOwner, b.Session.LaunchOwner)
}

// terminalProgram returns expected once it is proven to be the program of the
// member's own terminal: the private main process of a driver with a recorded
// conversation, else what the member's launcher started there. A shared Codex
// server is never one.
func terminalProgram(ctx context.Context, observer runtime.Observer, session *core.ResumeSession, binding core.Binding,
	expected runtime.Incarnation,
) (runtime.Incarnation, error) {
	if session != nil && session.Driver == core.DriverCodex && session.Mode != "embedded" {
		return runtime.Incarnation{}, nil
	}
	if session != nil && binding.Session.ProviderSessionID != nil {
		return observer.MainInPane(ctx, expected.PID, int(binding.PanePID), string(session.Driver))
	}
	return launchedProcess(ctx, observer, binding, expected)
}

// launchedProcess proves that expected is still the program that the member's
// own live launcher started in the member's terminal.
func launchedProcess(ctx context.Context, observer runtime.Observer, binding core.Binding, expected runtime.Incarnation) (runtime.Incarnation, error) {
	owner := binding.Session.LaunchOwner
	if owner == nil || owner.PID > math.MaxInt32 {
		return runtime.Incarnation{}, nil
	}
	launcher := runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
	if inside, err := observer.InProcessTree(ctx, expected.PID, launcher.PID, int(binding.PanePID)); err != nil || !inside {
		return runtime.Incarnation{}, err
	}
	// Read after the tree, so that neither number was another process there.
	for _, wanted := range []runtime.Incarnation{launcher, expected} {
		if observed, err := observer.Observe(ctx, wanted.PID); err != nil || observed.Match(wanted) != runtime.Alive {
			return runtime.Incarnation{}, err
		}
	}
	return expected, nil
}
