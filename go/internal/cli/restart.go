//go:build darwin || linux

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// A restart replaces a member's agent in the member's own place. `tmt restart`
// records it and returns; a detached worker asks for the handoff and stops the
// old agent once. The launcher that ran the old agent then runs the
// `tmt resume` that starts the new one, so the pane, its folder and its
// environment stay (takeOver). The worker watches until the new agent reports
// itself, and the record tells every surface where the restart is.

const (
	// restartIdleWithin is how long a turn that ended may take to read so.
	restartIdleWithin = 5 * time.Second
	// restartReadyWithin is how long a new agent may take to report itself
	// before the member reads as waiting for its user.
	restartReadyWithin = 25 * time.Second
	// restartLaunchWithin is how long the new agent may take to be launched.
	restartLaunchWithin = 20 * time.Second
	// restartWatchWithin bounds the worker's wait for a login or trust answer.
	restartWatchWithin = 15 * time.Minute
	// restartSettled is how long an agent without a start report must run.
	restartSettled = 2 * time.Second
	// restartTakeOverWithin is how long the launcher may take to notice.
	restartTakeOverWithin = 3 * time.Second
	// restartLateStopWithin is how much longer than the stop's own limit an
	// agent that was asked to stop may take, to save a long conversation.
	restartLateStopWithin = 20 * time.Second
	// restartOccupantWithin is how long a look at a terminal may be repeated.
	restartOccupantWithin = 2 * time.Second
	// restartRelayWithin is how long the launcher above an ended one may take.
	restartRelayWithin = time.Second
	// restartStoppedWithin is how long the launcher waits for the worker to
	// record the stop its agent has just ended by.
	restartStoppedWithin = 5 * time.Second
	restartPoll          = 150 * time.Millisecond
)

type restartReport struct {
	Identity  stopIdentity             `json:"identity"`
	Operation *memberOperationDocument `json:"operation"`
	// Notice is what the person should know before the old agent stops.
	Notice string `json:"notice,omitempty"`
}

func (r restartReport) JSON() any                  { return r }
func (r restartReport) HumanStream() output.Stream { return output.Stdout }
func (r restartReport) ExitStatus() int            { return 0 }
func (r restartReport) Human(w io.Writer) error {
	if r.Operation == nil {
		return success(w, fmt.Sprintf("Cancelled the restart of %s", r.Identity.Name))
	}
	// Nothing here says how it ends: that is not known yet.
	word := core.CommandWord(string(r.Identity.Name))
	line := fmt.Sprintf("Restart requested for %s", r.Identity.Name)
	if r.Operation.Fresh {
		line += ", with a new conversation"
	}
	if r.Operation.State == core.OperationWaiting {
		line += ", when its turn ends"
	}
	if r.Notice != "" {
		line = r.Notice + "\n" + line
	}
	line += "; follow it with: " + flavor.Binary + " ls -- " + word
	if r.Operation.State == core.OperationWaiting {
		line += "\nCancel it with: " + flavor.Binary + " restart --cancel -- " + word
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

func restartRefusal(code, reason string) *output.Failure {
	return stopRefusal(code, reason)
}

// restartView is one consistent read of a member for its operation.
type restartView struct {
	identity  core.Identity
	resume    core.ResumeSnapshot
	binding   *core.Binding
	display   *core.RuntimeDisplay
	operation *core.MemberOperation
	// untouched: the bound Claude surely has taken nothing yet.
	untouched bool
	// headless: the member's agent ran without a screen last.
	headless bool
}

// place is where the member runs, or ran last, as --host names it.
func (v restartView) place() string {
	switch {
	case v.binding != nil && v.binding.Server.Host != core.BuiltinHost:
		return v.binding.Server.Host
	case v.binding != nil || v.headless:
		return core.BuiltinHostWord(v.headless)
	}
	return ""
}

func readRestartView(ctx context.Context, store ports.Store, id core.IdentityID) (view *restartView, err error) {
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		view, err = restartViewIn(tx, id)
		return err
	})
	return view, err
}

func restartViewIn(tx ports.StoreTx, id core.IdentityID) (*restartView, error) {
	identity, err := tx.Identities().FindByID(id)
	if err != nil || identity == nil {
		return nil, err
	}
	view := restartView{identity: *identity}
	snapshot, err := tx.Bindings().ReadResume(id)
	if err != nil {
		return nil, err
	}
	if snapshot != nil {
		view.resume = *snapshot
	}
	if view.binding, err = tx.Bindings().FindByIdentity(id); err != nil {
		return nil, err
	}
	if view.display, err = tx.Bindings().ReadRuntimeDisplay(id); err != nil {
		return nil, err
	}
	metadata, err := tx.Identities().ReadMetadata(id)
	if err != nil {
		return nil, err
	}
	view.operation, view.headless = core.ReadMemberOperation(metadata[core.MemberOperationKey]), metadata[core.MemberHeadlessKey] != ""
	if view.idleSinceStart() {
		ended, err := tx.Bindings().MayHaveEndedTurn(id, view.display.Activity.SinceMs, uint64(time.Now().UnixMilli()))
		if err != nil {
			return nil, err
		}
		view.untouched = !ended
	}
	return &view, nil
}

// current is the agent the member runs, or ran last.
func (v restartView) current() core.DriverName {
	if v.resume.Selected != nil {
		return v.resume.Selected.Driver
	}
	if v.resume.PreferredDriver != nil {
		return *v.resume.PreferredDriver
	}
	return ""
}

// working reports a turn in progress of the agent that is bound now; one
// that waits for an approval is still in it.
func (v restartView) working() bool {
	return v.reported() && v.display.Activity.Phase != core.DigestPhaseIdle
}

// replaced: the member is bound to a running agent the operation started.
func (v restartView) replaced() bool {
	if v.binding == nil || v.binding.Session.Runtime == nil || v.binding.Session.RuntimeState != "running" || v.operation == nil {
		return false
	}
	return v.operation.Runtime == nil || *v.operation.Runtime != *v.binding.Session.Runtime
}

// reportsStart: the new agent reports itself as soon as it is ready. Codex
// does so in its first turn, which only a handoff text starts, and a blank
// start has none; other agents than Claude may report nothing.
func (v restartView) reportsStart() bool {
	o := v.operation
	return o.Driver == core.DriverClaude || o.Driver == core.DriverCodex && (o.Fresh || o.Driver != o.From) && !o.Blank
}

// reported: the bound agent itself has reported through its hooks.
func (v restartView) reported() bool {
	return v.display != nil && v.display.Activity != nil && v.binding != nil && v.binding.Session.Runtime != nil &&
		v.display.Activity.Runtime == *v.binding.Session.Runtime
}

// A report belongs to the recorded process, which may already have exited.
// In particular, both Claude's start hook and resume exit settlement clear
// the pending mark, the latter before the binding is marked ended.
func (v restartView) replacementState(ctx context.Context) runtime.State {
	if !v.replaced() {
		return runtime.Unknown
	}
	return (bindingCLI{process: requestNoticeObserver}).agentState(ctx, *v.binding)
}

// ready checks the session evidence only. Claude can confirm a handoff
// before its first turn reports activity.
func (v restartView) ready() bool {
	if v.reported() {
		return true
	}
	if v.operation == nil || v.operation.Driver != core.DriverClaude || v.binding == nil {
		return false
	}
	session, selected := v.binding.Session.ProviderSessionID, v.resume.Selected
	return session != nil && selected != nil && selected.Driver == core.DriverClaude &&
		selected.ProviderSession == *session && selected.PendingAtMs == nil
}

func processAlive(ctx context.Context, recorded *core.ProcessIncarnation) bool {
	if recorded == nil {
		return false
	}
	gone, err := noticeProcessGone(ctx, *recorded)
	return err == nil && !gone
}

func (app application) openRestartStore(ctx context.Context, root home.Root) (application, func(), *output.Failure) {
	if app.store != nil {
		return app, func() {}, nil
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return app, nil, storeOpenFailure(err, bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1))
	}
	app.store = store
	return app, func() { _ = store.Close() }, nil
}

