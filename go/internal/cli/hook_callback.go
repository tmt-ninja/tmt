package cli

import (
	"context"
	"encoding/json/v2"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// hookLaunchEnv is native session_learning.rs ENVIRONMENT in the
// nativecompat build, so either runtime's hooks read the other's launches.
const hookLaunchEnv = flavor.EnvLaunchObservation
const hookBudget = 2 * time.Second

type hookCoordinates struct {
	IdentityID   core.IdentityID
	BindingID    core.BindingID
	Owner        core.ProcessIncarnation
	StartupInput bool
}

// hookLaunchWire is native runtime/hook_protocol.rs HookLaunch: the field
// order and names serde writes, deny_unknown_fields, startup_input only
// when true.
type hookLaunchWire struct {
	IdentityID   string `json:"identity_id"`
	BindingID    string `json:"binding_id"`
	OwnerPID     uint64 `json:"owner_pid"`
	OwnerStart   string `json:"owner_start"`
	StartupInput bool   `json:"startup_input,omitzero"`
}

func (launch hookCoordinates) MarshalJSON() ([]byte, error) {
	return json.Marshal(hookLaunchWire{IdentityID: string(launch.IdentityID), BindingID: string(launch.BindingID),
		OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity, StartupInput: launch.StartupInput})
}

// decodeHookCoordinates is native SessionLearning::capture: at most 1024
// bytes of HookLaunch with canonical ids and a valid owner.
func decodeHookCoordinates(value string) (hookCoordinates, bool) {
	var wire hookLaunchWire
	if len(value) == 0 || len(value) > 1024 || json.Unmarshal([]byte(value), &wire, json.RejectUnknownMembers(true)) != nil {
		return hookCoordinates{}, false
	}
	launch := hookCoordinates{IdentityID: core.IdentityID(wire.IdentityID), BindingID: core.BindingID(wire.BindingID),
		Owner: core.ProcessIncarnation{PID: wire.OwnerPID, StartIdentity: wire.OwnerStart}, StartupInput: wire.StartupInput}
	return launch, canonicalHookID(wire.IdentityID) && canonicalHookID(wire.BindingID) && validScopeOwner(launch.Owner)
}

// validScopeOwner is native HookLaunch::valid's owner (endpoint.rs
// ProcessIncarnation::new): a JS-safe positive pid and an opaque start token
// of 1 to 256 bytes, not blank, without control characters. The token's
// format is proved later against the live owner, never here.
func validScopeOwner(owner core.ProcessIncarnation) bool {
	start := owner.StartIdentity
	return owner.PID > 0 && owner.PID <= 1<<53-1 && len(start) >= 1 && len(start) <= 256 &&
		strings.TrimSpace(start) != "" && !strings.ContainsFunc(start, unicode.IsControl)
}

// canonicalHookID is native dispatch.rs canonical_id: a lowercase hyphenated
// UUID of any version that is not nil.
func canonicalHookID(value string) bool {
	if len(value) != 36 || value == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// openExistingHookStore keeps native's writer reserve and never creates or
// migrates storage. Capture preparation itself uses its separate zero-wait read.
// Callers must supply a deadline so the store wait leaves the writer reserve; without one, no store is opened.
func openExistingHookStore(ctx context.Context, root home.Root) (*storage.Storage, error) {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return nil, nil
	}
	wait := min(500*time.Millisecond, time.Until(deadline)-hookCommitReserve)
	if wait <= 0 {
		return nil, nil
	}
	return storage.OpenExistingCapture(ctx, root, wait)
}

// Provider callbacks have a silent success result so they never veto a turn.
// A verified starting callback carries its encoded SessionStart context.
type hookReport struct{ context string }

func (r hookReport) Human(w io.Writer) error {
	if r.context == "" {
		return nil
	}
	_, err := io.WriteString(w, r.context)
	return err
}
func (hookReport) JSON() any                  { return struct{}{} }
func (hookReport) HumanStream() output.Stream { return output.Stdout }
func (hookReport) ExitStatus() int            { return 0 }

func (app application) runHook(ctx context.Context, root home.Root, inv invocation) output.Report {
	return app.observeHook(ctx, root, inv, false).report
}

// hookRun is one callback's provider-facing report plus native execute's
// Observation evidence: the admitted server, a silent turn-end Err, and the
// parent's publication deadline for its advisory capture.
type hookRun struct {
	report       output.Report
	workspace    *core.ServerEvidence
	started      core.IdentityID
	failed       bool
	turnEnd      bool
	publication  time.Time
	writeFailure string
}

// observeHook is native execute up to its result. A worker (native
// `__hook P --worker`) uses hook_worker_duration from the start with no
// parent reserve; the parent keeps its in-process observation (Go-only).
func (app application) observeHook(ctx context.Context, root home.Root, inv invocation, worker bool) hookRun {
	// Native provider_hook_command.rs:57 starts the budget at the top of
	// execute, after argument parsing; hookStarted only overrides it in tests.
	started := app.hookStarted
	if started.IsZero() {
		started = time.Now()
	}
	if len(inv.operands) != 1 || app.caller.lookup == nil || app.stdin == nil {
		return hookRun{report: hookReport{}}
	}
	provider := inv.operands[0]
	if provider != "claude" && provider != "codex" && provider != "pi" && provider != "agy" {
		return hookRun{report: hookReport{}}
	}
	raw, _ := app.caller.lookup(hookLaunchEnv)
	launch, ok := decodeHookCoordinates(raw)
	if raw != "" && !ok {
		if provider == "agy" {
			return hookRun{report: hookReport{context: "{}"}}
		}
		if provider == "pi" {
			return hookRun{report: piHookReport{unavailable: true}}
		}
		return hookRun{report: hookReport{}}
	}
	codexChannel := provider == "codex" && codexChannelHook(app.caller.lookup)
	deadline := hookWorkDeadline(started, codexChannel)
	publication := deadline.Add(hookParentReserve)
	if worker {
		deadline = started.Add(hookWorkerDuration(inv.options["work-budget-ms"]))
		publication = deadline
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	ctx, budget := withHookBudget(ctx)
	budget.provider = core.DriverName(provider)
	const limit = 64 * 1024
	body, err := process.ReadInputStdinFor(app.stdin, limit, time.Until(deadline))
	if ctx.Err() != nil {
		return hookRun{report: app.hookFailed(provider, nil, true), failed: true}
	}
	if err == nil {
		var failure *output.Failure
		root, failure = app.callbackRoot(root)
		if failure != nil {
			// Native provider_hook_command.rs:184–215 keeps discovery failure
			// provider-facing and reports failure only from the internal worker.
			return hookRun{report: app.hookFailed(provider, body, ctx.Err() != nil), failed: true,
				turnEnd: hookTurnEnd(provider, body), publication: publication}
		}
	}
	var report output.Report
	if err == nil && codexChannel && !worker {
		// Native channel_hooks::wait_for_admission runs in the parent.
		// Both locators are present here, and Store::read rejects an invalid
		// binding UUID before looking for a record.
		if binding, _ := app.caller.lookup(codexChannelBindingEnv); !channel.ValidCodexAdmissionBinding(binding) {
			if event, decoded := codex.DecodeLifecycleHook(body); decoded && event.Transition != codex.HookEnded {
				report = codexHookReport{}
			} else if codex.IsChannelAdmissionPromptOrTurnEnd(body) {
				report = app.hookFailed(provider, body, false)
			}
		}
	}
	if report == nil && err == nil && provider == "claude" {
		// Only a waiting session needs a tool completion or idle notification.
		if activity, decoded := claude.DecodeActivity(body); decoded && (activity.Kind == ports.ClaudeToolFinished || activity.Kind == ports.ClaudeIdlePrompt) && !storage.HasWaitingClaudeToolSession(ctx, root, activity.Session) {
			report = hookReport{}
		}
	}
	if report == nil {
		// Only the event's own handling shares the store, not what follows it.
		dispatch := app
		if err == nil && !codexChannel {
			session, start := hookSession(core.DriverName(provider), body)
			if provider == "agy" && app.indexedAgyChild(ctx, session) {
				return hookRun{report: hookReport{context: "{}"}, turnEnd: hookTurnEnd(provider, body), publication: publication}
			}
			// Every open checks the whole migration history. An Agy prompt is
			// learned, staged and admitted in one callback, which another
			// writer can leave little time for: it opens the store once.
			if provider == "agy" && session != "" && app.store == nil {
				if store, err := openExistingHookStore(ctx, root); err == nil && store != nil {
					defer store.Close()
					dispatch.store = store
				}
			}
			launch, ok = dispatch.learnHookSession(ctx, root, provider, body, session, start, launch, ok)
			app.caller = dispatch.caller
		}
		budget.payload = body
		report = dispatch.dispatchHook(ctx, root, inv, provider, body, err, launch, ok)
	}
	run := hookRun{report: report, workspace: budget.workspace, started: budget.started, failed: budget.failed || hookReportFailed(report),
		turnEnd: hookTurnEnd(provider, body), publication: publication, writeFailure: budget.writeFailure}
	// Native kills its worker at the work deadline (Reason::BudgetTimeout); a
	// result that arrives later is discarded for the provider's failure output.
	spent := !time.Now().Before(deadline)
	// What was committed before that is still a member to save.
	if spent || budget.refused {
		run.report, run.failed = app.hookFailed(provider, body, spent), true
	}
	delivery, stopDelivery := context.WithDeadline(context.WithoutCancel(ctx), publication)
	run = app.settleStartText(delivery, provider, body, budget, run)
	stopDelivery()
	if run.turnEnd && !run.failed {
		ended, _ := hookSession(core.DriverName(provider), body)
		app.continueWaitingOperations(ctx, root, ended)
	}
	// The result is settled: nothing below may discard a recorded reminder.
	run.report = budget.finishCompactStart(ctx, run.report, run.failed)
	if run.failed && ok {
		// Native execute (provider_hook_command.rs:150-162) runs learning.fail
		// for every failed callback with a launch scope, within the diagnostic
		// deadline after the work deadline; a parent reports a diagnostic it
		// could not save before the callback's own output.
		diagnostic, stop := context.WithDeadline(context.WithoutCancel(ctx), publication)
		if err := recordHookLearningFailure(diagnostic, root, provider, launch, body, spent); err != nil && !worker {
			run.report = hookLearningUnsaved{run.report}
		}
		stop()
	}
	return run
}

func (app application) dispatchHook(ctx context.Context, root home.Root, inv invocation, provider string, body []byte,
	err error, launch hookCoordinates, ok bool,
) output.Report {
	if err != nil {
		if provider == "pi" {
			return piHookReport{unavailable: true}
		}
		if provider == "codex" {
			return codexHookReport{}
		}
		if provider == "claude" {
			// Native execute: an unreadable input is Err.
			return app.hookFailed(provider, nil, false)
		}
		return hookReport{}
	}
	if provider == "agy" {
		var scope *hookCoordinates
		if ok {
			scope = &launch
		}
		return app.runAgyHook(ctx, root, body, scope, inv.has("activity-only"))
	}
	if provider == "pi" {
		var scope *hookCoordinates
		if ok {
			scope = &launch
		}
		return app.runPiHook(ctx, root, body, scope, inv.has("activity-only"))
	}
	if provider == "codex" {
		if !ok && !inv.has("activity-only") {
			if prompt, decoded := codex.DecodeIndependentPrompt(body); decoded {
				if report, handled := app.runIndependentCodexPrompt(ctx, root, prompt); handled {
					return report
				}
			}
		}
		var scope *hookCoordinates
		if ok {
			scope = &launch
		}
		if activity, decoded := codex.DecodeActivityHook(body); decoded {
			// Native observe_turn takes a correlated Interrupt as a turn end,
			// queued like Stop (provider_hook_command.rs:236-240).
			if scope == nil && !inv.has("activity-only") && activity.Kind != codex.HookTurnStarted &&
				app.observeIndependentCodexStop(ctx, root, activity) {
				return hookReport{}
			}
			return app.runCodexActivity(ctx, root, scope, activity, inv.has("activity-only"))
		}
		// Native observe_turn: a Stop with no activity event still queues its
		// consented usage follow-up, as a usage-only event (:513-521, :556-560).
		// A launched Stop takes the launch's proved evidence, an
		// independent one the caller's.
		if !inv.has("activity-only") {
			if session, transcript, decoded := codex.DecodeTurnlessStop(body); decoded {
				if scope == nil {
					app.observeIndependentCodexUsageStop(ctx, root, session, transcript)
				} else {
					app.observeLaunchedCodexUsageStop(ctx, root, scope, session, transcript)
				}
				return hookReport{}
			}
		}
		return app.runCodexLifecycle(ctx, root, body, scope)
	}
	if stop, decoded := claude.DecodeStop(body); decoded {
		var scope *core.HookCaptureLaunch
		if ok {
			scope = &core.HookCaptureLaunch{IdentityID: launch.IdentityID, BindingID: launch.BindingID,
				OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity, StartupInput: launch.StartupInput}
		}
		app.observeClaudeStop(ctx, root, stop, scope, inv.has("activity-only"))
		return hookReport{}
	}
	// Native provider_hook_command.rs :1538-1552: an approval prompt or a
	// finished tool is observed as activity, for an activity-only hook too.
	if activity, decoded := claude.DecodeActivity(body); decoded {
		var scope *hookCoordinates
		if ok {
			scope = &launch
		}
		return app.runClaudeActivity(ctx, root, activity, scope)
	}
	promptSession := claude.PromptSession(body)
	prompt := promptSession != ""
	lifecycle, decoded := claude.DecodeLifecycle(body)
	// Native observe: a payload no turn, prompt, activity or lifecycle decoder
	// admits is Err. An activity event its decoder does not admit (another
	// tool's PreToolUse, a subagent's event) stays silent.
	if !prompt && !decoded && !claude.IsActivityEvent(body) {
		return app.hookFailed("claude", body, false)
	}
	ending := decoded && !lifecycle.Starting
	if !ok && prompt && !inv.has("activity-only") {
		return app.runIndependentClaudePrompt(ctx, root, body, promptSession)
	}
	if !ok && decoded && !inv.has("activity-only") {
		if lifecycle.Starting && lifecycle.Transition == core.LaunchTransitionCompacted && claude.IsStartupHook(body) {
			var reported struct {
				Model *string `json:"model"`
			}
			if json.Unmarshal(body, &reported) == nil {
				if report, handled := app.runIndependentCompaction(ctx, root, core.DriverClaude,
					core.ResumeRuntimeDefault, lifecycle.Session, reported.Model, nil); handled {
					return report
				}
			}
		}
		if lifecycle.Starting && lifecycle.Transition == core.LaunchTransitionResumed {
			var declined bool
			refused := app.hookFailed("claude", body, false)
			report, handled := app.withIndependentHostHook(ctx, root, "claude", nil,
				func(pid int) bool { return claudeHookPIDMatches(app.caller.lookup, pid) },
				app.independentResumedFirstKey(ctx, root, core.DriverClaude, core.ResumeRuntimeDefault,
					lifecycle.Session, claude.StartupModel(body), &declined, refused),
				refused, &independentStart{driver: core.DriverClaude, session: lifecycle.Session, refused: refused})
			if handled && !declined {
				return report
			}
		}
		session, model := claude.IndependentStartup(body)
		// Native observes every end, a clear or resume end included, and a
		// clear start of the same process (drivers/claude.rs:71-81, :111-128).
		clearStart := lifecycle.Starting && lifecycle.Transition == core.LaunchTransitionCleared
		if clearStart {
			model = claude.StartupModel(body)
		}
		if session != "" || !lifecycle.Starting || clearStart {
			if report, handled := app.runIndependentClaudeLifecycle(ctx, root, body, lifecycle, model); handled {
				return report
			}
		}
	}
	if !ok && !inv.has("activity-only") && claude.IsStartupHook(body) {
		var session string
		if decoded && lifecycle.Starting {
			session = lifecycle.Session
		}
		ordinaryStartup := decoded && lifecycle.Starting && lifecycle.Transition == core.LaunchTransitionStarted
		context, failed, rebound := app.unboundStartContext(ctx, root, "claude", nil, session, ordinaryStartup)
		if failed {
			return app.hookFailed("claude", body, false)
		}
		if rebound != nil {
			// Native continues the rebound caller as Bound: the ordinary
			// independent start admission now finds the binding.
			_, model := claude.IndependentStartup(body)
			if report, handled := app.runIndependentClaudeLifecycle(ctx, root, body, lifecycle, model); handled {
				return report
			}
			return hookReport{}
		}
		return hookReport{context: context}
	}
	if !ok || inv.has("activity-only") || !prompt && !ending && !claude.IsStartupHook(body) {
		return hookReport{}
	}
	claim, probe, failure, builtin := app.observeVerifiedHookCaller(ctx, root)
	if builtin && failure != nil {
		// Native for_verified_caller refuses a built-in, external or nested
		// caller it cannot verify: execute's Err writes the unavailable line.
		return app.hookFailed("claude", body, false)
	}
	if !builtin {
		claim, probe, failure = app.caller.observeHook(ctx)
	}
	if failure != nil {
		return hookReport{}
	}

	store := app.store
	if store == nil {
		current, err := openExistingHookStore(ctx, root)
		if err != nil || current == nil {
			return hookReport{}
		}
		defer current.Close()
		store = current
	}
	app.drainProviderSnapshot(ctx, root, store)
	capture, ok := readHookCapture(ctx, store, &launch, claim, probe)
	if !ok {
		return hookReport{}
	}
	observer := runtime.Observer{Process: process.Runner{}}
	if !hookCommitAllowed(ctx) {
		return hookReport{}
	}
	if prompt {
		target := managedPromptTarget{capture.Binding, capture.Probe, core.DriverClaude, promptSession}
		var observation *ports.DigestPromptObservation
		if awaitingManagedPrompt(capture.Binding, &launch) {
			main, err := claude.ProveAwaitingPromptRuntime(ctx, capture, observer)
			if err != nil {
				return app.hookFailed("claude", body, false)
			}
			if main.PID == 0 {
				return hookReport{}
			}
			binding, err := app.continueManagedPrompt(ctx, root, store, target, main, capture.ObservedAtMs,
				"default", ports.BindingRepo.ContinueClaudeSession)
			if err != nil {
				return app.hookFailed("claude", body, false)
			}
			if binding == nil {
				return hookReport{}
			}
			target.binding = *binding
			observation = &ports.DigestPromptObservation{Expected: *binding, Owner: capture.Owner,
				Runtime: main, ProviderSession: promptSession, ObservedAtMs: capture.ObservedAtMs}
		} else {
			var err error
			observation, err = claude.ProveDigestPrompt(ctx, body, capture, observer)
			if err != nil || observation == nil {
				return hookReport{}
			}
		}
		observation.Prompt = claude.PromptText(body)
		text, admitted, err := commitManagedPrompt(ctx, store, target, observation.Prompt,
			func() (string, error) {
				text, err := renderPromptBoundary(ctx, root, store, target, observation.Prompt, &observation.KeepOwner)
				if err == nil {
					observation.Usage = promptUsageSample(ctx, root, store, target.binding, core.DriverClaude, promptSession,
						promptTranscript(body), observation.Prompt != nil, claude.CollectQueuedUsage, claude.CollectStoredUsage)
				}
				return text, err
			},
			func(repo ports.BindingRepo) (bool, error) { return repo.ObserveDigestPrompt(*observation) })
		if err != nil {
			return app.hookFailed("claude", body, false)
		}
		if admitted {
			noteHookWorkspace(ctx, capture.Binding.Server)
		}
		return hookReport{context: text}
	} else if ending {
		// Native observe_bound_lifecycle_event: a refused or failed commit is
		// Err; a committed end refreshes the badge and names its server.
		committed, err := claude.ObserveEnd(ctx, lifecycle, capture, observer, store)
		if err != nil {
			return app.hookFailed("claude", body, false)
		}
		if committed {
			app.refreshHookPaneBadge(ctx, root, capture.Binding)
			noteHookWorkspace(ctx, capture.Binding.Server)
		}
		return hookReport{}
	}
	var diagnosticCtx context.Context
	debug, _ := app.caller.lookup("TMT_HOOK_DEBUG")
	capture.AdmittedWriteContext = func(ctx context.Context) context.Context {
		if debug == "1" {
			diagnosticCtx = storage.WithHookWritePhase(ctx)
			return diagnosticCtx
		}
		return ctx
	}
	// Another writer can still own the store after a successful read. No later
	// event repeats a start, so it waits as long as the work budget allows.
	committed, err := claude.AdmitStartup(storage.WithHookWriterReserve(ctx, hookCommitReserve), body, capture, observer, store)
	if err != nil {
		if diagnosticCtx != nil {
			noteHookWriteFailure(diagnosticCtx, err)
		}
		return app.hookFailed("claude", body, false)
	}
	if committed {
		noteHookWorkspace(ctx, capture.Binding.Server)
		context, available := claudeStartContext(ctx, root, store, capture, lifecycle.Transition == core.LaunchTransitionCompacted)
		app.refreshHookPaneBadge(ctx, root, capture.Binding)
		rememberClaudeStartupSource(ctx, root, store, body, capture)
		if !available {
			return codexHookReport{}
		}
		return hookReport{context: context}
	}
	return hookReport{}
}

// runIndependentCompaction reuses the ordinary caller proof, then keeps the
// exact running key through the writer and both context reads. The provider
// event, not a prior transition in storage, requests the notes reminder.
func (app application) runIndependentCompaction(ctx context.Context, root home.Root, driver core.DriverName,
	mode core.ResumeRuntimeMode, session string, model *string, attributed *runtime.CodexDigestHostEvidence,
) (output.Report, bool) {
	use := func(store ports.Store, current *core.ResumeSnapshot, probe core.EndpointProbe,
		runtime core.ProcessIncarnation, _ func() (*core.ResumeSnapshot, error),
	) output.Report {
		binding := *current.PriorBinding
		state := binding.Session
		if state.RuntimeState != "running" || !matchesIndependentSession(current, runtime, driver, mode) ||
			*state.ProviderSessionID != session {
			return hookReport{}
		}
		next, ok := state.Transition(runtime, &session, core.LaunchTransitionCompacted, nil)
		if !ok {
			return app.hookFailed(string(driver), nil, false)
		}
		next.StartRefusal = nil
		var committed bool
		err := hookCommit(ctx, store, func(tx ports.StoreTx) error {
			var err error
			committed, err = tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{
				Expected: binding, Fence: current.Fence, Next: next, Driver: driver, Mode: mode,
				ProviderSession: session, Model: model, ObservedAtMs: hookNowMs(),
			})
			return oweStartText(tx, binding.ID, runtime, committed, err)
		})
		if err != nil || !committed {
			return app.hookFailed(string(driver), nil, false)
		}
		text, available := hookStartContextTextWithSession(ctx, root, binding, session, probe, true, &next)
		if !available {
			return app.hookFailed(string(driver), nil, false)
		}
		app.refreshHookPaneBadge(ctx, root, binding)
		noteHookWorkspace(ctx, binding.Server)
		return hookReport{context: encodeHookContext(text)}
	}
	observe := app.withIndependentClaude
	if driver == core.DriverCodex {
		observe = app.withIndependentCodex
		if attributed != nil {
			return app.withAttributedIndependentCodex(ctx, root, nil, attributed.PID, use, nil)
		}
	}
	return observe(ctx, root, nil, use)
}

// Match the native hook supervisor's publication reserve. A cosmetic refresh
// uses only the remaining callback budget and cannot delay the hook result.
func (app application) refreshHookPaneBadge(ctx context.Context, root home.Root, binding core.Binding) {
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return
	}
	cosmetic, cancel := context.WithDeadline(ctx, deadline.Add(-100*time.Millisecond))
	defer cancel()
	app.refreshRuntimePaneBadge(cosmetic, root, binding, false)
}

