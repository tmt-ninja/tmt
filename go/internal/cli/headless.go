//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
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

const headlessSetting = "experimental.headless"

// settleHeadless is the one place that knows "--host headless" as a word. From
// here on it is the built-in host with headless set, so that nothing else has
// to ask which host it is.
func (inv *invocation) settleHeadless() {
	if inv.options["host"] == core.HeadlessHost {
		inv.options["host"], inv.headless = core.BuiltinHost, true
	}
}

// builtinHostWord is what a re-entry of this launch says after --host.
func (inv invocation) builtinHostWord() string { return core.BuiltinHostWord(inv.headless) }

// resumeHeadless: a member that ran headless last comes back so, when nothing
// names another place.
func (app application) resumeHeadless(ctx context.Context, root home.Root, inv *invocation) *output.Failure {
	if inv.options["host"] != "" || inv.has("move") || inv.has("operation") || len(inv.operands) != 1 || app.caller.lookup == nil {
		return nil
	}
	identity, err := app.namedIdentity(ctx, root, inv.operands[0])
	if err != nil || identity == nil {
		return nil // The resume itself says what is wrong.
	}
	headless, err := storage.MemberHeadless(ctx, root, identity.ID)
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not read where this member runs. Nothing was started.", 1)
	}
	if headless {
		inv.options["host"], inv.headless = core.BuiltinHost, true
		app.operationLaunch.headless, app.operationLaunch.place = true, core.HeadlessHost
	}
	return nil
}

func headlessDisabled() *output.Failure {
	failure := bindingFailure("HEADLESS_DISABLED", "Headless agents are an experiment that is switched off. Nothing was started or changed.", 1)
	failure.Suggestion = "Switch it on with: " + flavor.Binary + " config set " + headlessSetting + " true --global"
	return failure
}

func headlessUnsupported(driver string) *output.Failure {
	failure := bindingFailure("HEADLESS_UNSUPPORTED", fmt.Sprintf("Only Codex can run headless so far, not %s. Nothing was started or changed.", driver), 1)
	failure.Suggestion = "Start it in a terminal: use the same command without --host headless"
	return failure
}

func headlessOptions(effect string) *output.Failure {
	failure := bindingFailure("HEADLESS_UNSUPPORTED", "A headless Codex takes its model, effort, sandbox, approval policy, folder and -c settings, "+
		"and no first message or other option. "+effect, 1)
	failure.Suggestion = "Leave the others out, and send a first message with: " + flavor.Binary + " talk"
	return failure
}

func headlessStartFailure(err error, effect string) *output.Failure {
	var untrusted *headless.NotTrustedError
	if errors.As(err, &untrusted) {
		failure := bindingFailure("FOLDER_NOT_TRUSTED", untrusted.Error()+". Nothing was recorded there. "+effect, 1)
		failure.Suggestion = "If you trust the folder, run codex in it once in a terminal, answer its question and leave it. Then do this again."
		return failure
	}
	return bindingFailure("HEADLESS_FAILED", "Codex could not start headless: "+strings.TrimSuffix(err.Error(), ".")+". "+effect, 1)
}

// checkHeadlessRun refuses here, where the person is, and not in a terminal
// that nobody looks at. A run without a tool takes the member's last one, and
// is checked by its own launcher.
func (app application) checkHeadlessRun(ctx context.Context, folder string, inv invocation) *output.Failure {
	if len(inv.operands) < 2 {
		return nil
	}
	if driver := filepath.Base(inv.operands[1]); driver != string(core.DriverCodex) {
		return headlessUnsupported(driver)
	}
	return checkCodexHeadless(ctx, folder, inv.operands[2:], "No agent was launched.")
}