func (app application) runRestart(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) output.Report {
	app, closeStore, failure := app.openRestartStore(ctx, root)
	if failure != nil {
		return failure
	}
	defer closeStore()
	selector := inv.operands[0]
	var identity *core.Identity
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = core.ResolveIdentity(tx.Identities(), selector)
		return err
	}); err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	if identity == nil {
		return identityMissing(selector)
	}
	view, err := readRestartView(ctx, app.store, identity.ID)
	if err != nil || view == nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	report := restartReport{Identity: stopIdentity{ID: identity.ID, Name: identity.Name}}
	if inv.has("cancel") {
		if view.operation == nil || view.operation.State != core.OperationWaiting {
			return restartRefusal("OPERATION_NOT_WAITING", fmt.Sprintf("%s has no restart that still waits; nothing changed.", identity.Name))
		}
		if ok, err := app.replaceOperation(ctx, identity.ID, view.operation, nil); err != nil || !ok {
			return restartRefusal("OPERATION_CONFLICT", "The restart has just started; nothing was cancelled.")
		}
		return report
	}
	operation, _, failure := app.planRestart(ctx, root, *view, inv, os.Stderr)
	if failure != nil {
		return failure
	}
	if inv.has("now") {
		warning := fmt.Sprintf("Move %s to a terminal now? The running step will end. An open question will not be asked again.", identity.Name)
		if app.askPerson(ctx, inv.json, stderr)(warning) != saidYes {
			return restartRefusal(core.HumanRequired, warning+" A person must confirm in a terminal. Nothing changed.")
		}
	}
	report.Notice = app.placeAtRisk(ctx, *view, *operation)
	endOccupant, failure := app.terminalOccupant(ctx, root, view.identity, view.binding,
		flavor.Binary+" restart -- "+core.CommandWord(string(identity.Name)), app.askPerson(ctx, inv.json, stderr))
	if failure != nil {
		return failure
	}
	if ok, err := app.replaceOperation(ctx, identity.ID, view.operation, operation); err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not record the restart; nothing was stopped.", 1)
	} else if !ok {
		return restartRefusal("OPERATION_CONFLICT", "Another restart of this agent has just started; nothing changed.")
	}
	if endOccupant != nil {
		if failure := endOccupant(); failure != nil {
			_ = app.failOperation(ctx, identity.ID, operation.ID, failure.Message)
			return failure
		}
	}
	// Also for one that waits: a turn end may have looked for it just before it
	// was recorded. The worker looks for that end, and leaves when a turn goes on.
	if err := startMemberOperation(ctx, root, identity.ID, operation.ID); err != nil {
		_ = app.failOperation(ctx, identity.ID, operation.ID, "The restart could not be started; nothing was stopped.")
		return bindingFailure("OPERATION_NOT_STARTED", "The restart could not be started; nothing was stopped.", 1)
	}
	if operation.State != core.OperationWaiting {
		if failed := app.refusedRestart(ctx, identity.ID, *operation); failed != nil {
			failure := restartRefusal("RESTART_FAILED", fmt.Sprintf("Restart of %s failed. %s", identity.Name, failed.Reason))
			failure.Suggestion = "Try again with: " + projectOperation(*failed).command(identity.Name)
			return failure
		}
	}
	report.Operation = projectOperation(*operation)
	return report
}

// restartRefusedWithin is how long the command looks for a restart that fails
// at once; the old agent usually leaves well before.
const restartRefusedWithin = 2 * time.Second

// refusedRestart is this restart once it has failed by now, whether its old agent
// stays or not. Once that has gone, the rest is the operation's to tell.
func (app application) refusedRestart(ctx context.Context, id core.IdentityID, operation core.MemberOperation) *core.MemberOperation {
	for end := time.Now().Add(restartRefusedWithin); ctx.Err() == nil && time.Now().Before(end); waitPoll(ctx, 4*endingAgentPoll) {
		var current *core.MemberOperation
		if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			current, err = readOperation(tx, id)
			return err
		}); err != nil || current == nil || current.ID != operation.ID {
			return nil
		}
		if current.State == core.OperationFailed {
			return current
		}
		if current.Finished() || !processAlive(ctx, operation.Runtime) {
			return nil
		}
	}
	return nil
}

// beforeConversation: the bound agent has not told of a conversation, as while
// it waits for a sign-in.
func (v restartView) beforeConversation() bool {
	return v.binding != nil && v.binding.Session.PlainProgram == nil &&
		v.binding.Session.ProviderSessionID == nil && v.resume.Selected == nil && !v.reported()
}

// idleSinceStart: Claude began this conversation itself, and its activity is
// what that start wrote, the model and idle in one moment. A prompt changes
// that; the end of a turn can write the same again, but leaves a receipt.
func (v restartView) idleSinceStart() bool {
	if !v.reported() || v.display.Driver != core.DriverClaude || v.display.ObservedModel == nil || v.resume.Selected == nil {
		return false
	}
	session, activity := v.binding.Session, v.display.Activity
	return session.RuntimeState == "running" && session.LastTransition != nil && *session.LastTransition == string(core.LaunchTransitionStarted) &&
		session.ProviderSessionID != nil && *session.ProviderSessionID == v.resume.Selected.ProviderSession && activity.Session == *session.ProviderSessionID &&
		activity.Phase == core.DigestPhaseIdle && activity.Turn == nil && activity.SinceMs == activity.LastActivityMs &&
		activity.SinceMs == v.display.ObservedModel.ObservedAtMs
}

// checkRestartSource refuses what is known to fail, before a restart is
// recorded and again before anything reaches the old agent. The stop still
// proves that agent itself, under the writer. Before the record it also turns
// the restart of an agent that has taken nothing yet into a new conversation:
// Claude saves none before the first turn, and there is none to lose.
func (app application) checkRestartSource(ctx context.Context, root home.Root, view restartView, operation *core.MemberOperation) *output.Failure {
	name, b := view.identity.Name, view.binding
	refuse := func(code, reason, next string) *output.Failure {
		failure := restartRefusal(code, reason)
		failure.Suggestion = next
		return failure
	}
	again := projectOperation(*operation).command(name)
	recorded := operation.Worker != nil
	alive := b != nil && processAlive(ctx, b.Session.Runtime)
	observer := runtime.Observer{Process: process.Runner{}, AcceptSuspended: true}
	if alive && operation.Runtime != nil && *operation.Runtime != *b.Session.Runtime {
		return restartRefusal("IDENTITY_CONFLICT", fmt.Sprintf("%s got another agent since this restart was asked for. Nothing was stopped.", name))
	}
	if alive && view.beforeConversation() {
		binder := newBindingCLI(app.store, nil)
		binder.root = root
		probe := func(ctx context.Context) core.BindingEvidence {
			return lifecycleBindingEvidence(ctx, root, binder, view.identity, *b)
		}
		bounded, cancel := context.WithTimeout(ctx, stopAllowance)
		defer cancel()
		err := app.store.Read(bounded, func(tx ports.StoreTx) error {
			proven, err := proveAgent(bounded, tx, observer, probe, *b)
			if err != nil {
				return err
			}
			if proven.gone || proven.resume.Selected != nil || proven.binding.Session.ProviderSessionID != nil {
				return errAgentReplaced
			}
			return nil
		})
		// A built-in terminal that does not answer is asked about next.
		if err != nil && !(errors.Is(err, errTerminalChanged) && b.Server.Host == "pty") {
			return refuse("RESTART_FAILED", fmt.Sprintf("TMT cannot be sure that the program running for %s is its agent. Nothing was stopped.", name),
				"Exit it in its terminal, then run: "+again)
		}
	}
	if operation.Fresh || operation.Driver != operation.From || view.resume.Selected == nil {
		return nil
	}
	presence := runtime.SessionUnknown
	if folders := app.conversationFolders(ctx, root, view, observer, alive); folders != nil {
		presence = selectedSessionPresence(ctx, &view.resume, folders)
	}
	driver, untouched := view.resume.Selected.Driver, "started"
	if alive {
		untouched = "stopped"
	}
	var failure *output.Failure
	switch {
	case !recorded && alive && (presence == runtime.SessionMissing || presence == runtime.SessionUnknown) && view.untouched:
		operation.Fresh, operation.Unstarted = true, true
	case presence == runtime.SessionMissing:
		next := *operation
		next.Fresh = true
		failure = refuse("RESUME_UNAVAILABLE", fmt.Sprintf("%s has no saved conversation of %s to continue. Nothing was %s; only a new conversation can start.",
			driver, name, untouched), "Start a new one with: "+projectOperation(next).command(name))
		failure.Reason = "session_missing"
	case presence == runtime.SessionUnreadable:
		failure = refuse("RESUME_UNAVAILABLE", fmt.Sprintf("TMT has no permission to read %s's conversation file. Nothing was %s.", name, untouched),
			"Check the owner and permissions of the file of conversation "+view.resume.Selected.ProviderSession+", then run: "+again)
		failure.Reason = "session_unreadable"
	}
	return failure
}