func readHookCapture(ctx context.Context, store ports.Store, launch *hookCoordinates, claim callerClaim,
	probe core.EndpointProbe,
) (claude.StartupCapture, bool) {
	capture, err := loadHookCapture(ctx, store, launch, claim, probe)
	return capture, err == nil && capture.Binding.ID != ""
}

func loadHookCapture(ctx context.Context, store ports.Store, launch *hookCoordinates, claim callerClaim,
	probe core.EndpointProbe,
) (claude.StartupCapture, error) {
	capture, selection, _, err := selectHookCapture(ctx, store, launch, claim, probe, false, nil)
	if selection == hookCaptureNoOwner || selection == hookCaptureConflictingCoordinates {
		return claude.StartupCapture{}, err
	}
	return capture, err
}

type hookCaptureSelection uint8

const (
	hookCaptureNoBinding hookCaptureSelection = iota + 1
	hookCaptureNoOwner
	hookCaptureConflictingCoordinates
	hookCaptureWrongBinding
	hookCaptureBindingRefusalNeedsCaller
	hookCaptureInactiveBindingNeedsCaller
)

// selectHookCapture keeps exact misses distinct from incomplete storage data.
func selectHookCapture(ctx context.Context, store ports.Store, launch *hookCoordinates, claim callerClaim,
	probe core.EndpointProbe, readRemembered bool, readAwaiting func(claude.StartupCapture) bool,
) (claude.StartupCapture, hookCaptureSelection, *core.ResumeSnapshot, error) {
	key := core.EndpointKey{Host: probe.Server.Host, ServerID: probe.Server.ID, PaneID: claim.pane.PaneID}
	var capture claude.StartupCapture
	var selection hookCaptureSelection
	var remembered *core.ResumeSnapshot
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		binding, err := repo.FindByEndpoint(key)
		if err != nil {
			return err
		}
		if binding == nil {
			selection = hookCaptureNoBinding
			return nil
		}
		if binding.EndpointKey() != key {
			return nil
		}
		identity, err := tx.Identities().FindByID(binding.IdentityID)
		if err != nil || identity == nil || identity.ID != binding.IdentityID {
			return err
		}
		storedOwner := binding.Session.LaunchOwner
		proveRefusalCaller := readRemembered && probe.Server.Host == "tmux"
		wrongBinding := launch != nil && (binding.ID != launch.BindingID || binding.IdentityID != launch.IdentityID)
		wrongOwner := proveRefusalCaller && launch != nil && (storedOwner == nil || *storedOwner != launch.Owner)
		missingOwner := launch == nil && storedOwner == nil
		if !readRemembered && (missingOwner || wrongBinding) {
			capture = claude.StartupCapture{Identity: *identity, Binding: *binding, Probe: probe}
			selection = hookCaptureNoOwner
			if wrongBinding {
				selection = hookCaptureConflictingCoordinates
			}
			return nil
		}
		if wrongBinding || wrongOwner || missingOwner {
			selection = hookCaptureWrongBinding
			if proveRefusalCaller {
				capture = claude.StartupCapture{Identity: *identity, Binding: *binding, Probe: probe}
				selection = hookCaptureBindingRefusalNeedsCaller
			}
			return nil
		}
		if proveRefusalCaller && digestInactiveBinding(*binding) {
			capture = claude.StartupCapture{Identity: *identity, Binding: *binding, Probe: probe}
			selection = hookCaptureInactiveBindingNeedsCaller
			return nil
		}
		var owner core.ProcessIncarnation
		var startupInput bool
		if launch != nil {
			owner, startupInput = launch.Owner, launch.StartupInput
		} else {
			owner = *storedOwner
		}
		capture = claude.StartupCapture{Identity: *identity, Binding: *binding, Probe: probe,
			Owner: owner, StartupInput: startupInput, ObservedAtMs: uint64(time.Now().UnixMilli())}
		if readRemembered || readAwaiting != nil && readAwaiting(capture) {
			remembered, err = repo.ReadResume(identity.ID)
			return err
		}
		return nil
	})
	return capture, selection, remembered, err
}

// claudeStartContext is native's post-commit context for a committed Claude
// start (provider_hook_command.rs 1808-1975): it renders the binding as the
// commit left it and rechecks that state afterwards. A held clear or resume
// keeps the previous conversation's key, so the context follows the
// committed binding, not the event's session.
func claudeStartContext(ctx context.Context, root home.Root, store ports.Store, capture claude.StartupCapture,
	compacted bool,
) (string, bool) {
	var committed *core.Binding
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		committed, err = tx.Bindings().FindByIdentity(capture.Binding.IdentityID)
		return err
	}); err != nil || committed == nil || committed.ID != capture.Binding.ID || committed.Session.ProviderSessionID == nil {
		return "", false
	}
	text, ok := hookStartContextTextWithSession(ctx, root, *committed, *committed.Session.ProviderSessionID,
		capture.Probe, compacted, &committed.Session)
	if !ok {
		return "", false
	}
	encoded := encodeHookContext(text)
	return encoded, encoded != ""
}
