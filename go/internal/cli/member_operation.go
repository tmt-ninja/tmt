//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// memberOperationDocument is a member's operation as every surface reads it
// (contracts/identity-status-v1.md, "Member operation").
type memberOperationDocument struct {
	ID            string                    `json:"id"`
	Kind          core.MemberOperationKind  `json:"kind"`
	State         core.MemberOperationState `json:"state"`
	Driver        core.DriverName           `json:"driver,omitempty"`
	From          core.DriverName           `json:"from,omitempty"`
	Model         string                    `json:"model,omitempty"`
	Effort        string                    `json:"effort,omitempty"`
	Fresh         bool                      `json:"fresh,omitempty"`
	Host          string                    `json:"host,omitempty"`
	FromHost      string                    `json:"fromHost,omitempty"`
	Reason        string                    `json:"reason,omitempty"`
	RequestedAtMs uint64                    `json:"requestedAtMs"`
	SinceMs       uint64                    `json:"sinceMs"`
	whenIdle      bool
	recovering    bool
}

// command repeats the requested change unless the return could not start.
// In that case the first step is to get the agent back where it ran.
func (o memberOperationDocument) command(name core.Name) string {
	words := []string{flavor.Binary, string(o.Kind)}
	if o.recovering {
		// The move stopped its agent, and the return could not even start.
		// Only the two built-in destinations are valid --host arguments.
		if o.FromHost == core.BuiltinHost || o.FromHost == core.HeadlessHost {
			words = append(words, "--host", o.FromHost)
		}
		return strings.Join(append(words, "--", core.CommandWord(string(name))), " ")
	}
	if o.Driver != o.From {
		words = append(words, "--driver", core.CommandWord(string(o.Driver)))
	}
	for _, option := range [][2]string{{"--model", o.Model}, {"--effort", o.Effort}} {
		if option[1] != "" {
			words = append(words, option[0], core.CommandWord(option[1]))
		}
	}
	if o.FromHost != "" {
		words = append(words, "--host", o.Host)
		if !o.whenIdle && o.FromHost == core.HeadlessHost && o.Host == core.BuiltinHost {
			words = append(words, "--now")
		}
	}
	if o.Fresh {
		words = append(words, "--new")
	}
	if o.whenIdle {
		words = append(words, "--when-idle")
	}
	return strings.Join(append(words, "--", core.CommandWord(string(name))), " ")
}

func projectOperation(o core.MemberOperation) *memberOperationDocument {
	recovering := o.Back && o.State == core.OperationFailed && o.Stopped && !o.Launched
	if o.Back {
		// Going back is how it failed. What was asked for is the other way.
		o.Host, o.FromHost = o.FromHost, o.Host
	}
	return &memberOperationDocument{ID: o.ID, Kind: o.Kind, State: o.State, Driver: o.Driver, From: o.From, Model: o.Model,
		Effort: o.Effort, Fresh: o.Fresh, Host: o.Host, FromHost: o.FromHost, Reason: o.Reason, RequestedAtMs: o.RequestedAtMs, SinceMs: o.SinceMs, whenIdle: o.WhenIdle, recovering: recovering}
}

func readOperation(tx ports.StoreTx, id core.IdentityID) (*core.MemberOperation, error) {
	metadata, err := tx.Identities().ReadMetadata(id)
	if err != nil {
		return nil, err
	}
	return core.ReadMemberOperation(metadata[core.MemberOperationKey]), nil
}

// readOperations reads the members that have an operation.
func readOperations(tx ports.StoreTx) (map[core.IdentityID]core.MemberOperation, error) {
	identities, err := tx.Identities().ListMatchingMetadata([]core.MetadataFilter{{Key: core.MemberOperationKey}})
	if err != nil {
		return nil, err
	}
	operations := make(map[core.IdentityID]core.MemberOperation, len(identities))
	for _, identity := range identities {
		operation, err := readOperation(tx, identity.ID)
		if err != nil {
			return nil, err
		}
		if operation != nil {
			operations[identity.ID] = *operation
		}
	}
	return operations, nil
}

func writeOperation(tx ports.StoreTx, id core.IdentityID, next *core.MemberOperation) error {
	change := core.MetadataChange{Key: core.MemberOperationKey}
	if next != nil {
		document, ok := next.Document()
		if !ok {
			return core.ErrMetadataValue
		}
		change.Value = &document
	}
	_, err := tx.Identities().ApplyMetadata(id, []core.MetadataChange{change})
	return err
}