// nothingToHandOver: the member has no notes, open requests or conversation of
// another tool, so a first message would only cost the new agent a turn.
func (app application) nothingToHandOver(ctx context.Context, root home.Root, view restartView) bool {
	if notes, err := handoffPrefix(root, view.identity.ID); err != nil && !errors.Is(err, fs.ErrNotExist) || strings.TrimSpace(notes) != "" {
		return false
	}
	requests := app.requests
	if requests == nil {
		opened, ok := app.store.(*storage.Storage)
		if !ok {
			return false
		}
		requests = storage.NewRequestService(opened, wallClock{})
	}
	page, err := requests.Inbox(ctx, core.InboxQuery{Recipient: view.identity.ID, Limit: 1})
	if err != nil || len(page.Items) != 0 {
		return false
	}
	nothing := true
	err = app.store.Read(ctx, func(tx ports.StoreTx) error {
		for _, driver := range []core.DriverName{core.DriverAgy, core.DriverClaude, core.DriverCodex, "pi"} {
			if driver == view.current() {
				continue
			}
			choice, err := tx.Bindings().ReadResumeDriver(view.identity.ID, driver)
			if err != nil {
				return err
			}
			nothing = nothing && (choice == nil || choice.Selected == nil)
		}
		return nil
	})
	return err == nil && nothing
}

// begun: the agent of a restart that found it without a turn has one now.
func (v restartView) begun(operation core.MemberOperation) bool {
	return operation.Unstarted && !v.beforeConversation() && !v.untouched && v.binding != nil &&
		(operation.Runtime == nil || v.binding.Session.Runtime != nil && *operation.Runtime == *v.binding.Session.Runtime)
}

// conversation works out what the restart does with the member's conversation.
func (v restartView) conversation(ctx context.Context, operation *core.MemberOperation) {
	// After a tool that never came up there is nothing to continue, and the
	// notes are what the next agent starts from.
	operation.Fresh = operation.FreshAsked || operation.Driver == v.current() && v.resume.Selected == nil
	operation.Unstarted = v.beforeConversation() && processAlive(ctx, v.binding.Session.Runtime)
	operation.Blank = false
}

func restartBegan(name core.Name) *output.Failure {
	return restartRefusal("IDENTITY_CONFLICT", fmt.Sprintf("%s has begun its first turn since this restart was asked for. Nothing was stopped.", name))
}

// conversationFolders looks up the provider's folders where the next agent will
// look, not where this command runs: as the running agent has them, or the
// built-in terminal that starts the next one. It is nil when that is not known;
// then a missing file proves nothing.
func (app application) conversationFolders(ctx context.Context, root home.Root, view restartView, observer runtime.Observer, alive bool) func(string) (string, bool) {
	if alive {
		agent := view.binding.Session.Runtime
		return runtime.ProcessFolders(ctx, observer, runtime.Incarnation{PID: int(agent.PID), Start: agent.StartIdentity})
	}
	if view.binding == nil || view.binding.Server.Host != "pty" {
		return nil
	}
	server := view.binding.Server
	lookup := runtime.ProcessFolders(ctx, observer, runtime.Incarnation{PID: int(server.PID), Start: server.StartTime})
	if lookup == nil {
		if processAlive(ctx, &core.ProcessIncarnation{PID: server.PID, StartIdentity: server.StartTime}) {
			return nil
		}
		lookup = app.caller.lookup // This command starts a new terminal.
	}
	return providerProbeLookup(lookup, resumeProbeEntries(root, &view.resume, app.providers, lookup))
}

// prepareRestart checks what can be known before anything is stopped.
// restartInShell refuses a restart of an agent that its shell holds suspended,
// as after Ctrl-Z. The shell reads the keys there, so a new agent in that pane
// would lose them to it, and the old one can stop again before it ends. A
// built-in terminal has no such shell.
func restartInShell(ctx context.Context, view restartView, lookup func(string) (string, bool)) *output.Failure {
	binding := view.binding
	if binding == nil || binding.Server.Host == "pty" || binding.Session.Runtime == nil || binding.Session.Runtime.PID > math.MaxInt32 {
		return nil
	}
	agent := runtime.Incarnation{PID: int(binding.Session.Runtime.PID), Start: binding.Session.Runtime.StartIdentity}
	if !(runtime.Observer{Process: process.Runner{}}).SuspendedInShell(ctx, agent) {
		return nil
	}
	failure := restartRefusal("RUNTIME_CONFLICT", fmt.Sprintf(
		"%s is paused in pane %s (%s), and only its shell can let it go on. Nothing was stopped. Type fg there, then restart it.",
		view.identity.Name, binding.PaneID, binding.Server.Host))
	failure.Suggestion = "Go there with: " + newBindingCLI(nil, lookup).reachCommand(view.identity.Name, *binding)
	return failure
}

// planRestart makes every check of a restart that changes nothing.
func (app application) planRestart(ctx context.Context, root home.Root, view restartView, inv invocation, stderr io.Writer) (*core.MemberOperation, string, *output.Failure) {
	operation, failure := app.prepareRestart(ctx, root, view, inv)
	if failure != nil {
		return nil, "", failure
	}
	plan, failure := app.checkRestartOptions(ctx, root, view, operation, inv, stderr)
	if failure != nil {
		return nil, "", failure
	}
	var reviewer string
	if operation.Host == core.HeadlessHost {
		if reviewer, failure = app.checkHeadless(ctx, root, view, plan); failure != nil {
			return nil, "", failure
		}
	}
	operation.Accepted = plan.missing
	return operation, reviewer, nil
}

