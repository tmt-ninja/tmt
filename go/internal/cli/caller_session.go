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

	"github.com/tmt-ninja/tmt/go/internal/adapters/callersession"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// callerSessionBudget is native caller_session_command.rs BUDGET.
const callerSessionBudget = 500 * time.Millisecond

// callerSessionLayers are native REFUSAL_LAYERS: the only layers a worker
// diagnostic or a cached hint may name.
var callerSessionLayers = []string{
	"environment", "native-admission", "binding", "main-provider", "replacement", "storage", "stale-commit",
	"budget", "worker", "provider-configuration", "provider-index-unavailable", "provider-index-shape",
	"provider-header-unavailable", "provider-header-shape", "provider-not-root",
}

// callerSessionEligible is native main.rs:185-197 learn_session: every
// command except help, version, provider and digest hooks, the hook flusher,
// the reply-notice worker, the request observer, mcp and api. (Help and
// version return before execute.)
func callerSessionEligible(inv invocation) bool {
	if len(inv.path) == 0 {
		return false
	}
	switch inv.path[0] {
	case "help", "version", "__hook", "__digest-hook", "__flush", "__reply-notice-worker", "__request-observer",
		"mcp", "api", "providers", "discover":
		// providers show and discover return early (main.rs:127-138).
		return false
	case "add":
		// The guarded add returns early too (main.rs:139-142).
		return !inv.has("expect")
	case "workspace":
		// workspace_snapshot_command.rs:18-27 eligible (main.rs:132-135).
		if len(inv.path) > 1 {
			switch inv.path[1] {
			case "show", "restore", "save", "ls", "rm":
				return false
			}
		}
	}
	return true
}

// callerSessionHarnesses are the harnesses whose worker this build ports;
// another marker schedules nothing, so no hint is cached for it.
var callerSessionHarnesses = map[string]bool{"claude": true}

// observeCallerSession is native caller_session_command::observe, after the
// user's result is flushed: optional, bounded, and silent unless
// TMT_CALLER_SESSION_DEBUG=1.
func (app application) observeCallerSession(ctx context.Context, root home.Root, stdout io.Writer) {
	if flusher, ok := stdout.(interface{ Flush() error }); ok {
		_ = flusher.Flush()
	}
	marker, refusal := callersession.SelectMarker(app.caller.lookup)
	if refusal != "" {
		debugCallerSessionRefusal(refusal)
		return
	}
	if marker == nil || !callerSessionHarnesses[marker.Harness] {
		return
	}
	deadline := time.Now().Add(callerSessionBudget)
	if layer := app.scheduleCallerSession(ctx, root, *marker, deadline); layer != "" {
		debugCallerSessionRefusal(layer)
	}
}

func (app application) scheduleCallerSession(ctx context.Context, root home.Root, marker callersession.Marker, deadline time.Time) string {
	observed, err := storage.ObservesProviderSession(ctx, root, marker.Harness, marker.Coordinates.Session)
	if err != nil {
		return "storage"
	}
	if observed {
		// Stored correlation only: no process or provider-file read.
		return ""
	}
	locators := callerSessionLocators(app.caller.lookup)
	if len(locators) == 0 {
		return "binding"
	}
	binding, err := storage.CallerSessionBinding(ctx, root, locators)
	if err != nil {
		return "storage"
	}
	if binding == nil {
		return "binding"
	}
	key := callersession.BindingKey(marker.Harness, marker.Coordinates, *binding)
	refusals := callersession.InDirectory(root.Dir)
	now := uint64(time.Now().UnixMilli())
	if layer, ok := refusals.Lookup(key, now); ok && knownCallerSessionLayer(layer) {
		return layer
	}
	remaining := time.Until(deadline).Milliseconds()
	if remaining <= 0 {
		return "budget"
	}
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return "worker"
	}
	workCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	out, err := (process.Runner{}).Run(workCtx, ports.ProcessSpec{
		Path: executable, Args: []string{"__hook", marker.Harness, "--worker", "--caller-session",
			"--work-budget-ms", strconv.FormatInt(remaining, 10)},
		Env: os.Environ(), Timeout: time.Until(deadline), MaxOut: 256,
	})
	if err == nil && out.ExitCode == 0 {
		return ""
	}
	// The stored session is the outcome, not the worker's exit.
	if recorded, readErr := storage.ObservesProviderSession(ctx, root, marker.Harness, marker.Coordinates.Session); readErr == nil && recorded {
		return ""
	}
	layer := "worker"
	if errors.Is(err, context.DeadlineExceeded) || workCtx.Err() != nil {
		layer = "budget"
	}
	for _, known := range callerSessionLayers {
		if string(out.Stderr) == "warning: caller session not recorded: "+known+"\n" {
			layer = known
		}
	}
	refusals.Remember(key, layer, now)
	return layer
}

func knownCallerSessionLayer(layer string) bool {
	for _, known := range callerSessionLayers {
		if known == layer {
			return true
		}
	}
	return false
}

// callerSessionLocators is native CallerEnvironment::pane_locators for a
// tmux caller: TMUX_PANE with the socket TMUX selects, or none when TMUX
// is set but unreadable. (External and built-in host locators are a
// recorded gap.)
func callerSessionLocators(lookup func(string) (string, bool)) []storage.PaneLocator {
	pane, _ := lookup("TMUX_PANE")
	if !validCallerPane(pane) {
		return nil
	}
	tmux, _ := lookup("TMUX")
	if tmux == "" {
		return []storage.PaneLocator{{Host: "tmux", Pane: pane}}
	}
	socket, _, _, ok := parseTmuxClaim(tmux)
	if !ok {
		return nil
	}
	return []storage.PaneLocator{{Host: "tmux", Pane: pane, Socket: &socket}}
}