// replaceOperation records next, or removes the record, while the member
// still has the operation the caller read: false when it moved on.
func (app application) replaceOperation(ctx context.Context, id core.IdentityID, read, next *core.MemberOperation) (bool, error) {
	var replaced bool
	err := app.store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := readOperation(tx, id)
		if err != nil {
			return err
		}
		if (current == nil) != (read == nil) || current != nil && (current.ID != read.ID || current.State != read.State) {
			return nil
		}
		replaced = true
		return writeOperation(tx, id, next)
	})
	return replaced && err == nil, err
}

// updateOperation changes the member's operation when it is still the one
// named; change answers false to leave it.
func (app application) updateOperation(ctx context.Context, id core.IdentityID, operationID string, change func(*core.MemberOperation) bool) error {
	return app.store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := readOperation(tx, id)
		if err != nil {
			return err
		}
		if current == nil || current.ID != operationID {
			return errOperationTaken
		}
		state := current.State
		if !change(current) {
			return errOperationTaken
		}
		if current.State != state {
			current.SinceMs = uint64(wallClock{}.NowMs())
		}
		return writeOperation(tx, id, current)
	})
}

func (app application) failOperation(ctx context.Context, id core.IdentityID, operationID, reason string) error {
	return app.updateOperation(ctx, id, operationID, func(operation *core.MemberOperation) bool {
		if operation.Finished() {
			return false
		}
		operation.State, operation.Reason, operation.Owner = core.OperationFailed, reason, nil
		return true
	})
}

// startMemberOperation starts one worker. An operation can need several, one
// for each turn end it waited for, so every worker has a log of its own.
func startMemberOperation(ctx context.Context, root home.Root, id core.IdentityID, operationID string) error {
	return startNoticeWorker(ctx, root, "member-operations/"+talkUUID()+".log", "__member-operation", string(id), operationID)
}

// settledOperation is the record as it reads now. A worker that is gone left
// its operation unfinished, and an agent that waited for its user reports
// itself, or ends, after its worker stopped watching. store tells a worker that
// finished since view was read: the answer is then the record as view has it,
// because a newer one would stand beside an older place of the member (#9620).
func settledOperation(ctx context.Context, store ports.Store, view restartView) *memberOperationDocument {
	if view.operation == nil {
		return nil
	}
	if view.operation.Working() && view.operation.Worker != nil && !processAlive(ctx, view.operation.Worker) {
		now, err := readRestartView(ctx, store, view.identity.ID)
		if err == nil && now != nil && (now.operation == nil || now.operation.ID != view.operation.ID ||
			now.operation.State != view.operation.State || now.replaced() != view.replaced()) {
			return projectOperation(*view.operation)
		}
	}
	operation := *view.operation
	settle := func(state core.MemberOperationState, reason string) {
		operation.State, operation.Reason = state, reason
	}
	// A worker that ended before it took the operation left no process here.
	unclaimed := operation.Worker == nil && uint64(wallClock{}.NowMs()) < operation.SinceMs+uint64(restartLaunchWithin.Milliseconds())
	switch {
	case operation.Working() && !unclaimed && !processAlive(ctx, operation.Worker):
		if operation.State == core.OperationStarting && view.ready() && view.replacementState(ctx) == runtime.Alive {
			settle(core.OperationDone, leftBehind(operation, view.returnPlace()))
			if operation.Back {
				settle(core.OperationFailed, backMessage("The new place did not work.", string(operation.Driver), "The member", view.returnPlace(), confirmedThere))
			}
		} else if settle(core.OperationFailed, "The restart was interrupted."); operation.Moves() && operation.Stopped {
			operation.Reason = "The restart was interrupted after the old agent had ended. TMT goes on with it when any member's turn ends."
		}
	case operation.State == core.OperationNeedsYou:
		state := view.replacementState(ctx)
		if !view.replaced() || state == runtime.Gone {
			settle(core.OperationFailed, string(operation.Driver)+" ended before it was ready.")
		} else if state == runtime.Alive && view.ready() {
			settle(core.OperationDone, leftBehind(operation, view.returnPlace()))
		}
	}
	row := projectOperation(operation)
	if row.recovering {
		// A board has only the reason to show. Add the command after the
		// stored reason was bounded, so a long error cannot cut it off.
		row.Reason += " Bring it back with: " + row.command(view.identity.Name)
	}
	return row
}