func (app application) prepareRestart(ctx context.Context, root home.Root, view restartView, inv invocation) (*core.MemberOperation, *output.Failure) {
	name := string(view.identity.Name)
	if active := view.operation; active != nil && active.Working() && processAlive(ctx, active.Worker) {
		failure := restartRefusal("OPERATION_CONFLICT", name+" is already restarting; nothing changed.")
		failure.Suggestion = "Follow it with: " + flavor.Binary + " ls -- " + core.CommandWord(name)
		return nil, failure
	}
	for _, option := range []string{"model", "effort"} {
		if inv.has(option) && !validResumeSetting(inv.options[option]) {
			return nil, bindingFailure("RESUME_SETTINGS_INVALID", "Model and effort must be bounded, non-option tokens.", 1)
		}
	}
	current := view.current()
	target := current
	if inv.has("driver") {
		target = core.DriverName(inv.options["driver"])
	}
	place, host := view.place(), ""
	if inv.has("host") {
		host = inv.builtinHostWord()
	} else if place == core.HeadlessHost {
		host = place
	}
	if inv.has("now") && (place != core.HeadlessHost || host != core.BuiltinHost) {
		return nil, restartRefusal("RESUME_SETTINGS_INVALID", "--now requires a headless member and --host pty. Nothing changed.")
	}
	if moves := host != "" && host != place; moves && (inv.has("driver") || inv.has("new") || inv.has("model") || inv.has("effort")) {
		failure := bindingFailure("RESUME_SETTINGS_INVALID", "A move to another place keeps the agent, its conversation and its settings, so that it can come back as it was. Nothing was stopped.", 1)
		failure.Suggestion = "Move it first with: " + flavor.Binary + " restart --host " + host + " -- " + core.CommandWord(name) + ". Then restart it with the other options."
		return nil, failure
	}
	switch {
	case target == "":
		return nil, bindingFailure("RESUME_UNAVAILABLE", fmt.Sprintf("No agent is recorded for %s, so there is nothing to restart. Start one in its pane with: %s run -- %s <agent>",
			name, flavor.Binary, core.CommandWord(name)), 1)
	case !harnessName.MatchString(string(target)) || !restartable(target):
		return nil, bindingFailure("RESUME_UNSUPPORTED", fmt.Sprintf("%s cannot start %s for a member; nothing was stopped.", flavor.Binary, target), 1)
	case target == core.DriverAgy && inv.options["effort"] != "":
		return nil, bindingFailure("RESUME_SETTINGS_INVALID", "agy has no effort setting; nothing was stopped.", 1)
	case host == core.HeadlessHost && target != core.DriverCodex:
		failure := headlessUnsupported(string(target))
		failure.Suggestion = "Give it a terminal with: " + flavor.Binary + " restart --host pty -- " + core.CommandWord(name)
		return nil, failure
	}
	if target != current {
		if _, err := exec.LookPath(string(target)); err != nil {
			return nil, bindingFailure("LAUNCH_FAILED", fmt.Sprintf("%s is not installed here; nothing was stopped.", target), 1)
		}
	}
	if view.binding == nil && view.identity.Lifetime != core.LifetimeSaved {
		return nil, bindingFailure("RESUME_UNAVAILABLE", name+" has no place to restart in.", 1)
	}
	if failure := restartInShell(ctx, view, app.caller.lookup); failure != nil {
		return nil, failure
	}
	now := uint64(wallClock{}.NowMs())
	operation := &core.MemberOperation{ID: talkUUID(), Kind: core.MemberRestart, State: core.OperationQueued,
		Driver: target, From: current, Model: inv.options["model"], Effort: inv.options["effort"],
		FreshAsked: inv.has("new"), WhenIdle: inv.has("when-idle"), Host: host, RequestedAtMs: now, SinceMs: now}
	if host != "" && host != place {
		// For --now the verified stop shuts down the runner. It already
		// interrupts the turn once before stopping the provider.
		operation.FromHost, operation.WhenIdle = place, !inv.has("now")
	}
	if view.binding != nil {
		operation.Runtime = view.binding.Session.Runtime
	}
	view.conversation(ctx, operation)
	if last := view.operation; last != nil && last.State == core.OperationDone && last.Driver == target && !view.reported() {
		// Its settings are not in the session's own state before its first turn.
		operation.Model, operation.Effort = cmp.Or(operation.Model, last.Model), cmp.Or(operation.Effort, last.Effort)
	}
	if operation.WhenIdle && view.place() != core.HeadlessHost && view.working() {
		operation.State = core.OperationWaiting
	}
	return operation, nil
}

// terminalOccupant is what holds the built-in terminal of a member: a shell
// after its agent, or a supervisor that does not answer. It returns the step
// that frees the terminal, nil when nothing is in the way, or a refusal. An
// idle shell is ended without a question. For a program in the shell and for a
// silent terminal ask gets the yes of a person.
func (app application) terminalOccupant(ctx context.Context, root home.Root, identity core.Identity, binding *core.Binding,
	again string, ask func(string) personAnswer,
) (func() *output.Failure, *output.Failure) {
	name := string(identity.Name)
	if binding == nil || binding.Server.Host != "pty" {
		return nil, nil
	}
	state, err := app.settledTerminal(ctx, root, identity, *binding)
	if err == nil && state.Ended != nil || !state.Shell && !pty.TerminalSilent(err) && processAlive(ctx, binding.Session.Runtime) {
		return nil, nil
	}
	gone := func() bool {
		return newBindingCLI(app.store, nil).processGone(ctx, core.ProcessIncarnation{PID: binding.Server.PID, StartIdentity: binding.Server.StartTime})
	}
	programs, err := pty.ReadTerminalPrograms(ctx, root, identity, *binding)
	// A program that starts or ends during the look spoils it, as in the moment
	// after an agent was killed.
	for until := time.Now().Add(restartOccupantWithin); err != nil && !gone() && ctx.Err() == nil && time.Now().Before(until); {
		waitForTalkTimer(ctx, restartPoll)
		programs, err = pty.ReadTerminalPrograms(ctx, root, identity, *binding)
	}
	refuse := func(code, reason string, answer personAnswer) *output.Failure {
		failure := restartRefusal(code, reason)
		failure.Suggestion = "Nothing was ended."
		if answer == notAsked {
			failure.Suggestion += " The user can end it from their own terminal, where this asks first: " + again
		}
		return failure
	}
	unfinished := func(err error) *output.Failure {
		reason := err.Error()
		if pty.TerminalSilent(err) {
			reason = "it did not answer in time"
		}
		failure := restartRefusal(terminalBusy, fmt.Sprintf("The terminal of %s could not be freed: %s. No agent was started.", name, reason))
		failure.Suggestion = "Try again with: " + again
		return failure
	}
	end := pty.EndTerminalProgram
	switch {
	case err != nil && gone():
		return nil, nil // The terminal is gone, and nothing is left in it.
	case err != nil:
		// Never go on as if it were free: a program may run there.
		failure := restartRefusal("TERMINAL_UNREADABLE", "What runs in the terminal of "+name+" could not be read. Nothing was ended.")
		failure.Suggestion = "Try again with: " + again
		return nil, failure
	case programs.Ended:
		return nil, nil
	case programs.Inside:
		failure := restartRefusal(terminalBusy, "This shell runs in the terminal of "+name+".")
		failure.Suggestion = "Start it here with: " + flavor.Binary + " resume -- " + core.CommandWord(name)
		return nil, failure
	case programs.Silent:
		reason := "The terminal of " + name + " does not answer."
		if answer := ask(reason + " This ends it and its agent; the last turn may be lost. End it and start " + name + " again?"); answer != saidYes {
			return nil, refuse("TERMINAL_SILENT", reason, answer)
		}
		end = pty.EndSilentTerminal
	case len(programs.Jobs) > 0:
		reason := jobsInShell(programs.Jobs, name)
		if answer := ask(reason + " and will end. End it and start " + name + "?"); answer != saidYes {
			return nil, refuse(terminalBusy, reason+".", answer)
		}
	}
	return func() *output.Failure {
		// Read and proven again right before the signal. A yes counts only for
		// what it was asked about.
		var changed *pty.ProgramsChanged
		err := end(ctx, root, identity, *binding, programs.Seen)
		if errors.As(err, &changed) && changed.Now.Kept {
			next, failure := app.terminalOccupant(ctx, root, identity, binding, again, ask)
			if failure == nil && next != nil {
				failure = next()
			}
			return failure
		}
		if err != nil {
			return unfinished(err)
		}
		return nil
	}, nil
}

const terminalBusy = "TERMINAL_BUSY"

func jobsInShell(jobs []string, name string) string {
	return strings.Join(jobs, ", ") + " runs in the shell of " + name + "'s terminal"
}

type personAnswer int

const (
	notAsked personAnswer = iota
	saidNo
	saidYes
)

