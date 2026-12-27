//go:build darwin || linux

package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// checkHeadless says what a headless start would miss, before anything of the
// member is stopped.
func (app application) checkHeadless(ctx context.Context, root home.Root, view restartView, plan *startOptionsPlan) (string, *output.Failure) {
	settings, err := loadSettings(root)
	if err != nil {
		return "", configFileFailure(err)
	}
	if settings[headlessSetting].value != true {
		return "", headlessDisabled()
	}
	folder := app.memberFolder(root, view)
	if folder == "" {
		return "", restartRefusal("RESUME_UNAVAILABLE", "TMT does not know the folder of "+string(view.identity.Name)+". Nothing was stopped.")
	}
	words, ok := plan.give(folder, nil)
	if !ok {
		return "", startOptionsUnavailable()
	}
	return checkCodexHeadless(ctx, folder, words, "Nothing was stopped.")
}

// headlessCheck answers the board before a person chooses: what
// "restart --host headless" would say now, or nil.
func (app application) headlessCheck(ctx context.Context, root home.Root, id core.IdentityID) (string, *output.Failure, error) {
	view, err := readRestartView(ctx, app.store, id)
	if err != nil || view == nil {
		return "", nil, cmp.Or(err, errAgentReplaced)
	}
	inv := invocation{operands: []string{string(id)}, options: map[string]string{"host": core.HeadlessHost}}
	inv.settleHeadless()
	_, reviewer, failure := app.planRestart(ctx, root, *view, inv, io.Discard)
	return reviewer, failure, nil
}

// checkCodexHeadless asks Codex itself, which records nothing for it.
func checkCodexHeadless(ctx context.Context, folder string, options []string, effect string) (string, *output.Failure) {
	path, err := exec.LookPath(string(core.DriverCodex))
	if err != nil {
		return "", bindingFailure("LAUNCH_FAILED", "codex is not installed here. "+effect, 1)
	}
	plan, err := channel.PlanCodexLaunch(ports.ProcessSpec{Path: path, Args: options, Dir: folder, Env: os.Environ()}, folder, "")
	if err != nil {
		return "", headlessOptions(effect)
	}
	launch := plan.Headless()
	reviewer, err := headless.CheckCodex(ctx, runtime.Observer{Process: process.Runner{}}, launch.Server, launch.Reviewer)
	if err != nil {
		return "", headlessStartFailure(err, effect)
	}
	return reviewer, nil
}

// memberFolder is the folder of the running agent, or the last one recorded.
func (app application) memberFolder(root home.Root, view restartView) string {
	if view.binding != nil && view.binding.Session.Runtime != nil {
		if folder, ok := runtime.Folder(int(view.binding.Session.Runtime.PID)); ok {
			return folder
		}
	}
	if folder, err := workspace.BuiltinMemberFolder(root, view.identity.ID); err == nil && folder != nil {
		return *folder
	}
	return ""
}

// launchMoved starts the next agent on the built-in host, in a terminal or
// headless, whatever place the member had. The supervisor learns which from
// the program that it is told to start, so no launcher of the old place does.
func (w *restartWorker) launchMoved(ctx context.Context, view restartView, binding *core.Binding, executable string) *output.Failure {
	outside := binding != nil && binding.Server.Host != core.BuiltinHost
	args := append(restartArguments(*view.operation, true, outside), "--", string(w.id))
	folder := ""
	if w.was != nil {
		folder = w.was.Folder
	}
	if folder == "" {
		var err error
		if folder, err = invoke.HomeDir(); err != nil {
			return builtinLaunchFailure(err)
		}
	}
	_, err := w.app.launchBuiltIn(ctx, w.root, executable, args, string(w.id), string(view.identity.Name), filepath.Clean(folder), !view.operation.Fresh, io.Discard)
	if _, late := errors.AsType[*pty.LaunchUnconfirmed](err); late {
		return nil // The watch sees whether it comes.
	}
	return builtinLaunchFailure(err)
}