// continueWaitingOperations starts what waited for a turn to end. Every turn
// end looks at every waiting member, so one missed end is made up by the next.
// The member whose session just ended its turn may still read as working: its
// report is published after this, and the worker waits for it.
func (app application) continueWaitingOperations(ctx context.Context, root home.Root, ended string) {
	if app.store == nil && !storage.HasWaitingMemberOperation(ctx, root) {
		return
	}
	app, closeStore, failure := app.openRestartStore(ctx, root)
	if failure != nil {
		return
	}
	defer closeStore()
	var operations map[core.IdentityID]core.MemberOperation
	if app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		operations, err = readOperations(tx)
		return err
	}) != nil {
		return
	}
	for id, operation := range operations {
		if operation.State == core.OperationStarting && operation.Moves() && !processAlive(ctx, operation.Worker) {
			_ = startMemberOperation(ctx, root, id, operation.ID) // Its worker ended halfway.
			continue
		}
		if operation.State != core.OperationWaiting {
			continue
		}
		if view, err := readRestartView(ctx, app.store, id); err == nil && view != nil &&
			(!view.working() || ended != "" && view.binding.Session.ProviderSessionID != nil && *view.binding.Session.ProviderSessionID == ended) {
			_ = startMemberOperation(ctx, root, id, operation.ID)
		}
	}
}

// operationLaunch is what one run or resume knows for a member operation:
// the identity it launched and the refusal it printed.
type operationLaunch struct {
	identity core.IdentityID
	refusal  *output.Failure
	// unrecorded: a newer tmt upgraded the store, so the exit is not in it.
	unrecorded bool
	// headless: this launch gives the agent no screen.
	headless bool
	// place is the built-in host as --host names it, or empty for a pane.
	place string
}

// startsFor says whether this launch is the one that a moving operation waits
// for. One that failed can end after the member began to go back.
func (l operationLaunch) startsFor(o core.MemberOperation) bool {
	if !o.Moves() {
		return true
	}
	if o.Host == core.HeadlessHost || o.Host == core.BuiltinHost {
		return l.place == o.Host
	}
	return l.place == ""
}

// headless reports a launch without a screen.
func (app application) headless() bool {
	return app.operationLaunch != nil && app.operationLaunch.headless
}

// refuseLaunch prints a launch refusal, which also names the result of the
// operation that asked for this launch.
func (app application) refuseLaunch(stdout, stderr io.Writer, failure *output.Failure) int {
	if app.operationLaunch != nil {
		app.operationLaunch.refusal = failure
	}
	return publish(stdout, stderr, failure, false)
}

// runMemberLaunch runs one run or resume. Its agent may end because a restart
// stopped it: this launcher then runs the resume that starts the next one, in
// the same pane, folder and environment. Each launch is a process of its own,
// because Core admits one agent for each launcher.
func (app application) runMemberLaunch(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer,
	launch func(application, context.Context, home.Root, invocation, io.Writer, io.Writer) int,
) int {
	if app.operationLaunch == nil {
		app.operationLaunch = &operationLaunch{}
	}
	app.operationLaunch.headless = inv.headless
	if inv.options["host"] == core.BuiltinHost {
		app.operationLaunch.place = inv.builtinHostWord()
	}
	var terminal *term.State
	if app.stdin != nil {
		terminal, _ = term.GetState(int(app.stdin.Fd()))
	}
	if failure := app.takeLaunch(ctx, root, inv); failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	status := launch(app, ctx, root, inv, stdout, stderr)
	id := app.operationLaunch.identity
	if operation := inv.options["operation"]; operation != "" && len(inv.operands) > 0 {
		app.settleOperationLaunch(ctx, root, core.IdentityID(inv.operands[0]), operation, status)
	}
	if status != 0 && inv.path[0] == "resume" && len(inv.operands) > 0 {
		reason := fmt.Sprintf("its agent ended with exit status %d, and its pane shows the rest", status)
		if refusal := app.operationLaunch.refusal; refusal != nil {
			reason = refusal.Message
		}
		workspace.TellStartRefusal(root, inv.operands[0], reason)
	}
	// A relayed resume ends with its agent; the launcher above it goes on, so
	// a member that restarts often keeps the same two processes.
	if inv.has("relayed") {
		return status
	}
	unrecorded := app.operationLaunch.unrecorded
	if id == "" || !app.processEntry {
		if unrecorded {
			warnUnrecordedExit(stderr)
		}
		return status
	}
	for owner := ownNoticeProcess(ctx); owner != nil; {
		arguments, newer := app.takeOver(ctx, root, id, *owner)
		if newer {
			arguments = askCurrentToTakeOver(ctx, root, id, *owner)
			unrecorded = true
		}
		if arguments == nil {
			break
		}
		unrecorded = false
		if terminal != nil {
			_ = term.Restore(int(app.stdin.Fd()), terminal)
		}
		// An agent that a signal ended may leave its input modes behind:
		// mouse, focus, paste, keyboard protocol, a hidden cursor.
		_, _ = io.WriteString(stdout, "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1004l\x1b[?2004l\x1b[<u\x1b[?25h\x1b[0m\r\n")
		status, owner = app.relayLaunch(ctx, arguments, stdout, stderr)
	}
	if unrecorded {
		warnUnrecordedExit(stderr)
	}
	return status
}