// askPerson asks on the caller's own terminal. An agent, a script and --json
// are not asked, and nothing says yes for them.
func (app application) askPerson(ctx context.Context, json bool, stderr io.Writer) func(string) personAnswer {
	return func(question string) personAnswer {
		diagnostics, ok := stderr.(*os.File)
		if json || !ok || app.stdin == nil || clistyle.DetectInteraction(false, app.stdin, nil, diagnostics).Prompt() != clistyle.Interactive ||
			!app.caller.isPerson(ctx) {
			return notAsked
		}
		if err := process.WriteQuestion(app.stdin, stderr, clistyle.Escape(question)+" [y/N] "); err != nil {
			return notAsked
		}
		if yes, err := readConsentAnswer(app.stdin, false); err != nil || !yes {
			return saidNo
		}
		return saidYes
	}
}

func restartable(driver core.DriverName) bool {
	if !driver.HasNativeResumeRuntime() {
		return false
	}
	_, ok := initialHandoffMessage(driver, nil, "")
	return ok
}

// runMemberOperationWorker carries one recorded operation out. It is started
// by the command, by a turn end while the operation waits, or by the launcher
// that took over, and it ends as soon as another worker or request owns it.
func (app application) runMemberOperationWorker(ctx context.Context, root home.Root, inv invocation, stdout io.Writer) int {
	process.SurviveClosedOutput()
	id, operationID := core.IdentityID(inv.operands[0]), inv.operands[1]
	app, closeStore, failure := app.openRestartStore(ctx, root)
	acknowledgeNoticeWorker(stdout)
	if failure != nil {
		return 1
	}
	defer closeStore()
	worker := &restartWorker{app: app, root: root, id: id, operationID: operationID, self: ownNoticeProcess(ctx)}
	if failure := worker.run(ctx); failure != nil {
		failure = worker.goBack(ctx, failure)
		_ = app.failOperation(ctx, id, operationID, failure.Message)
		return 1
	}
	return 0
}

type restartWorker struct {
	app         application
	root        home.Root
	id          core.IdentityID
	operationID string
	self        *core.ProcessIncarnation
	// was is where the member ran before a move, and folder its agent's.
	was *core.MemberPlace
	// start launches the new agent; tests put their own here.
	start func(context.Context, restartView, *core.Binding, bool) *output.Failure
}

var errOperationTaken = errors.New("another process owns this operation")

// view reads the member while this worker still owns its operation.
func (w restartWorker) view(ctx context.Context) (*restartView, error) {
	view, err := readRestartView(ctx, w.app.store, w.id)
	if err != nil {
		return nil, err
	}
	if view == nil || view.operation == nil || view.operation.ID != w.operationID || view.operation.Finished() {
		return nil, errOperationTaken
	}
	if owner := view.operation.Worker; owner != nil && *owner != *w.self && processAlive(ctx, owner) {
		return nil, errOperationTaken
	}
	return view, nil
}

// advance changes the operation this worker owns.
func (w restartWorker) advance(ctx context.Context, change func(*core.MemberOperation)) error {
	return w.app.updateOperation(ctx, w.id, w.operationID, func(operation *core.MemberOperation) bool {
		// Two turn ends can start two workers for one waiting operation.
		if owner := operation.Worker; operation.Finished() || owner != nil && *owner != *w.self && processAlive(ctx, owner) {
			return false
		}
		operation.Worker = w.self
		change(operation)
		return true
	})
}

func (w *restartWorker) run(ctx context.Context) *output.Failure {
	unavailable := bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	if w.self == nil {
		return bindingFailure("PROCESS_ERROR", "The restart could not prove its own process; nothing was stopped.", 1)
	}
	for {
		view, err := w.view(ctx)
		switch {
		case errors.Is(err, errOperationTaken):
			return nil
		case err != nil:
			return unavailable
		}
		if !w.idle(ctx, view) {
			return nil
		}
		if view.operation.State == core.OperationStarting || view.operation.State == core.OperationNeedsYou {
			if err := w.advance(ctx, func(*core.MemberOperation) {}); err != nil {
				return nil
			}
			if view.operation.State == core.OperationStarting && view.operation.Moves() {
				return w.goOn(ctx, *view)
			}
			return w.watch(ctx)
		}
		if err := w.advance(ctx, func(o *core.MemberOperation) { o.State = core.OperationQueued }); err != nil {
			return nil
		}
		// Members are replaced one after another on this machine.
		release, err := process.WaitTurn(ctx, filepath.Join(w.root.Dir, "member-operation.lock"), restartPoll)
		if err != nil {
			return bindingFailure("OPERATION_NOT_STARTED", "The restart could not wait for its turn; nothing was stopped.", 1)
		}
		// A turn may have started in the queue. The member then waits again,
		// without a worker, so that its turn end can start one; this one looks
		// once more for a turn that ended in between.
		if view, err = w.view(ctx); err == nil && view.operation.WhenIdle && w.working(ctx, view) {
			err := w.advance(ctx, func(o *core.MemberOperation) { o.State, o.Worker = core.OperationWaiting, nil })
			release()
			if err != nil {
				return nil
			}
			continue
		}
		again, failure := w.replace(ctx)
		release()
		if failure != nil {
			return failure
		}
		if again {
			continue
		}
		return w.watch(ctx)
	}
}

// idle reports whether an operation that waits for a turn end may go on.
func (w restartWorker) idle(ctx context.Context, view *restartView) bool {
	if view.operation.State != core.OperationWaiting {
		return true
	}
	// A turn end is published a moment after its hook, and can start the
	// next turn at once, such as a checklist; that turn's end comes here.
	for until := time.Now().Add(restartIdleWithin); ; {
		waitForTalkTimer(ctx, time.Second)
		next, err := w.view(ctx)
		if err != nil {
			return false
		}
		if working := w.working(ctx, next); working && !time.Now().Before(until) {
			return false
		} else if !working {
			return true
		}
	}
}

