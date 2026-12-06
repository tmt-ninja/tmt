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
	_, handled := app.withIndependentTmuxHook(ctx, root, string(harness), nil, matches,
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
	state := binding.Session
	if !canAdmitInitialHookKey(current) && (state.ProviderSessionID == nil || *state.ProviderSessionID != session ||
		state.Runtime == nil || *state.Runtime != incarnation) {
		// A turnover or another runtime: native propose's Resumed or
		// replacement start, not yet ported (CLI caller-session handoff).
		return "replacement"
	}
	if time.Now().After(deadline) {
		return "budget"
	}
	current = admitIndependentHookKey(ctx, store, current, incarnation, harness, session, read)
	if current == nil {
		return "stale-commit"
	}
	binding = *current.PriorBinding
	now := hookNowMs()
	var committed bool
	err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
		var err error
		switch harness {
		case core.DriverClaude:
			committed, err = tx.Bindings().ObserveIndependentClaudeStart(ports.IndependentClaudeStart{
				Expected: binding, Fence: current.Fence, Runtime: incarnation, ProviderSession: session, ObservedAtMs: now,
			})
		case core.DriverCodex:
			committed, err = tx.Bindings().ObserveIndependentCodexLifecycle(ports.IndependentCodexLifecycle{
				Expected: binding, Fence: current.Fence, Runtime: incarnation, ProviderSession: session,
				Transition: core.LaunchTransitionStarted, ObservedAtMs: now,
			})
		default:
			// The first-key admission is the whole commit for drivers
			// without an independent start writer.
			committed = true
		}
		return err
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
	userHome, err := invoke.UserHomeDir()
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