func warnUnrecordedExit(stderr io.Writer) {
	_ = warn(stderr, "command exited, but a newer "+flavor.Binary+" upgraded identity storage while it ran, so this exit was not recorded; no command was retried.")
	_ = clistyle.WriteHint(stderr, outputTerminal(stderr), "to continue this pane's remembered session, use the current "+flavor.Binary+": "+flavor.Binary+" resume")
}

// takeOverCommand is how a launcher that is older than the store asks the tmt
// installed now for its member's restart: takeOver, with the resume as JSON
// words. A launcher runs for as long as its agent, so over many upgrades
// (#9510); an installed tmt therefore has to keep answering it.
const takeOverCommand = "__member-take-over"

// askCurrentToTakeOver answers nil when the installed tmt is this one, does not
// know the command or has nothing for this launcher.
func askCurrentToTakeOver(ctx context.Context, root home.Root, id core.IdentityID, owner core.ProcessIncarnation) []string {
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return nil
	}
	result, err := (process.Runner{}).Run(context.WithoutCancel(ctx), ports.ProcessSpec{Path: executable,
		Args:    []string{takeOverCommand, "--", string(id), strconv.FormatUint(owner.PID, 10), owner.StartIdentity},
		Env:     invoke.OverlayEnv(os.Environ(), []string{flavor.EnvHome + "=" + root.Dir}),
		Timeout: restartStoppedWithin + time.Second, MaxOut: 64 * 1024})
	var arguments []string
	if err != nil || result.ExitCode != 0 || json.Unmarshal(result.Stdout, &arguments) != nil || len(arguments) == 0 {
		return nil
	}
	return arguments
}

// runTakeOver answers askCurrentToTakeOver.
func (app application) runTakeOver(ctx context.Context, root home.Root, inv invocation, stdout io.Writer) int {
	pid, err := strconv.ParseUint(inv.operands[1], 10, 31)
	if err != nil {
		return 1
	}
	arguments, _ := app.takeOver(ctx, root, core.IdentityID(inv.operands[0]), core.ProcessIncarnation{PID: pid, StartIdentity: inv.operands[2]})
	if arguments == nil || json.NewEncoder(stdout).Encode(arguments) != nil {
		return 1
	}
	return 0
}