// replace asks for the handoff, stops the old agent once and starts the new
// one. It returns once the new agent's launch has begun, or with again when the
// operation has to be read anew: its member began a turn that has to end first.
func (w *restartWorker) replace(ctx context.Context) (again bool, refused *output.Failure) {
	view, err := w.view(ctx)
	if errors.Is(err, errOperationTaken) {
		return false, nil
	} else if err != nil {
		return false, bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	operation := *view.operation
	// A confirmation for a running member does not extend to a different
	// process that took its place while the prompt or queue was open.
	if operation.FromHost == core.HeadlessHost && operation.Host == core.BuiltinHost && !operation.WhenIdle && view.binding != nil &&
		(view.place() != operation.FromHost || view.binding.Session.Runtime != nil && !reflect.DeepEqual(view.binding.Session.Runtime, operation.Runtime)) {
		return false, restartRefusal("IDENTITY_CONFLICT", "The member changed before the move. Nothing was stopped.")
	}
	if view.begun(operation) {
		return w.begun(ctx, view)
	}
	// The shell may have got it back while the restart waited.
	if failure := restartInShell(ctx, *view, w.app.caller.lookup); failure != nil {
		return false, failure
	}
	plan, failure := w.app.checkRestartOptions(ctx, w.root, *view, &operation, invocation{}, io.Discard)
	if failure == nil && operation.Host == core.HeadlessHost {
		// Much can change while a restart waits.
		_, failure = w.app.checkHeadless(ctx, w.root, *view, plan)
	}
	if failure != nil {
		return false, failure
	}
	binding := view.binding
	alive := binding != nil && processAlive(ctx, binding.Session.Runtime)
	handedOff := alive && !operation.Unstarted && (operation.Driver != operation.From || operation.Fresh)
	if handedOff {
		if err := w.advance(ctx, func(o *core.MemberOperation) { o.State = core.OperationHandoff }); err != nil {
			return false, nil
		}
		if failure := w.app.requestHandoff(ctx, w.root, w.app.store, view.identity, *binding, nil); failure != nil {
			return false, failure
		}
		// The turn that writes the notes has to end before the agent is
		// stopped; its reply comes first.
		for until := time.Now().Add(restartReadyWithin); time.Now().Before(until); waitForTalkTimer(ctx, restartPoll) {
			if view, err = w.view(ctx); err != nil {
				return false, nil
			}
			if !view.working() {
				break
			}
		}
		if current := view.binding; current == nil || current.ID != binding.ID || !reflect.DeepEqual(current.Session.Runtime, binding.Session.Runtime) {
			return false, restartRefusal("IDENTITY_CONFLICT", "The agent changed during the handoff, so nothing was stopped.")
		}
		binding = view.binding
	}
	if alive && operation.WhenIdle && view.place() == core.HeadlessHost {
		// Its hooks may be late; the runner itself knows. From here on it
		// takes no message that the stop would cut short.
		rests, err := headless.Rest(ctx, w.root, binding.PaneID)
		for until := time.Now().Add(restartIdleWithin); err != nil && time.Now().Before(until) && processAlive(ctx, binding.Session.Runtime); {
			waitForTalkTimer(ctx, restartPoll)
			rests, err = headless.Rest(ctx, w.root, binding.PaneID)
		}
		switch {
		case err != nil && !processAlive(ctx, binding.Session.Runtime):
			return true, nil // It ended by itself.
		case err != nil:
			name := core.CommandWord(string(view.identity.Name))
			return false, restartRefusal("MEMBER_UNAVAILABLE", fmt.Sprintf(
				"%s does not say whether a turn runs or a question is open, so nothing was stopped. To end it all the same, run: %s stop -- %s",
				view.identity.Name, flavor.Binary, name))
		case !rests:
			if w.advance(ctx, func(o *core.MemberOperation) { o.State, o.Worker = core.OperationWaiting, nil }) != nil {
				return false, nil
			}
			return true, nil
		}
	}
	w.was = &core.MemberPlace{Operation: w.operationID, Folder: w.app.memberFolder(w.root, *view)}
	if binding != nil {
		w.was.Host, w.was.Socket, w.was.PID, w.was.PaneID = binding.Server.Host, binding.Server.Socket, binding.Server.PID, binding.PaneID
	}
	var owner *core.ProcessIncarnation
	if alive && !operation.Moves() && binding.Session.LaunchOwner != nil && processAlive(ctx, binding.Session.LaunchOwner) {
		owner = binding.Session.LaunchOwner
	}
	if operation.Moves() {
		if failure := w.keepPlace(ctx); failure != nil {
			return false, failure
		}
	}
	if err := w.advance(ctx, func(o *core.MemberOperation) {
		o.State, o.Owner = core.OperationStarting, owner
		if binding != nil {
			o.Runtime = binding.Session.Runtime
		}
	}); err != nil {
		return false, nil
	}
	if alive {
		again, failure := w.stop(ctx, view, !handedOff)
		if again || failure != nil {
			return again, failure
		}
		binding = view.binding
	}
	if err := w.advance(ctx, func(o *core.MemberOperation) { o.Stopped = true }); err != nil {
		return false, nil
	}
	if owner != nil && w.launched(ctx, restartTakeOverWithin, *owner) {
		return false, nil
	}
	if owner != nil && binding.Server.Host != "pty" {
		if w.launchedInShell(ctx, *view, *binding) {
			return false, nil
		}
		if err := w.advance(ctx, func(o *core.MemberOperation) { o.Left = binding.Server.Host + " pane " + binding.PaneID }); err != nil {
			return false, nil
		}
	}
	return false, w.launch(ctx, *view, binding, !alive)
}

// working asks the runner of a headless member as well: its hooks can be late.
// A runner that does not answer is no reason to wait longer here; replace asks
// it once more and stops nothing without its word.
func (w restartWorker) working(ctx context.Context, view *restartView) bool {
	return memberWorking(ctx, w.root, view)
}

func memberWorking(ctx context.Context, root home.Root, view *restartView) bool {
	if view.place() != core.HeadlessHost {
		return view.working()
	}
	if view.binding == nil || !processAlive(ctx, view.binding.Session.Runtime) {
		return false
	}
	working, err := headless.Working(ctx, root, view.binding.PaneID)
	return err == nil && working
}

// launch notes that a start is about to be asked for, and asks for it.
func (w *restartWorker) launch(ctx context.Context, view restartView, binding *core.Binding, ended bool) *output.Failure {
	// A refusal is recorded by the launcher before it exits. Its terminal
	// can still report a running child whose ancestry is already gone.
	if view.operation.Back && view.binding != nil && view.binding.Server.Host == core.BuiltinHost {
		previous := *view.binding
		err := waitForReturnTerminal(ctx, func(check context.Context) (pty.TerminalState, error) {
			return pty.ReadTerminalState(check, w.root, view.identity, previous)
		})
		if err != nil {
			return bindingFailure("LAUNCH_FAILED", "The built-in terminal did not confirm that the previous program ended. No second agent was started.", 1)
		}
	}
	taken := false
	if err := w.advance(ctx, func(o *core.MemberOperation) {
		if taken = o.Moves() && o.Owner != nil; !taken {
			o.Owner, o.Launched = nil, true
		}
	}); err != nil || taken {
		return nil
	}
	if w.start != nil {
		return w.start(ctx, view, binding, ended)
	}
	return w.launchElsewhere(ctx, view, binding, ended)
}

// stop ends the old agent once. A restart that waits for the turn's end does not
// end a turn that began in between: again then has the operation wait anew.
func (w restartWorker) stop(ctx context.Context, view *restartView, waits bool) (again bool, refused *output.Failure) {
	binder := newBindingCLI(w.app.store, nil)
	binder.root = w.root
	began := false
	once := &stopOnce{may: func(tx ports.StoreTx) (bool, error) {
		unstarted := view.operation.Unstarted
		if !unstarted && (!waits || !view.operation.WhenIdle) {
			return true, nil
		}
		now, err := restartViewIn(tx, w.id)
		if err != nil || now == nil {
			return false, err
		}
		if unstarted {
			began = now.begun(*view.operation)
			return !began, nil
		}
		// A headless runner already granted Rest for this exact incarnation.
		if now.place() == core.HeadlessHost && view.place() == core.HeadlessHost && now.binding != nil && view.binding != nil && now.binding.ID == view.binding.ID && reflect.DeepEqual(now.binding.Session.Runtime, view.binding.Session.Runtime) {
			return true, nil
		}
		return !now.working(), nil
	}}
	report, fence := w.app.verifiedStop(ctx, w.root, binder, false, view.identity, view.binding, &view.resume, nil, once, stopChoice{})
	failure, failed := report.(*output.Failure)
	switch {
	case !failed:
		return false, nil
	case began:
		return w.begun(ctx, view)
	case fence != nil && fence.refused:
		_ = w.advance(ctx, func(o *core.MemberOperation) {
			o.State, o.Worker, o.Owner, o.Runtime = core.OperationWaiting, nil, nil, nil
		})
		return true, nil
	case failure.Code == "PROCESS_ERROR" && fence != nil && fence.signalled:
		return false, w.stopLate(ctx, binder, view)
	case failure.Code == "IDENTITY_CONFLICT":
		return false, restartRefusal(failure.Code, "The agent changed before the stop, so nothing was stopped.")
	}
	return false, restartStopFailure(view.identity.Name, failure)
}

// begun keeps an agent that began its first turn after the restart was asked
// for: it has a conversation now, which the restart did not know. One that waits
// for the turn's end waits anew and then continues it; any other fails.
func (w restartWorker) begun(ctx context.Context, view *restartView) (again bool, refused *output.Failure) {
	now, err := readRestartView(ctx, w.app.store, w.id)
	if err != nil || now == nil {
		return false, bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	waits := view.operation.WhenIdle || now.binding == nil || !processAlive(ctx, now.binding.Session.Runtime)
	if err := w.advance(ctx, func(o *core.MemberOperation) {
		now.conversation(ctx, o)
		if waits {
			o.State, o.Worker, o.Owner, o.Runtime = core.OperationWaiting, nil, nil, nil
		}
	}); err != nil {
		return false, nil
	}
	if !waits {
		return false, restartBegan(view.identity.Name)
	}
	return true, nil
}

// stopLate waits for an agent that was asked to stop and did not end within the
// stop's own limit. It can still end, and its launcher waits to start the next one.
func (w restartWorker) stopLate(ctx context.Context, binder bindingCLI, view *restartView) *output.Failure {
	until := time.Now().Add(restartLateStopWithin)
	for !binder.processGone(ctx, *view.binding.Session.Runtime) {
		if !time.Now().Before(until) || ctx.Err() != nil {
			return restartStillRuns(view.identity.Name, *view.operation)
		}
		waitForTalkTimer(ctx, restartPoll)
	}
	ended := *view.binding
	return w.app.settleStopped(ctx, view.identity, &ended)
}

// restartStillRuns says that the stop was asked for, and how the member comes
// back with the settings of this restart once its agent has ended.
func restartStillRuns(name core.Name, operation core.MemberOperation) *output.Failure {
	command := flavor.Binary
	for _, word := range restartResume(operation, false) {
		command += " " + core.CommandWord(word)
	}
	return bindingFailure("PROCESS_ERROR", fmt.Sprintf(
		"%s was asked to stop, but still runs. Once it has ended, bring it back in its pane with: %s -- %s",
		name, command, core.CommandWord(string(name))), 1)
}

func restartStopFailure(name core.Name, failure *output.Failure) *output.Failure {
	if failure.Code == "PROCESS_ERROR" {
		failure.Message = fmt.Sprintf("%s did not stop, so nothing changed.", name)
	}
	return failure
}

// launched reports that the launcher took the restart over: it marks the
// operation as its own before it runs `tmt resume`.
func (w restartWorker) launched(ctx context.Context, within time.Duration, owner core.ProcessIncarnation) bool {
	ended := false
	for until := time.Now().Add(within); time.Now().Before(until); waitForTalkTimer(ctx, restartPoll) {
		view, err := readRestartView(ctx, w.app.store, w.id)
		if err != nil {
			continue
		}
		if view == nil || view.operation == nil || view.operation.ID != w.operationID || view.operation.Finished() || view.operation.Owner == nil {
			return true
		}
		// The launcher that ran it as a child goes on a moment later.
		if !ended && !processAlive(ctx, &owner) {
			ended = true
			if last := time.Now().Add(restartRelayWithin); last.Before(until) {
				until = last
			}
		}
	}
	return false
}

// launchedInShell starts the new agent in the pane of a launcher that ended
// without taking the restart over: one from before a change of the store cannot
// read the operation (#9510). Only tmux can put a program in the place of an idle
// shell; it answers false for everything else, with nothing started.
func (w restartWorker) launchedInShell(ctx context.Context, view restartView, binding core.Binding) bool {
	if binding.Server.Host != "tmux" || w.app.tmux == nil {
		return false
	}
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return false
	}
	client, err := w.app.tmux()
	if err != nil {
		return false
	}
	claimed := false
	if err := w.advance(ctx, func(o *core.MemberOperation) { claimed, o.Owner = o.Owner != nil, nil }); err != nil {
		return false
	}
	if !claimed {
		return true // The launcher took it over at the last moment.
	}
	argv := append([]string{executable}, restartArguments(*view.operation, false, true)...)
	// An unclear answer counts as started: a second one could run beside it, and
	// the watch says so when none comes up.
	return !errors.Is(client.StartInIdleShell(ctx, binding, append(argv, "--", string(w.id))), tmux.ErrShellInUse)
}

// placeAtRisk says, before anything is stopped, that the member may come back in
// another pane: its launcher is older than the store, so it cannot take the
// restart over, and its pane has no free shell for it either. "" when it stays.
// In the built-in terminal it stays, but the terminals that show it are as old
// and may leave it. A move leaves its place on purpose, and nothing shows a
// headless member.
func (app application) placeAtRisk(ctx context.Context, view restartView, operation core.MemberOperation) string {
	binding := view.binding
	if operation.Moves() || view.place() == core.HeadlessHost || binding == nil || binding.Session.LaunchOwner == nil ||
		!processAlive(ctx, binding.Session.Runtime) || !processAlive(ctx, binding.Session.LaunchOwner) {
		return ""
	}
	changed, known := app.store.(interface {
		SchemaChangedAt(context.Context) (time.Time, error)
	})
	if !known {
		return ""
	}
	at, err := changed.SchemaChangedAt(ctx)
	started, parsed := runtime.StartedAt(binding.Session.LaunchOwner.StartIdentity)
	// The token is cut to the second: a launcher that made the store is no older.
	if err != nil || !parsed || !started.Add(time.Second).Before(at) {
		return ""
	}
	if binding.Server.Host == "pty" {
		return fmt.Sprintf("%s was started before the last update of %s, so a terminal that shows it now may go back to its shell while %s runs on. Show it there again with: %s attach -- %s",
			view.identity.Name, flavor.Binary, view.identity.Name, flavor.Binary, core.CommandWord(string(view.identity.Name)))
	}
	if binding.Server.Host == "tmux" && app.tmux != nil {
		if client, err := app.tmux(); err == nil && client.KeepsShell(ctx, *binding, *binding.Session.LaunchOwner) {
			return ""
		}
	}
	return fmt.Sprintf("%s was started before the last update of %s, so it may come back in a new %s pane; %s then stays as it is, without the agent.",
		view.identity.Name, flavor.Binary, binding.Server.Host, binding.PaneID)
}

// launchElsewhere starts the new agent when no launcher is left in the
// member's pane: a member on the built-in host keeps its terminal, any other
// host opens a pane from its launch template.
func (w *restartWorker) launchElsewhere(ctx context.Context, view restartView, binding *core.Binding, ended bool) *output.Failure {
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return bindingFailure("LAUNCH_FAILED", "The new agent was not started: the "+flavor.Binary+" executable could not be located.", 1)
	}
	if op := view.operation; op.Moves() && (op.Host == core.HeadlessHost || op.Host == core.BuiltinHost) {
		return w.launchMoved(ctx, view, binding, executable)
	}
	if binding != nil && binding.Server.Host == "pty" {
		program := append([]string{executable}, append(restartArguments(*view.operation, true, false), "--", string(w.id))...)
		return w.launchBuiltin(ctx, view, *binding, program)
	}
	if binding == nil {
		// Its terminal is gone and its binding with it. The capture remembers
		// that it ran on the built-in host, as for terminal.relaunch.
		if folder, err := workspace.BuiltinMemberFolder(w.root, w.id); err == nil && folder != nil {
			program := append([]string{executable}, append(restartArguments(*view.operation, true, false), "--", string(w.id))...)
			_, err := pty.StartMember(ctx, w.root, program[0], program[1:], *folder)
			return builtinLaunchFailure(err)
		}
	}
	command := core.CommandWord(executable)
	words := restartArguments(*view.operation, false, true)
	if ended && !view.operation.Fresh && view.operation.Driver == view.operation.From {
		// Only the new pane knows its provider's folder, so the conversation is
		// looked for there. A plain resume does that, and moves an ended member.
		words = []string{"resume", "--operation", view.operation.ID}
		words = append(words, restartResume(*view.operation, false)[1:]...)
	}
	for _, word := range append(words, "--", string(w.id)) {
		command += " " + core.CommandWord(word)
	}
	hostName, session, dir := "tmux", "", ""
	environment := os.Environ()
	if binding != nil {
		hostName = binding.Server.Host
		if hostName == "tmux" {
			environment = invoke.OverlayEnv(environment, []string{fmt.Sprintf("TMUX=%s,%d,0", binding.Server.Socket, binding.Server.PID)})
			if client, err := w.app.tmux(); err == nil {
				if panes, err := client.Panes(ctx, binding.Server.Socket); err == nil {
					for _, pane := range panes {
						if pane.Pane.PaneID == binding.PaneID {
							session, dir = pane.Session, pane.CurrentDir
						}
					}
				}
			}
		}
	}
	if session == "" {
		session = flavor.Binary
	}
	lookup := func(string) (string, bool) { return "", false }
	hosts, ok := listHostTemplates(ctx, w.root, lookup).(hostListReport)
	if !ok {
		return bindingFailure("LAUNCH_FAILED", "The new agent was not started: the launch templates could not be read.", 1)
	}
	at := slices.IndexFunc(hosts.Hosts, func(host hostTemplateDocument) bool { return host.Host == hostName && host.Launch != nil })
	if at < 0 {
		return bindingFailure("LAUNCH_FAILED", fmt.Sprintf("The old agent has ended and %s cannot open a pane for the new one. Start it in any terminal with: %s",
			hostName, resumeCommand(view.identity.Name)), 1)
	}
	argv := slices.Clone(hosts.Hosts[at].Launch.Argv)
	for index, word := range argv {
		switch word {
		case hostgrammar.Session:
			argv[index] = session
		case hostgrammar.Command:
			argv[index] = command
		}
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return bindingFailure("LAUNCH_FAILED", "The new agent was not started: "+argv[0]+" was not found.", 1)
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{Path: path, Args: argv[1:], Dir: dir, Env: environment,
		Timeout: 10 * time.Second, MaxOut: 64 * 1024})
	if err != nil || result.ExitCode != 0 {
		return bindingFailure("LAUNCH_FAILED", "The new agent was not started: "+hostName+" could not open a pane.", 1)
	}
	return nil
}