// headlessCommand puts TMT's runner in the place of the agent's screen.
func headlessCommand(pane string, command ports.ProcessSpec, resume *core.ResumeExpectation) (ports.ProcessSpec, *output.Failure) {
	refuse := func(why string) (ports.ProcessSpec, *output.Failure) {
		return ports.ProcessSpec{}, bindingFailure("HEADLESS_UNSUPPORTED", why, 1)
	}
	folder := command.Dir
	if folder == "" {
		var err error
		if folder, err = os.Getwd(); err != nil {
			return refuse("Could not resolve the working directory. No agent was launched.")
		}
	}
	session := ""
	if resume != nil {
		session = resume.ProviderSession
	} else {
		// The runner is this server's only client, so there is no daemon to avoid.
		command.Args = slices.DeleteFunc(slices.Clone(command.Args), func(word string) bool { return word == "--no-daemon" })
	}
	plan, err := channel.PlanCodexLaunch(command, folder, session)
	if err != nil {
		return ports.ProcessSpec{}, headlessOptions("No agent was launched.")
	}
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return refuse("The " + flavor.Binary + " executable could not be located. No agent was launched.")
	}
	launch := plan.Headless()
	start, err := output.Marshal(headless.Start{Conversation: launch.Resume, Folder: launch.Folder, Model: launch.Model,
		Sandbox: launch.SandboxMode, Approval: launch.ApprovalMode})
	if err != nil {
		return refuse("The start could not be described. No agent was launched.")
	}
	args := append([]string{runtime.HeadlessCommand, "codex", pane, string(start), launch.Server.Path}, launch.Server.Args...)
	return ports.ProcessSpec{Path: executable, Args: args, Dir: launch.Server.Dir, Env: launch.Server.Env}, nil
}

// runHeadless is the runner: the member's agent process, from its start to
// the end of everything it began.
func (app application) runHeadless(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	pane, observer := inv.operands[1], runtime.Observer{Process: process.Runner{}}
	fail := func(failure *output.Failure) int {
		headless.NoteFailure(root, pane, failure.Message)
		return publish(stdout, stderr, failure, false)
	}
	host, valid := (core.HostTargets{}).PaneIDHost(pane)
	var start headless.Start
	if inv.operands[0] != "codex" || !valid || host != "pty" || json.Unmarshal([]byte(inv.operands[2]), &start) != nil || start.Folder == "" {
		return fail(bindingFailure("HEADLESS_FAILED", "This command is TMT's own.", 2))
	}
	ctx, stop := interrupt.NotifyEnd(ctx)
	defer stop()
	if left, err := headless.EndLeftCommands(ctx, root, pane, observer); err != nil {
		_ = warn(stderr, flavor.Binary+": could not look for commands that an earlier agent left running: "+err.Error())
	} else {
		warnCommandsLeft(stderr, left)
	}
	diagnostics, _ := stderr.(*os.File)
	agent, err := headless.StartCodex(ctx, observer, ports.ProcessSpec{Path: inv.operands[3], Args: inv.operands[4:],
		Dir: start.Folder, Env: os.Environ()}, diagnostics)
	if err != nil {
		return fail(headlessStartFailure(err, "No conversation was opened."))
	}
	conversation, err := agent.Open(ctx, start)
	if err != nil {
		agent.Stop()
		return fail(headlessStartFailure(err, "No conversation was opened."))
	}
	_, _ = fmt.Fprintln(stdout, "Headless: this terminal only shows. Write to the agent on the board ("+flavor.Binary+" ops) or with "+flavor.Binary+" talk.")
	observe := func(event headless.Event) error {
		bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		return app.observeRunnerTurn(bounded, root, pane, conversation, start, event)
	}
	// A new thread may not have a rollout until the first turn.
	if err := observe(headless.Event{}); err != nil && start.Conversation != "" {
		_ = warn(stderr, err.Error())
	}
	left, err := headless.Serve(ctx, headless.Member{Root: root, Pane: pane, Agent: agent, Conversation: conversation,
		Observer: observer, Screen: stdout, BelowAgent: observer.BelowAgent,
		Settings: func(ctx context.Context, input headless.SettingsRequest) (*headless.SettingsDocument, error) {
			return changeMemberSettings(ctx, root, pane, agent, input)
		},
		ObserveTurn: observe,
		TurnEnded: func() {
			bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			app.continueWaitingOperations(bounded, root, conversation)
		},
		Waiting: func(waiting bool) error {
			bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			return recordWaitingQuestion(bounded, root, pane, waiting)
		}})
	warnCommandsLeft(stderr, left)
	if err != nil {
		return fail(bindingFailure("HEADLESS_FAILED", err.Error()+".", 1))
	}
	return 0
}