// relayLaunch runs one resume as this launcher's child in its place in the
// terminal, and answers its exit status and which process it was.
func (app application) relayLaunch(ctx context.Context, arguments []string, stdout, stderr io.Writer) (int, *core.ProcessIncarnation) {
	executable, err := invoke.CoreExecutable()
	if err != nil {
		_ = warn(stderr, fmt.Sprintf("could not start the next agent here: %v", err))
		return 1, nil
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	held := process.HoldChildSignals()
	defer held.Release()
	child := exec.Command(executable, arguments...)
	child.Stdin, child.Stdout, child.Stderr = app.stdin, stdout, stderr
	if err := child.Start(); err != nil {
		_ = warn(stderr, fmt.Sprintf("could not start the next agent here: %v", err))
		return 1, nil
	}
	held.Forward(child.Process)
	started := noticeProcess(ctx, child.Process.Pid)
	return process.ForegroundExit(child.Wait()), started
}

// takeLaunch refuses a start whose operation is no longer on record, and has
// this launcher take a moving one before it starts an agent. Only one can, and none once the member goes back, so a launch that
// comes late or twice never puts a second agent into the conversation.
func (app application) takeLaunch(ctx context.Context, root home.Root, inv invocation) *output.Failure {
	id := inv.options["operation"]
	if id == "" || len(inv.operands) == 0 {
		return nil
	}
	app, closeStore, failure := app.openOwnRestartStore(ctx, root)
	if failure != nil {
		return failure
	}
	defer closeStore()
	// Without its own record it belongs to a restart that is over.
	self, wanted := ownNoticeProcess(ctx), false
	err := app.updateOperation(ctx, core.IdentityID(inv.operands[0]), id, func(operation *core.MemberOperation) bool {
		if !operation.Moves() {
			wanted = true
			return false
		}
		wanted = self != nil && operation.State == core.OperationStarting && operation.Owner == nil && app.operationLaunch.startsFor(*operation)
		operation.Owner = self
		return wanted
	})
	if !wanted || err != nil && !errors.Is(err, errOperationTaken) {
		return bindingFailure("OPERATION_NOT_STARTED", "This start belongs to a restart that has ended or goes on elsewhere. No agent was started here.", 1)
	}
	return nil
}

// settleOperationLaunch records why the launch of an operation ended before
// its agent was ready. A finished operation is left alone.
func (app application) settleOperationLaunch(ctx context.Context, root home.Root, id core.IdentityID, operationID string, status int) {
	app, closeStore, failure := app.openOwnRestartStore(ctx, root)
	if failure != nil {
		return
	}
	defer closeStore()
	_ = app.updateOperation(ctx, id, operationID, func(operation *core.MemberOperation) bool {
		if operation.Finished() || operation.Moves() != (operation.Owner != nil) {
			return false
		}
		if self := ownNoticeProcess(ctx); operation.Moves() && (self == nil || *operation.Owner != *self) {
			return false // Another launch has taken it.
		}
		if !operation.Moves() {
			operation.State = core.OperationFailed
		} // Else the worker reads the reason, and says how the move ended.
		operation.Reason = fmt.Sprintf("%s ended before it was ready (exit status %d). Its pane shows why.", operation.Driver, status)
		if refusal := app.operationLaunch.refusal; refusal != nil {
			operation.Reason = refusal.Message
		}
		return true
	})
}

// openOwnRestartStore opens a store after a launch closed the invocation's.
func (app application) openOwnRestartStore(ctx context.Context, root home.Root) (application, func(), *output.Failure) {
	app.store = nil
	return app.openRestartStore(ctx, root)
}

// takeOver claims the member's restart after the agent that owner launched has
// ended, and answers the resume to run here; nil when none is meant for it.
// newer says that this tmt is too old for the store.
func (app application) takeOver(ctx context.Context, root home.Root, id core.IdentityID, owner core.ProcessIncarnation) (arguments []string, newer bool) {
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), restartStoppedWithin)
	defer cancel()
	store, err := storage.Open(bounded, root)
	if err != nil {
		return nil, storage.IsNewerSchema(err)
	}
	defer store.Close()
	app.store = store
	view, err := readRestartView(bounded, app.store, id)
	if err != nil || view == nil || view.operation == nil {
		return nil, false
	}
	operation := *view.operation
	waited := operation.State == core.OperationWaiting
	if waited && operation.Moves() {
		// The next agent starts in another place, which is the worker's to do.
		_ = startMemberOperation(bounded, root, id, operation.ID)
		return nil, false
	}
	switch {
	case operation.State == core.OperationStarting && !operation.Moves() && operation.Owner != nil && *operation.Owner == owner:
		// The worker is still recording the stop, which the resume builds on.
		for !view.operation.Stopped {
			waitForTalkTimer(bounded, restartPoll)
			if view, err = readRestartView(bounded, app.store, id); err != nil || view == nil || view.operation == nil ||
				view.operation.ID != operation.ID || view.operation.State != core.OperationStarting {
				return nil, false
			}
			if !processAlive(bounded, view.operation.Worker) {
				break
			}
		}
	case waited && view.binding != nil && view.binding.Session.LaunchOwner != nil && *view.binding.Session.LaunchOwner == owner:
	default:
		return nil, false
	}
	if app.updateOperation(bounded, id, operation.ID, func(current *core.MemberOperation) bool {
		if current.State != operation.State || !waited && (current.Owner == nil || *current.Owner != owner) {
			return false
		}
		current.State, current.Owner = core.OperationStarting, nil
		if view.binding != nil {
			current.Runtime = view.binding.Session.Runtime
		}
		return true
	}) != nil {
		return nil, false
	}
	if waited {
		_ = startMemberOperation(bounded, root, id, operation.ID)
	}
	builtin := view.binding != nil && view.binding.Server.Host == "pty"
	return append(restartArguments(operation, builtin, false), "--relayed", "--", string(id)), false
}

// restarting: the member's agent was just replaced by an operation, so an
// unrecorded exit of the old one is expected.
func (app application) restarting(ctx context.Context, root home.Root, id core.IdentityID) bool {
	app, closeStore, failure := app.openOwnRestartStore(context.WithoutCancel(ctx), root)
	if failure != nil {
		return false
	}
	defer closeStore()
	view, err := readRestartView(context.WithoutCancel(ctx), app.store, id)
	return err == nil && view != nil && view.operation != nil && !view.operation.Finished()
}