func (w restartWorker) launchBuiltin(ctx context.Context, view restartView, binding core.Binding, program []string) *output.Failure {
	kind := ptyprotocol.RelaunchResume
	if view.operation.Fresh || view.operation.Driver != view.operation.From {
		kind = ptyprotocol.RelaunchNew
	}
	result, err := pty.RelaunchTerminal(ctx, w.root, view.identity, binding, kind, program)
	if errors.Is(err, pty.ErrTerminalEndpointLost) || errors.Is(err, pty.ErrTerminalRelaunchUnsupported) {
		folder, folderErr := workspace.BuiltinMemberFolder(w.root, w.id)
		if folderErr != nil || folder == nil {
			return bindingFailure("LAUNCH_FAILED", "The new agent was not started: no folder is recorded for this member.", 1)
		}
		_, err = pty.StartMember(ctx, w.root, program[0], program[1:], *folder)
		if err == nil {
			_ = pty.CloseLeftMember(ctx, w.root, view.identity, binding)
		}
	}
	if err == nil && result.Exited != nil {
		err = errLaunchEnded
	}
	return builtinLaunchFailure(err)
}

var errLaunchEnded = errors.New("its launch command ended at once")

// builtinLaunchFailure: the launch itself records why it ended, when it got
// that far.
func builtinLaunchFailure(err error) *output.Failure {
	if err == nil {
		return nil
	}
	return bindingFailure("LAUNCH_FAILED", "The new agent was not started: "+err.Error()+".", 1)
}

