package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// callerSessionBindBudget is native MAXIMUM_HOOK_WORK_BUDGET_MS: an explicit
// bind's synchronous admission, separate from the optional 500 ms discovery.
const callerSessionBindBudget = 2 * time.Second

// runCallerSessionWorker is native caller_session_command::worker: the
// verified observation for the named provider, with one exact refusal line
// the discovering parent reads (observeCallerSessionCandidate).
func (app application) runCallerSessionWorker(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) int {
	budget := time.Duration(0)
	if value, err := strconv.ParseUint(inv.options["work-budget-ms"], 10, 64); err == nil {
		budget = min(time.Duration(value)*time.Millisecond, callerSessionBudget)
	}
	deadline := time.Now().Add(budget)
	candidate, layer := callerSessionCoordinates(app.caller.lookup)
	if layer == "" && (candidate == nil || string(candidate.harness) != inv.operands[0]) {
		layer = "environment"
	}
	if layer == "" {
		layer = app.verifiedCallerObservation(ctx, root, *candidate, nil, deadline)
	}
	if layer == "" {
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "warning: caller session not recorded: %s\n", layer)
	return 1
}

// completeCallerBinding is native complete_binding: an explicit bind's own
// verified observation of the caller, fenced to the binding it just made.
func (app application) completeCallerBinding(ctx context.Context, root home.Root, binding core.Binding) string {
	candidate, layer := callerSessionCoordinates(app.caller.lookup)
	if layer != "" {
		return layer
	}
	if candidate == nil {
		return "environment"
	}
	return app.verifiedCallerObservation(ctx, root, *candidate, &binding, time.Now().Add(callerSessionBindBudget))
}

// verifiedCallerObservation is native verified_observation (:347-461) on the
// tmux independent path: the exact ownerless binding of the caller's pane,
// its proved main provider, the provider's own session proof, then the
// shared first-key admission and the driver's start commit. It returns the
// refusal layer, or "" when the session was recorded.
func (app application) verifiedCallerObservation(ctx context.Context, root home.Root, candidate callerSessionCandidate,
	expected *core.Binding, deadline time.Time,
) string {
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	layer := app.callerObservationLayer(ctx, root, candidate, expected, deadline)
	return callerLayerAtDeadline(layer, deadline)
}

func (app application) callerObservationLayer(ctx context.Context, root home.Root, candidate callerSessionCandidate,
	expected *core.Binding, deadline time.Time,
) string {
	harness, session := candidate.harness, candidate.session
	matches := func(pid int) bool { return session.RuntimePID == nil || uint64(*session.RuntimePID) == uint64(pid) }
	switch harness {
	case core.DriverClaude:
		matches = func(pid int) bool {
			return claudeHookPIDMatches(app.caller.lookup, pid) &&
				(session.RuntimePID == nil || uint64(*session.RuntimePID) == uint64(pid))
		}
	case core.DriverCodex:
		// Native CodexCaller observe_direct_host: only an independent host.
		observed, err := (runtime.Observer{Process: process.Runner{}}).ObserveCodexDigestHost(ctx, os.Getpid())
		if err != nil || observed.Kind != runtime.CodexDigestHostIndependent {
			return "main-provider"
		}
		matches = func(pid int) bool { return pid == observed.PID }
	}
	layer := "native-admission"
	_, handled := app.withCallerSessionHost(ctx, root, string(harness), matches,
		func(store ports.Store, current *core.ResumeSnapshot, _ core.EndpointProbe, incarnation core.ProcessIncarnation,
			read func() (*core.ResumeSnapshot, error),
		) output.Report {
			layer = app.commitCallerSession(ctx, root, store, current, incarnation, candidate, expected, deadline, read)
			return hookReport{}
		})
	if handled && layer == "native-admission" {
		// A matched binding whose main provider was not proved.
		return "main-provider"
	}
	return layer
}