// Only a verified supervisor reporting the exit of the bound child proves
// that its terminal is free. A missing process or a failed probe does not.
// The launch still verifies the binding again on its own connection.
func waitForReturnTerminal(ctx context.Context, read func(context.Context) (pty.TerminalState, error)) error {
	check, cancel := context.WithTimeout(ctx, settleLaunchLimit)
	defer cancel()
	for ; check.Err() == nil; waitPoll(check, endingAgentPoll) {
		state, err := read(check)
		if err == nil {
			if state.Shell {
				return errors.New("the terminal has a shell")
			}
			if state.Ended != nil {
				return check.Err()
			}
		}
	}
	return check.Err()
}

// goBack takes a member whose new place failed back to the one it had, with
// its conversation, and says so. Any other failure stays what it is.
func (w *restartWorker) goBack(ctx context.Context, failure *output.Failure) *output.Failure {
	view, err := w.view(ctx)
	if err != nil || !view.operation.Moves() || view.operation.Back || !view.operation.Stopped {
		return failure
	}
	// Its launcher knows best why, and may still be about to say it.
	for until := time.Now().Add(2 * time.Second); view.operation.Reason == "" && view.operation.Owner != nil && time.Now().Before(until); {
		waitForTalkTimer(ctx, restartPoll)
		if view, err = w.view(ctx); err != nil {
			return failure
		}
	}
	reason, name := failure.Message, string(view.identity.Name)
	// A launch that nobody has taken finds, once the operation goes back, that
	// it is not wanted. One that was taken goes on as long as its launcher lives.
	ended := view.replaced() && !processAlive(ctx, view.binding.Session.Runtime)
	coming := view.operation.Owner != nil && view.operation.Reason == "" && !ended && processAlive(ctx, view.operation.Owner)
	taken := view.operation.Owner
	if !coming && w.advance(ctx, func(o *core.MemberOperation) {
		if coming = !reflect.DeepEqual(o.Owner, taken); coming {
			return // Somebody took it just now.
		}
		o.Host, o.FromHost, o.Back = o.FromHost, o.Host, true
		o.State, o.Owner, o.Reason, o.Launched = core.OperationStarting, nil, "", false
		if view.binding != nil {
			o.Runtime = view.binding.Session.Runtime
		}
	}) != nil {
		return failure
	}
	if coming {
		// Two agents must never go on in one conversation.
		again := flavor.Binary + " restart"
		if back := view.operation.FromHost; back == core.BuiltinHost || back == core.HeadlessHost {
			again += " --host " + back
		}
		failure.Message = fmt.Sprintf("%s The new start did not answer and may still come, so %s was not started again where it was. If %s ls shows no agent for it, run: %s -- %s",
			reason, name, flavor.Binary, again, core.CommandWord(name))
		return failure
	}
	if view.operation.Reason != "" {
		reason = view.operation.Reason
	}
	if view, err = w.view(ctx); err != nil {
		return failure
	}
	failed := view.binding
	arrived, place, again := notArrived, "", w.launch(ctx, *view, w.formerBinding(), false)
	if again == nil {
		arrived, place, again = w.await(ctx)
	}
	switch {
	case again != nil:
		failure.Message = name + " could not be brought back. " + again.Message + " " + reason
		return failure
	case arrived == notArrived:
		failure.Message = reason + " " + name + " has not confirmed a return yet. Look at it with: " +
			flavor.Binary + " ls -- " + core.CommandWord(name)
		return failure
	}
	if failed != nil && failed.Server.Host == core.BuiltinHost && (w.was == nil || failed.PaneID != w.was.PaneID) {
		// Nobody can reach the terminal of the start that failed any more.
		_ = pty.CloseLeftMember(ctx, w.root, view.identity, *failed)
	}
	failure.Message = backMessage(reason, string(view.operation.Driver), name, place, arrived)
	return failure
}

// returnPlace uses the binding that answered, not the pane saved before the move.
func (view restartView) returnPlace() string {
	switch view.operation.Host {
	case core.HeadlessHost:
		return "without a terminal"
	case core.BuiltinHost:
		return "in the built-in terminal"
	}
	return fmt.Sprintf("in a new %s window (pane %s)", view.binding.Server.Host, view.binding.PaneID)
}