// restartArguments is the ordinary resume that carries the restart out: in
// the member's own pane, or moving it into the pane that runs the command.
func restartArguments(operation core.MemberOperation, builtin, elsewhere bool) []string {
	args := []string{"--operation", operation.ID}
	if builtin {
		args = append(args, "--host", core.BuiltinHostWord(operation.Host == core.HeadlessHost))
	}
	// The conversation was looked for before anything was stopped, as far as its
	// folder is known. Now its driver decides.
	if !operation.Fresh {
		args = append(args, "--retry")
	}
	resume := restartResume(operation, elsewhere)
	return append(resume[:1:1], append(args, resume[1:]...)...)
}

// restartResume is the resume with the settings that the restart asked for.
func restartResume(operation core.MemberOperation, elsewhere bool) []string {
	args := []string{"resume"}
	switch {
	case operation.Driver != operation.From || operation.Fresh:
		args = append(args, "--driver", string(operation.Driver))
		if operation.Fresh {
			args = append(args, "--new")
		}
	case elsewhere:
		// A restart does not ask about the turn that it ends.
		args = append(args, "--move", "--now")
	}
	for _, option := range [][2]string{{"--model", operation.Model}, {"--effort", operation.Effort}} {
		if option[1] != "" {
			args = append(args, option[0], option[1])
		}
	}
	return args
}

// leftBehind is the word of a restart that is done, but in another place.
func leftBehind(operation core.MemberOperation, place string) string {
	if operation.Left == "" {
		return ""
	}
	return fmt.Sprintf("The new agent runs %s. %s is left without one: it was started before an update of %s.",
		place, operation.Left, flavor.Binary)
}

// watch follows the new agent until it reports itself, ends, or waits for its
// user for so long that a later read has to settle it.
func (w restartWorker) watch(ctx context.Context) *output.Failure {
	arrived, place, failure := w.await(ctx)
	if arrived != notArrived {
		_ = w.advance(ctx, func(o *core.MemberOperation) {
			o.State, o.Reason = core.OperationDone, leftBehind(*o, place)
			if o.Back {
				o.State, o.Reason = core.OperationFailed, backMessage("The new place did not work.", string(o.Driver), "The member", place, arrived)
			} else if o.Moves() && o.Host == core.HeadlessHost && w.was != nil && w.was.Host != "" && w.was.Host != core.BuiltinHost {
				o.Reason = fmt.Sprintf("The member now runs without a terminal. %s pane %s is left at its shell.", w.was.Host, w.was.PaneID)
			}
		})
	}
	return failure
}

// arrival is what is known of the new agent.
type arrival int

const (
	// notArrived without a failure: another process took the operation over,
	// or nothing is known yet.
	notArrived arrival = iota
	// startedThere: it runs, and was started with the conversation, but says so
	// itself only in its next turn. Codex in a terminal is like that.
	startedThere
	// confirmedThere: the agent itself has the conversation.
	confirmedThere
)

// await is watch without the last word.
func (w restartWorker) await(ctx context.Context) (arrival, string, *output.Failure) {
	started := time.Now()
	var launchedAt time.Time
	for time.Since(started) < restartWatchWithin && ctx.Err() == nil {
		view, err := w.view(ctx)
		if errors.Is(err, errOperationTaken) {
			return notArrived, "", nil
		}
		if err == nil {
			running, headless := view.replaced(), view.operation.Host == core.HeadlessHost
			if view.operation.Moves() && view.operation.State != core.OperationNeedsYou && view.operation.Reason != "" {
				return notArrived, "", bindingFailure("LAUNCH_FAILED", view.operation.Reason, 1)
			}
			switch {
			case running && launchedAt.IsZero():
				launchedAt = time.Now()
			case !running && launchedAt.IsZero() && time.Since(started) > restartLaunchWithin:
				return notArrived, "", bindingFailure("LAUNCH_FAILED", "No new agent was started.", 1)
			}
			confirmed := running && (headless && runnerAnswers(ctx, w.root, *view) || !headless && view.ready())
			switch view.replacementState(ctx) {
			case runtime.Gone:
				return notArrived, "", bindingFailure("LAUNCH_FAILED", string(view.operation.Driver)+" ended before it was ready.", 1)
			case runtime.Alive:
				if confirmed {
					return confirmedThere, view.returnPlace(), nil
				}
				if !headless && !view.reportsStart() && time.Since(launchedAt) > restartSettled {
					return startedThere, view.returnPlace(), nil
				}
			}
			if running && !headless && view.operation.State != core.OperationNeedsYou && time.Since(launchedAt) > restartReadyWithin {
				_ = w.advance(ctx, func(o *core.MemberOperation) {
					o.State = core.OperationNeedsYou
					o.Reason = fmt.Sprintf("%s waits. Its pane may ask for a login or trust.", o.Driver)
				})
			}
		}
		pause := restartPoll
		if time.Since(started) > restartReadyWithin {
			pause = time.Second
		}
		waitForTalkTimer(ctx, pause)
	}
	return notArrived, "", nil
}