// observeRunnerTurn has first-hand evidence of the thread from the child
// it owns. It still needs the exact admitted launcher, pane and incarnation.
func (app application) observeRunnerTurn(ctx context.Context, root home.Root, pane, conversation string, start headless.Start, event headless.Event) error {
	refused := errors.New("Could not verify the runner for this conversation. Check the member before restarting.")
	claim, probe, failure, builtin := app.observeVerifiedHookCaller(ctx, root)
	if !builtin || failure != nil || claim.pane.PaneID != pane || probe.Server.Host != core.BuiltinHost {
		return refused
	}
	self := ownNoticeProcess(ctx)
	if self == nil {
		return refused
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return refused
	}
	defer store.Close()
	capture, err := loadHookCapture(ctx, store, nil, claim, probe)
	if err != nil || capture.Binding.ID == "" || capture.Owner.PID != uint64(os.Getppid()) || !processAlive(ctx, &capture.Owner) {
		return refused
	}
	binding := capture.Binding
	if state, _ := core.EvaluateBinding(capture.Identity, &binding, probe); state != core.BindingActive || binding.Session.RuntimeState != "running" || binding.Session.Runtime == nil || *binding.Session.Runtime != *self || binding.Session.PlainProgram != nil {
		return refused
	}
	evidence := codexHookEvidence{expected: binding, owner: capture.Owner, main: *self, mode: core.ResumeRuntimeEmbedded, observedAt: capture.ObservedAtMs, probe: probe}
	if id := binding.Session.ProviderSessionID; id != nil && *id != conversation {
		return errors.New("Codex and the member reported different conversations. Nothing was replaced.")
	}
	if binding.Session.ProviderSessionID == nil {
		if runtime.ProbeSessionPresence(ctx, core.DriverCodex, conversation, invoke.LookupEnv) != runtime.SessionPresent {
			if event.Kind == headless.EventTurnStarted {
				return nil
			}
			return errors.New("Codex has not saved this conversation for resume.")
		}
		launch := codex.LifecycleHook{Session: conversation, Transition: codex.HookStarted}
		if start.Conversation != "" {
			launch.Transition = codex.HookResumed
		}
		if start.Model != "" {
			launch.Model = &start.Model
		}
		if ok, err := commitCodexHook(ctx, store, launch, evidence, false); err != nil || !ok {
			return errors.New("Could not record this Codex conversation for resume.")
		}
		capture, err = loadHookCapture(ctx, store, nil, claim, probe)
		if err != nil || capture.Binding.ID != binding.ID {
			return refused
		}
		evidence.expected = capture.Binding
		_, _ = workspace.CaptureBuiltinEvent(ctx, root)
	}
	if !exactCodexActivitySession(evidence, conversation) {
		return refused
	}
	switch event.Kind {
	case headless.EventTurnStarted:
		return store.Write(ctx, func(tx ports.StoreTx) error {
			_, err := tx.Bindings().ObserveCodexHook(ports.CodexHookObservation{Expected: evidence.expected, Owner: evidence.owner, Runtime: evidence.main, Session: conversation, Turn: event.ID, Model: start.Model, Kind: core.CodexHookTurnStarted, Mode: evidence.mode, ObservedAtMs: hookNowMs()})
			return err
		})
	case headless.EventTurnEnded:
		_, err := app.commitCodexActivity(ctx, root, store, evidence, codex.ActivityHook{Session: conversation, Turn: event.ID, Model: start.Model, Kind: codex.HookTurnEnded, Interrupted: event.State != "done"}, true)
		return err
	}
	return nil
}

// warnCommandsLeft shows what could not be ended: it is never silent.
func warnCommandsLeft(stderr io.Writer, left []headless.Command) {
	if len(left) == 0 {
		return
	}
	names := make([]string, 0, len(left))
	for _, command := range left {
		names = append(names, fmt.Sprintf("%s (process %d)", command.Name, command.PID))
	}
	_ = warn(stderr, flavor.Binary+": commands of the agent still run and could not be ended: "+strings.Join(names, ", "))
	_ = clistyle.WriteHint(stderr, outputTerminal(stderr), "look at each, then end it with: kill PROCESS")
}

const questionMark = "member.headless-question"