// backMessage is how a move ends whose member went back. It says no more than
// the agent has confirmed.
func backMessage(reason, driver, name, place string, arrived arrival) string {
	if arrived == startedThere {
		return reason + " " + name + " was started again " + place + ", in its conversation. " + driver + " confirms that with its next turn."
	}
	return reason + " " + name + " is back " + place + ", with its conversation."
}

// keepPlace records where the member runs, before anything of it is stopped.
func (w restartWorker) keepPlace(ctx context.Context) *output.Failure {
	document, ok := w.was.Document()
	if !ok {
		return bindingFailure("RESTART_FAILED", "The path of its folder is too long to move the member safely. Nothing was stopped.", 1)
	}
	if err := w.app.store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Identities().ApplyMetadata(w.id, []core.MetadataChange{{Key: core.MemberPlaceKey, Value: &document}})
		return err
	}); err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not record where the member runs. Nothing was stopped.", 1)
	}
	return nil
}

// formerBinding is where the member ran before the move.
func (w restartWorker) formerBinding() *core.Binding {
	if w.was == nil || w.was.Host == "" {
		return nil
	}
	return &core.Binding{PaneID: w.was.PaneID, Server: core.ServerEvidence{Host: w.was.Host, Socket: w.was.Socket, PID: w.was.PID}}
}

func (w restartWorker) place(ctx context.Context) (place *core.MemberPlace, err error) {
	err = w.app.store.Read(ctx, func(tx ports.StoreTx) error {
		metadata, err := tx.Identities().ReadMetadata(w.id)
		place = core.ReadMemberPlace(metadata[core.MemberPlaceKey], w.operationID)
		return err
	})
	return place, err
}

// goOn carries on a move whose worker ended halfway. What the record does not
// prove is not done a second time: two agents must never share a conversation.
func (w *restartWorker) goOn(ctx context.Context, view restartView) *output.Failure {
	operation := *view.operation
	place, err := w.place(ctx)
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not access member state.", 1)
	}
	if w.was = place; place == nil && operation.Owner == nil {
		return bindingFailure("LAUNCH_FAILED", "The restart was interrupted, and TMT no longer knows where the member ran.", 1)
	}
	if !operation.Stopped {
		if processAlive(ctx, operation.Runtime) {
			// It still runs, so nothing has happened yet.
			if w.advance(ctx, func(o *core.MemberOperation) {
				o.State, o.Worker, o.Owner, o.Runtime = core.OperationWaiting, nil, nil, nil
			}) != nil {
				return nil
			}
			return w.run(ctx)
		}
		if view.binding != nil {
			ended := *view.binding
			if failure := w.app.settleStopped(ctx, view.identity, &ended); failure != nil {
				return failure
			}
		}
		if w.advance(ctx, func(o *core.MemberOperation) { o.Stopped = true }) != nil {
			return nil
		}
	}
	// The launch may never have been asked for. Its launcher takes the
	// operation before it starts an agent, so asking again is safe: only one
	// can take it.
	taken := operation.Owner != nil
	for until := time.Now().Add(restartTakeOverWithin); operation.Launched && !taken && time.Now().Before(until); {
		waitForTalkTimer(ctx, restartPoll)
		now, err := w.view(ctx)
		if err != nil {
			return nil
		}
		taken = now.operation.Owner != nil
	}
	if taken {
		return w.watch(ctx)
	}
	binding := view.binding
	if operation.Back {
		binding = w.formerBinding()
	}
	if failure := w.launch(ctx, view, binding, false); failure != nil {
		return failure
	}
	return w.watch(ctx)
}

// runnerAnswers: the runner's agent has the conversation that was asked for.
func runnerAnswers(ctx context.Context, root home.Root, view restartView) bool {
	stream, err := headless.ReadStream(ctx, root, view.binding.PaneID, 0, 0)
	return err == nil && (view.operation.Fresh || view.resume.Selected == nil || stream.Conversation == view.resume.Selected.ProviderSession)
}