func (app application) commitCallerSession(ctx context.Context, root home.Root, store ports.Store, current *core.ResumeSnapshot,
	incarnation core.ProcessIncarnation, candidate callerSessionCandidate, expected *core.Binding, deadline time.Time,
	read func() (*core.ResumeSnapshot, error),
) string {
	binding := *current.PriorBinding
	if expected != nil && !reflect.DeepEqual(binding, *expected) {
		return "binding"
	}
	if layer := verifyCallerSessionProof(ctx, candidate, app.caller.lookup, deadline); layer != "" {
		return layer
	}
	harness, session := candidate.harness, candidate.session.Session
	if time.Now().After(deadline) {
		return "budget"
	}
	previous := livenessUnknown
	if stored := binding.Session.Runtime; stored != nil && *stored == incarnation {
		previous = livenessAlive
	} else if stored != nil {
		previous = observeRuntimeLiveness(ctx, *stored)
	}
	// Native refused_start runs on the stored state before any admission
	// and records its reason as a diagnostic under the same fence.
	if reason, refused := callerStartRefusal(ctx, current, harness, incarnation, previous); refused {
		var recorded bool
		err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
			var err error
			recorded, err = tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{
				Expected: binding, Fence: current.Fence, Driver: harness, ProviderSession: session,
				Refusal: &reason, ObservedAtMs: hookNowMs(),
			})
			return err
		})
		if err != nil || !recorded {
			return "storage"
		}
		return "replacement"
	}
	if canAdmitInitialHookKey(current) {
		// core-codex's shared first-key admission of the proved key.
		current = admitIndependentHookKey(ctx, root, store, current, incarnation, harness, session, read)
		if current == nil {
			return "stale-commit"
		}
		binding = *current.PriorBinding
		previous = livenessAlive
	}
	next, ok := proposeCallerSession(harness, binding.Session, incarnation, session, previous)
	if !ok {
		return "replacement"
	}
	mode := core.ResumeRuntimeDefault
	if harness == core.DriverCodex {
		mode = core.ResumeRuntimeEmbedded
	}
	keep := startedOptions(ctx, root, harness, incarnation, binding)
	var committed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{
			Expected: binding, Fence: current.Fence, Next: next, Driver: harness, Mode: mode,
			ProviderSession: session, ObservedAtMs: hookNowMs(),
		})
		return keep(tx, committed, err)
	})
	switch {
	case errors.Is(err, errHookCommitBudget):
		return "budget"
	case err != nil:
		return "storage"
	case !committed:
		return "stale-commit"
	}
	app.refreshHookPaneBadge(ctx, root, binding)
	noteHookWorkspace(ctx, binding.Server)
	return ""
}

// verifyCallerSessionProof is each driver's caller_session_observation
// proof: Codex's main-thread index, Agy's root conversation and Pi's session
// header. Claude's marker needs none beyond its proved main process.
func verifyCallerSessionProof(ctx context.Context, candidate callerSessionCandidate,
	lookup func(string) (string, bool), deadline time.Time,
) string {
	if candidate.harness == core.DriverClaude {
		return ""
	}
	var userHome string
	var err error
	if candidate.harness == core.DriverCodex {
		if explicit, _ := lookup("CODEX_HOME"); explicit == "" {
			userHome, err = invoke.HomeDir()
		}
	} else {
		userHome, err = processHome()
	}
	if err != nil {
		return "provider-configuration"
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "provider-configuration"
	}
	env := runtime.ProviderEnvironment{Lookup: lookup, Cwd: cwd, Home: userHome}
	switch candidate.harness {
	case core.DriverCodex:
		err = codex.VerifyCallerSessionRoot(ctx, candidate.session, env, deadline, storage.ReadCodexThreadRollout)
	case core.DriverAgy:
		err = agy.VerifyCallerSessionRoot(ctx, candidate.session, env, storage.AgyConversationIsChild)
	case core.DriverName("pi"):
		err = pi.VerifyCallerSessionHeader(candidate.session, env, deadline)
	default:
		return "environment"
	}
	var refusal core.CallerSessionRefusal
	if errors.As(err, &refusal) {
		return string(refusal)
	}
	if err != nil {
		return "provider-configuration"
	}
	return ""
}

// callerLayerAtDeadline is native at_deadline: a probe refusal returned once
// the allowance ran out is the budget; a definitive answer keeps its layer.
func callerLayerAtDeadline(layer string, deadline time.Time) string {
	switch layer {
	case "native-admission", "main-provider", "storage", "stale-commit":
		if !time.Now().Before(deadline) {
			return "budget"
		}
	}
	return layer
}

// runtimeLiveness is native RuntimeLiveness for the stored key's process.
type runtimeLiveness uint8

const (
	livenessUnknown runtimeLiveness = iota
	livenessAlive
	livenessGone
)

