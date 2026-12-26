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
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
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
func (app application) checkHeadless(ctx context.Context, root home.Root, view restartView, plan *startOptionsPlan) *output.Failure {
	settings, err := loadSettings(root)
	if err != nil {
		return configFileFailure(err)
	}
	if settings[headlessSetting].value != true {
		return headlessDisabled()
	}
	folder := app.memberFolder(root, view)
	if folder == "" {
		return restartRefusal("RESUME_UNAVAILABLE", "TMT does not know the folder of "+string(view.identity.Name)+". Nothing was stopped.")
	}
	words, ok := plan.give(folder, nil)
	if !ok {
		return startOptionsUnavailable()
	}
	return checkCodexHeadless(ctx, folder, words, "Nothing was stopped.")
}

// headlessCheck answers the board before a person chooses: what
// "restart --host headless" would say now, or nil.
func (app application) headlessCheck(ctx context.Context, root home.Root, id core.IdentityID) (*output.Failure, error) {
	view, err := readRestartView(ctx, app.store, id)
	if err != nil || view == nil {
		return nil, cmp.Or(err, errAgentReplaced)
	}
	inv := invocation{operands: []string{string(id)}, options: map[string]string{"host": core.HeadlessHost}}
	inv.settleHeadless()
	_, failure := app.planRestart(ctx, root, *view, inv, io.Discard)
	return failure, nil
}

// checkCodexHeadless asks Codex itself, which records nothing for it.
func checkCodexHeadless(ctx context.Context, folder string, options []string, effect string) *output.Failure {
	path, err := exec.LookPath(string(core.DriverCodex))
	if err != nil {
		return bindingFailure("LAUNCH_FAILED", "codex is not installed here. "+effect, 1)
	}
	plan, err := channel.PlanCodexLaunch(ports.ProcessSpec{Path: path, Args: options, Dir: folder, Env: os.Environ()}, folder, "")
	if err != nil {
		return headlessOptions(effect)
	}
	if err := headless.CheckCodex(ctx, plan.Headless().Server); err != nil {
		return headlessStartFailure(err, effect)
	}
	return nil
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
	folder := w.folder
	if folder == "" {
		var err error
		if folder, err = invoke.HomeDir(); err != nil {
			return builtinLaunchFailure(err)
		}
	}
	_, err := w.app.launchBuiltIn(ctx, w.root, executable, args, string(w.id), string(view.identity.Name), filepath.Clean(folder), !view.operation.Fresh, io.Discard)
	if _, late := errors.AsType[*pty.LaunchUnconfirmed](err); late {
		w.unconfirmed = true
		return nil // The watch sees whether it comes.
	}
	return builtinLaunchFailure(err)
}

// goBack takes a member whose new place failed back to the one it had, with
// its conversation, and says so. Any other failure stays what it is.
func (w *restartWorker) goBack(ctx context.Context, failure *output.Failure) *output.Failure {
	view, err := w.view(ctx)
	if err != nil || !view.operation.Moves() || view.operation.Back || !view.operation.Stopped {
		return failure
	}
	// Its launcher knows best why, and may still be about to say it.
	for until := time.Now().Add(2 * time.Second); view.operation.Reason == "" && !w.unconfirmed && time.Now().Before(until); {
		waitForTalkTimer(ctx, restartPoll)
		if view, err = w.view(ctx); err != nil {
			return failure
		}
	}
	reason, name := failure.Message, string(view.identity.Name)
	if w.unconfirmed && view.operation.Reason == "" && !view.replaced() {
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
	if w.advance(ctx, func(o *core.MemberOperation) {
		o.Host, o.FromHost, o.Back = o.FromHost, o.Host, true
		o.State, o.Owner, o.Reason = core.OperationStarting, nil, ""
		if view.binding != nil {
			o.Runtime = view.binding.Session.Runtime
		}
	}) != nil {
		return failure
	}
	if view, err = w.view(ctx); err != nil {
		return failure
	}
	failed := view.binding
	again := w.launchElsewhere(ctx, *view, w.was, false)
	if again == nil {
		again = w.watch(ctx)
	}
	if again != nil {
		failure.Message = reason + " " + name + " could not be brought back either: " + again.Message
		return failure
	}
	if failed != nil && failed.Server.Host == core.BuiltinHost && (w.was == nil || failed.PaneID != w.was.PaneID) {
		// Nobody can reach the terminal of the start that failed any more.
		_ = pty.CloseLeftMember(ctx, w.root, view.identity, *failed)
	}
	failure.Message = reason + " " + name + " is back where it was, with its conversation."
	// watch has finished the operation as done: what was asked for was not.
	_ = w.app.updateOperation(ctx, w.id, w.operationID, func(o *core.MemberOperation) bool {
		o.State, o.Reason = core.OperationFailed, failure.Message
		return true
	})
	return failure
}

// runnerAnswers: the runner listens only once its agent has the conversation.
func runnerAnswers(ctx context.Context, root home.Root, view restartView) bool {
	_, err := headless.ReadStream(ctx, root, view.binding.PaneID, 0, 0)
	return err == nil
}