// changeMemberSettings checks the same runner before reading and committing.
// No provider call may hold a store transaction.
func changeMemberSettings(ctx context.Context, root home.Root, pane string, agent *headless.Codex, input headless.SettingsRequest) (*headless.SettingsDocument, error) {
	self := ownNoticeProcess(ctx)
	if self == nil {
		return nil, errors.New("could not identify the runner")
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return nil, errors.New("could not open member settings")
	}
	defer store.Close()
	id := input.IdentityID
	var before core.StartOptionsRecord
	read := func(tx ports.StoreTx) (core.StartOptionsRecord, error) {
		b, err := tx.Bindings().FindByIdentity(id)
		if err != nil || b == nil || b.Server.Host != core.BuiltinHost || b.PaneID != pane || b.Session.Runtime == nil || *b.Session.Runtime != *self {
			return core.StartOptionsRecord{}, errors.New("the member changed")
		}
		return tx.Bindings().ReadStartOptions(id, core.DriverCodex)
	}
	load := func() (core.TurnOptions, error) {
		err := store.Read(ctx, func(tx ports.StoreTx) error { var e error; before, e = read(tx); return e })
		if err != nil || before.Options == nil {
			return core.TurnOptions{}, errors.New("the member's start options are unknown")
		}
		return before.Options.Next, nil
	}
	save := func(next core.TurnOptions) error {
		err := store.Write(ctx, func(tx ports.StoreTx) error {
			now, err := read(tx)
			if err != nil || !reflect.DeepEqual(now, before) {
				return errors.New("the member changed")
			}
			now.Options.Next = next
			return saveTurnOptions(tx, id, now)
		})
		if err != nil {
			return errors.New("could not save settings for the same member")
		}
		return nil
	}
	return agent.ChangeSettings(ctx, input, load, save)
}

// Only the current runner can change the marker for its member.
func recordWaitingQuestion(ctx context.Context, root home.Root, pane string, waiting bool) error {
	self := ownNoticeProcess(ctx)
	if self == nil {
		return errors.New("could not identify the question owner")
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.Write(ctx, func(tx ports.StoreTx) error {
		rows, err := tx.Bindings().ListByPane(core.BuiltinHost, pane)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Session.Runtime == nil || *rows[0].Session.Runtime != *self {
			return errors.New("the question owner changed")
		}
		change := core.MetadataChange{Key: questionMark}
		if waiting {
			change.Value = new("waiting")
		}
		_, err = tx.Identities().ApplyMetadata(rows[0].IdentityID, []core.MetadataChange{change})
		return err
	})
}

// recordHeadless keeps where this member lives from this start on.
func (app application) recordHeadless(ctx context.Context, store ports.Store, id core.IdentityID, stderr io.Writer) {
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		metadata, err := tx.Identities().ReadMetadata(id)
		if err != nil {
			return err
		}
		var changes []core.MetadataChange
		if (metadata[core.MemberHeadlessKey] != "") != app.headless() {
			change := core.MetadataChange{Key: core.MemberHeadlessKey}
			if app.headless() {
				change.Value = new("true")
			}
			changes = append(changes, change)
		}
		switch metadata[questionMark] {
		case "waiting":
			changes = append(changes, core.MetadataChange{Key: questionMark, Value: new("lost")})
		case "lost":
			changes = append(changes, core.MetadataChange{Key: questionMark})
		}
		if len(changes) == 0 {
			return nil
		}
		_, err = tx.Identities().ApplyMetadata(id, changes)
		return err
	})
	if err != nil {
		_ = warn(stderr, flavor.Binary+": could not remember where this member runs; name it with --host at its next start.")
	}
}

// afterRunner does what a runner that was killed could not do itself, and
// answers why one did not start.
func afterRunner(ctx context.Context, root home.Root, pane string, status int, stderr io.Writer) string {
	if status > 128 {
		bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		left, _ := headless.EndLeftCommands(bounded, root, pane, runtime.Observer{Process: process.Runner{}})
		warnCommandsLeft(stderr, left)
	}
	return headless.TakeFailure(root, pane)
}

func saveTurnOptions(tx ports.StoreTx, id core.IdentityID, now core.StartOptionsRecord) error {
	if err := tx.Bindings().RecordStartOptions(id, core.DriverCodex, *now.Options); err != nil {
		return err
	}
	if now.Agreed != "" {
		return tx.Bindings().AgreeStartOptions(id, core.DriverCodex, now.Agreed)
	}
	return nil
}