// proposeCallerSession is each driver's starting propose for a caller-session
// observation (native drivers/{claude,agy,pi}.rs propose with Started;
// codex/caller_session.rs:56-83, Resumed on a same-runtime turnover).
func proposeCallerSession(harness core.DriverName, state core.BindingSessionState, runtime core.ProcessIncarnation,
	session string, previous runtimeLiveness,
) (core.BindingSessionState, bool) {
	same := state.Runtime != nil && *state.Runtime == runtime
	if state.Runtime != nil && !same && previous != livenessGone &&
		!(previous == livenessAlive && state.LastTransition != nil && *state.LastTransition == string(core.LaunchTransitionEnded)) {
		return core.BindingSessionState{}, false
	}
	if harness == core.DriverCodex && same {
		transition := core.LaunchTransitionStarted
		if state.RuntimeState == "running" && state.ProviderSessionID != nil && *state.ProviderSessionID != session {
			transition = core.LaunchTransitionResumed
		}
		return state.ProposeCodex(runtime, session, transition, true)
	}
	if same && state.RuntimeState == "ended" {
		return core.BindingSessionState{}, false
	}
	return state.Admit(runtime, &session, core.LaunchTransitionStarted)
}

// observeRuntimeLiveness is native observe_runtime_process(...).matches for
// the stored key's process.
func observeRuntimeLiveness(ctx context.Context, stored core.ProcessIncarnation) runtimeLiveness {
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, int(stored.PID))
	if err != nil {
		return livenessUnknown
	}
	switch observed.Match(runtime.Incarnation{PID: int(stored.PID), Start: stored.StartIdentity}) {
	case runtime.Alive:
		return livenessAlive
	case runtime.Gone:
		return livenessGone
	}
	return livenessUnknown
}

// withCallerSessionHost is native verified_lifecycle_caller with
// HostEvidence::Independent: the built-in member or approved external host
// the caller's locators name (observeVerifiedHookCaller), else the exact
// tmux pane, then the shared independent binding and main-process proof.
func (app application) withCallerSessionHost(ctx context.Context, root home.Root, provider string,
	matchesPID func(int) bool, use independentHookUse,
) (output.Report, bool) {
	claim, probe, failure, handled := app.observeVerifiedHookCaller(ctx, root)
	if !handled {
		return app.withIndependentTmuxHook(ctx, root, provider, nil, matchesPID, use)
	}
	if failure != nil {
		return hookReport{}, false
	}
	return app.withIndependentProbe(ctx, root, provider, nil, claim, probe, matchesPID, use, nil)
}

// movableMainInPane is native movable_process's observation
// (provider_hook_command.rs:2131-2145, runtime/evidence.rs:233-261): the
// private main foreground of the pane for this provider. A variable so a unit
// with a synthetic process can state the proof it stands on.
var movableMainInPane = func(ctx context.Context, caller, pane int, provider string) (runtime.Incarnation, error) {
	return (runtime.Observer{Process: process.Runner{}}).MainInPane(ctx, caller, pane, provider)
}

// callerStartRefusal is native refused_start (provider_hook_command.rs
// :2062-2146) for an ownerless independent caller: a different recorded
// driver first, then only a new process needs hand-adoption.
func callerStartRefusal(ctx context.Context, current *core.ResumeSnapshot, harness core.DriverName,
	proc core.ProcessIncarnation, previous runtimeLiveness,
) (ports.StartRefusalReason, bool) {
	binding := *current.PriorBinding
	state := binding.Session
	var recorded *core.DriverName
	if current.Selected != nil {
		recorded = &current.Selected.Driver
	} else if current.PreferredDriver != nil {
		recorded = current.PreferredDriver
	}
	plain := state.PlainProgram != nil
	if !plain && recorded != nil && *recorded != harness {
		return ports.StartRefusalDriverMismatch, true
	}
	keyed := state.Runtime != nil
	if keyed && *state.Runtime == proc {
		return "", false
	}
	if proc.PID == binding.PanePID {
		return ports.StartRefusalPaneProcess, true
	}
	if !plain && keyed && previous == livenessUnknown {
		return ports.StartRefusalPreviousUnknown, true
	}
	ended := state.RuntimeState == "ended" || state.LastTransition != nil && *state.LastTransition == string(core.LaunchTransitionEnded)
	if !plain && keyed && !ended && previous != livenessGone {
		if previous == livenessAlive {
			return ports.StartRefusalPreviousLive, true
		}
		return ports.StartRefusalPreviousUnknown, true
	}
	// movable_process for the candidate key: the private main foreground of
	// the pane, which is this proved process.
	moved, err := movableMainInPane(ctx, int(proc.PID), int(binding.PanePID), string(harness))
	if err != nil || uint64(moved.PID) != proc.PID || moved.Start != proc.StartIdentity {
		return ports.StartRefusalProcessUnverified, true
	}
	return "", false
}