func debugCallerSessionRefusal(layer string) {
	if invoke.Getenv("TMT_CALLER_SESSION_DEBUG") != "1" {
		return
	}
	_ = clistyle.WriteWarning(os.Stderr, outputTerminal(os.Stderr), "caller session not recorded: "+layer, "")
}

// runCallerSessionWorker is native caller_session_command::worker: one
// verified observation within min(budget, 500 ms). A refusal prints exactly
// 'warning: caller session not recorded: <layer>' and exits 1.
func (app application) runCallerSessionWorker(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) int {
	budget := time.Duration(0)
	if value, err := strconv.ParseUint(inv.options["work-budget-ms"], 10, 64); err == nil {
		budget = time.Duration(min(value, uint64(callerSessionBudget.Milliseconds()))) * time.Millisecond
	}
	deadline := time.Now().Add(budget)
	layer := "environment"
	marker, refusal := callersession.SelectMarker(app.caller.lookup)
	if refusal == "" && marker != nil && marker.Harness == inv.operands[0] && callerSessionHarnesses[marker.Harness] {
		workCtx, cancel := context.WithDeadline(ctx, deadline)
		layer = callerSessionAtDeadline(app.verifiedClaudeSession(workCtx, root, *marker, deadline), deadline)
		cancel()
	} else if refusal != "" {
		layer = refusal
	}
	if layer == "" {
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "warning: caller session not recorded: %s\n", layer)
	return 1
}

// callerSessionAtDeadline is native at_deadline: a probe refusal returned
// once the allowance has run out is the budget.
func callerSessionAtDeadline(layer string, deadline time.Time) string {
	switch layer {
	case "native-admission", "main-provider", "storage", "stale-commit":
		if !time.Now().Before(deadline) {
			return "budget"
		}
	}
	return layer
}

// verifiedClaudeSession is native verified_observation for Claude, whose
// caller_session_observation is a synthetic Started event: the exact tmux
// caller is verified, its binding is Active, the pane's main Claude is this
// process's provider and CLAUDE_PID, and the session is admitted and
// committed as an independent start.
func (app application) verifiedClaudeSession(ctx context.Context, root home.Root, marker callersession.Marker, deadline time.Time) string {
	claim, probe, failure, _ := app.caller.observeHookCaller(ctx)
	if failure != nil || probe.State != core.EndpointProbeLive || probe.Server.Host != "tmux" ||
		len(probe.Panes) != 1 || probe.Panes[0].ID != claim.pane.PaneID {
		return "native-admission"
	}
	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return "storage"
		}
		defer current.Close()
		store = current
	}
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	read := func() (*core.ResumeSnapshot, error) {
		var snapshot *core.ResumeSnapshot
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			binding, err := tx.Bindings().FindByEndpoint(key)
			if err != nil || binding == nil || binding.Session.LaunchOwner != nil {
				return err
			}
			current, err := tx.Bindings().ReadResume(binding.IdentityID)
			if err != nil || current == nil || !reflect.DeepEqual(current.PriorBinding, binding) {
				return err
			}
			snapshot = current
			return nil
		})
		return snapshot, err
	}
	current, err := read()
	if err != nil {
		return "storage"
	}
	if current == nil {
		// verified_lifecycle_caller found no bound caller (Unobserved or
		// Unbound): not Caller::Bound is native-admission.
		return "native-admission"
	}
	main, err := (runtime.Observer{Process: process.Runner{}}).MainInPane(ctx, os.Getpid(), int(probe.Panes[0].PID), "claude")
	// provider_hook_command.rs verified_caller (independent host): no
	// provider beneath the pane, or one other than CLAUDE_PID, is
	// CallerProbeFailure::Process, which verified_observation reports as
	// native-admission. Its later observe_main_caller re-reads the same main
	// process, so main-provider is not reached here.
	if err != nil || !main.Valid() || marker.Coordinates.RuntimePID == nil || main.PID != int(*marker.Coordinates.RuntimePID) {
		return "native-admission"
	}
	incarnation := core.ProcessIncarnation{PID: uint64(main.PID), StartIdentity: main.Start}
	// verified_observation then requires the bound caller's binding Active.
	if state, _ := core.EvaluateBinding(current.Identity, current.PriorBinding, probe); state != core.BindingActive {
		return "binding"
	}
	if canAdmitInitialHookKey(current) {
		current = admitIndependentHookKey(ctx, store, current, incarnation, core.DriverClaude, marker.Coordinates.Session, read)
		if current == nil {
			return "replacement"
		}
	}
	binding := *current.PriorBinding
	state := binding.Session
	if state.PlainProgram != nil || state.Runtime == nil || *state.Runtime != incarnation ||
		state.ProviderSessionID == nil || *state.ProviderSessionID != marker.Coordinates.Session {
		return "replacement"
	}
	if !time.Now().Before(deadline) {
		return "budget"
	}
	var committed bool
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().ObserveIndependentClaudeStart(ports.IndependentClaudeStart{
			Expected: binding, Fence: current.Fence, Runtime: incarnation, ProviderSession: marker.Coordinates.Session,
			ObservedAtMs: uint64(time.Now().UnixMilli()),
		})
		return err
	})
	switch {
	case err != nil:
		return "storage"
	case !committed:
		return "stale-commit"
	}
	return ""
}
