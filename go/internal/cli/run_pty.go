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
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func runPTYServe(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	directory, id := inv.operands[0], inv.operands[1]
	cols, colsErr := strconv.ParseUint(inv.operands[2], 10, 16)
	rows, rowsErr := strconv.ParseUint(inv.operands[3], 10, 16)
	size, sizeErr := ptyprotocol.NewSize(uint16(cols), uint16(rows))
	if colsErr != nil || rowsErr != nil || sizeErr != nil {
		return publish(stdout, stderr, bindingFailure("PTY_SIZE_INVALID", "A terminal is 1 to 1000 columns and rows.", 2), false)
	}
	memberHost, valid := (core.HostTargets{}).PaneIDHost(id)
	auxiliary := inv.has("terminal-owner")
	if directory != filepath.Join(root.Dir, "pty") || !auxiliary && (!valid || memberHost != "pty") ||
		auxiliary && !pty.IsAuxiliaryID(id) && !pty.IsSavedShellID(id) {
		return publish(stdout, stderr, bindingFailure("PTY_SERVE_FAILED", "The member supervisor could not run.", 1), false)
	}
	err := process.EnterDetachedSession()
	if err == nil {
		ready := func(pid uint32) error {
			_, err := fmt.Fprintf(stdout, "ready %d\n", pid)
			return err
		}
		spec := ports.ProcessSpec{Path: inv.operands[4], Args: inv.operands[5:]}
		if auxiliary {
			err = serveAuxiliaryPTY(ctx, root, inv, id, size, spec, ready)
		} else {
			spec.Env = invoke.OverlayEnv(ptyServeEnvironment(nil), []string{
				"TMT_PTY_PANE=" + id, "TMT_PTY_SOCKET=" + filepath.Join(directory, id+".sock"),
			})
			err = pty.ServeMember(ctx, root, id, size, spec, ready)
		}
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, pty.ErrMemberOccupied):
		return publish(stdout, stderr, bindingFailure("PTY_MEMBER_RUNNING", "Another supervisor already serves this member.", 1), false)
	default:
		return publish(stdout, stderr, bindingFailure("PTY_SERVE_FAILED", "The member supervisor could not run.", 1), false)
	}
}

func serveAuxiliaryPTY(ctx context.Context, root home.Root, inv invocation, id string, size ptyprotocol.Size, spec ports.ProcessSpec, ready func(uint32) error) error {
	created, err := strconv.ParseUint(inv.options["created-ms"], 10, 64)
	if err != nil {
		return os.ErrInvalid
	}
	spec.Dir = inv.options["terminal-directory"]
	// The shell must not inherit the member's native host or runtime identity.
	omit := append(host.ExternalCallerVariables(root),
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CODEX_THREAD_ID", "CODEX_SANDBOX",
		"PI_CODING_AGENT", "PI_SESSION_ID", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID")
	spec.Env = ptyServeEnvironment(omit)
	owner := inv.options["terminal-owner"]
	if pty.IsSavedShellID(id) {
		if pid := inv.options["member-pid"]; pid != "" && pid != "0" || inv.options["member-start"] != "" {
			return os.ErrInvalid
		}
		return pty.ServeSavedShell(ctx, root, id, size, spec, owner, created, ready)
	}
	pid, err := strconv.ParseUint(inv.options["member-pid"], 10, 31)
	if err != nil {
		return os.ErrInvalid
	}
	return pty.ServeAuxiliary(ctx, root, id, size, spec, pty.AuxiliaryOwner{
		Identity: core.IdentityID(owner),
		Member:   runtime.Incarnation{PID: int(pid), Start: inv.options["member-start"]}, CreatedMs: created,
	}, ready)
}

func ptyServeEnvironment(omit []string) []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "TMUX" || key == "TMUX_PANE" || key == "TMT_PTY_PANE" ||
			key == "TMT_PTY_SOCKET" || slices.Contains(omit, key)
	})
}

// ptyLaunchArguments is the native parent-to-member re-entry command. The
// separator preserves the name and the original provider argv as operands.
func ptyLaunchArguments(inv invocation, resume bool, name string) []string {
	command := "run"
	if resume {
		command = "resume"
	}
	args := []string{command, "--host", "pty"}
	for _, option := range []string{"no-channel", "channel"} {
		if inv.has(option) {
			args = append(args, "--"+option)
		}
	}
	if resume {
		for _, option := range []string{"move", "retry", "new"} {
			if inv.has(option) {
				args = append(args, "--"+option)
			}
		}
		if inv.has("driver") {
			args = append(args, "--driver", inv.options["driver"])
		}
	} else if inv.has("save") {
		args = append(args, "--save")
	}
	for _, option := range []string{"model", "effort"} {
		if inv.has(option) {
			args = append(args, "--"+option, inv.options[option])
		}
	}
	args = append(args, "--", name)
	if !resume && len(inv.operands) > 1 {
		args = append(args, inv.operands[1:]...)
	}
	return args
}

func (app application) ptyLaunchCaller(ctx context.Context, root home.Root) (*pty.MemberCallerEvidence, *output.Failure) {
	if app.caller.lookup == nil {
		return nil, bindingUnverified()
	}
	id, _ := app.caller.lookup("TMT_PTY_PANE")
	socket, _ := app.caller.lookup("TMT_PTY_SOCKET")
	if id == "" && socket == "" {
		return nil, nil
	}
	evidence, err := pty.ObserveMemberCaller(ctx, root, id, socket, os.Getpid())
	if err != nil || evidence == nil || evidence.WaitLauncher(ctx, root) != nil {
		return nil, bindingUnverified()
	}
	return evidence, nil
}

func (app application) startPTYLaunch(ctx context.Context, root home.Root, inv invocation, resume bool, name string, stdout, stderr io.Writer) int {
	executable, err := os.Executable()
	if err != nil {
		return publish(stdout, stderr, bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: the Core executable could not be located.", 1), false)
	}
	dir, err := os.Getwd()
	if err != nil {
		return publish(stdout, stderr, bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: built-in host startup failed.", 1), false)
	}
	args := ptyLaunchArguments(inv, resume, name)
	started, kept, err := app.startKeptPTYLaunch(ctx, root, executable, args, name, resume && !inv.has("new"))
	if !kept && err == nil {
		started, err = pty.StartMember(ctx, root, executable, args, dir)
	}
	if err != nil {
		return reportPTYLaunchError(stdout, stderr, err)
	}
	if started.CleanupWarning != "" {
		_ = warn(stderr, started.CleanupWarning)
	}
	_ = warn(stderr, fmt.Sprintf("started %s on host pty (%s)", started.Name, started.Pane))
	out, _ := stdout.(*os.File)
	diagnostics, _ := stderr.(*os.File)
	if !resume && clistyle.DetectInteraction(false, app.stdin, out, diagnostics).View() == clistyle.Interactive {
		entry, failure := app.attachTarget(ctx, root, string(started.IdentityID))
		if failure != nil || entry.binding.ID != started.BindingID ||
			entry.binding.PaneID != started.Pane || entry.binding.Server.Socket != started.Socket {
			message := "The member started, but the exact terminal could not be attached. Inspect it before attaching again."
			return publish(stdout, stderr, bindingFailure("ATTACH_FAILED", message, 1), false)
		}
		return app.attachEntry(ctx, root, entry, false, out, stdout, stderr)
	}
	return 0
}

func (app application) startKeptPTYLaunch(ctx context.Context, root home.Root, executable string,
	args []string, name string, resume bool,
) (pty.StartedMember, bool, error) {
	var empty pty.StartedMember
	var identity *core.Identity
	var previous *core.Binding
	store := app.store
	if store == nil {
		var err error
		store, err = storage.Open(ctx, root)
		if err != nil {
			return empty, false, &pty.LaunchNotStarted{Cause: err}
		}
	}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if core.IsCanonicalIdentityID(name) {
			identity, err = tx.Identities().FindByID(core.IdentityID(name))
		} else {
			identity, err = core.FindIdentityByName(tx.Identities(), name)
		}
		if err != nil || identity == nil {
			return err
		}
		previous, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	})
	if app.store == nil {
		err = errors.Join(err, store.Close())
	}
	if err != nil {
		return empty, false, &pty.LaunchNotStarted{Cause: err}
	}
	if previous == nil || previous.Server.Host != "pty" {
		return empty, false, nil
	}
	state, stateErr := pty.ReadTerminalState(ctx, root, *identity, *previous)
	if stateErr == nil && state.Ended == nil && !state.Shell {
		return empty, false, nil
	}
	kind := ptyprotocol.RelaunchNew
	if resume {
		kind = ptyprotocol.RelaunchResume
	}
	result, err := pty.RelaunchTerminal(ctx, root, *identity, *previous, kind, append([]string{executable}, args...))
	if errors.Is(err, pty.ErrTerminalEndpointLost) || errors.Is(err, pty.ErrTerminalRelaunchUnsupported) {
		return empty, false, nil
	}
	var refused *pty.RelaunchRefused
	if errors.As(err, &refused) {
		return empty, true, refused
	}
	if err != nil {
		return empty, true, &pty.LaunchUnconfirmed{Pane: previous.PaneID, Cause: err}
	}
	if result.Exited != nil {
		return empty, true, &pty.LaunchExited{Status: *result.Exited, Output: result.Output}
	}
	var marker driverprotocol.Marker
	if json.Unmarshal([]byte(result.Marker), &marker) != nil ||
		marker.IdentityID != string(identity.ID) || !core.ValidUUID(marker.BindingID) ||
		marker.ServerID != previous.Server.ID || marker.Name == "" {
		return empty, true, &pty.LaunchUnconfirmed{Pane: previous.PaneID, Cause: pty.ErrTerminalUnverified}
	}
	return pty.StartedMember{IdentityID: identity.ID, BindingID: core.BindingID(marker.BindingID),
		Pane: previous.PaneID, Name: core.Name(marker.Name), Socket: previous.Server.Socket}, true, nil
}

func reportPTYLaunchError(stdout, stderr io.Writer, err error) int {
	var exited *pty.LaunchExited
	if errors.As(err, &exited) {
		value := int(exited.Status.Value)
		code, outcome := min(max(value, 0), 255), fmt.Sprintf("exit status %d", value)
		if exited.Status.Kind == ptyprotocol.ExitSignal {
			code, outcome = min(max(128+value, 1), 255), fmt.Sprintf("signal %d", value)
		}
		message := "The requested command ended during startup (" + outcome + ")."
		if tail := strings.TrimSpace(exited.Output); tail != "" {
			message += "\n" + tail
		}
		if code == 0 {
			_ = warn(stderr, message)
			return 0
		}
		return publish(stdout, stderr, bindingFailure("COMMAND_EXITED", message, code), false)
	}
	var refused *pty.RelaunchRefused
	if errors.As(err, &refused) {
		message := fmt.Sprintf("No member was launched: its terminal refused (%s).", refused.Reason)
		return publish(stdout, stderr, bindingFailure("PTY_LAUNCH_FAILED", message, 1), false)
	}
	var unconfirmed *pty.LaunchUnconfirmed
	if errors.As(err, &unconfirmed) {
		failure := bindingFailure("PTY_LAUNCH_FAILED", "The built-in host launch was not confirmed; a member may have started. Do not blindly rerun.", 1)
		failure.Suggestion = "Inspect the pane first: " + flavor.Binary + " check -- " + core.CommandWord(unconfirmed.Pane)
		return publish(stdout, stderr, failure, false)
	}
	return publish(stdout, stderr, bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: built-in host startup failed.", 1), false)
}

func (b bindingCLI) bindPTY(ctx context.Context, root home.Root, evidence pty.MemberCallerEvidence, selected bindingSelection) (bindingEntry, *output.Failure) {
	var existing bindingEntry
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		existing, err = readBindingSelection(tx, selected)
		return err
	})
	if err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	if selected.id != "" && existing.identity == nil {
		return bindingEntry{}, identityMissing(string(selected.id))
	}
	// Native host/pty.rs resolve takes the server ID from the shared
	// host_servers registry for this supervisor incarnation, so native and Go
	// readers match the same binding.
	recorder, ok := b.store.(externalServerRecorder)
	if !ok {
		return bindingEntry{}, bindingUnverified()
	}
	serverID, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: "pty", SocketPath: evidence.Socket,
		ServerPID: evidence.Supervisor.PID, ServerStartTime: evidence.Supervisor.StartIdentity}, b.now())
	if err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	if !core.ValidUUID(serverID) {
		return bindingEntry{}, bindingUnverified()
	}
	server := core.ServerEvidence{Host: "pty", ID: serverID, Socket: evidence.Socket,
		PID: evidence.Supervisor.PID, StartTime: evidence.Supervisor.StartIdentity}
	snapshot := selected.resume
	resumePrior := snapshot != nil && snapshot.PriorBinding != nil
	namedSaved := selected.reconcileSavedName && existing.identity != nil && existing.identity.Lifetime == core.LifetimeSaved
	if !evidence.Relaunching && (resumePrior || namedSaved && existing.binding != nil) {
		fresh, err := pty.ObserveMemberCaller(ctx, root, evidence.PaneID, evidence.Socket, os.Getpid())
		if err != nil || fresh == nil || fresh.Relaunching || fresh.Supervisor != evidence.Supervisor ||
			fresh.Program != evidence.Program || !reflect.DeepEqual(fresh.Marker, evidence.Marker) {
			return bindingEntry{}, bindingUnverified()
		}
		if resumePrior {
			selected.resume, err = b.reconcilePriorBinding(ctx, selected, snapshot, b.probePriorBinding(ctx, root, *snapshot.PriorBinding))
			if err != nil {
				return bindingEntry{}, bindingRejected(err)
			}
			existing.binding = selected.resume.PriorBinding
		}
	}
	if namedSaved && !evidence.Relaunching {
		selected, err = b.reconcileSavedNameBinding(ctx, root, selected, existing)
		if err != nil {
			return bindingEntry{}, bindingRejected(err)
		}
		existing = *selected.savedNameEntry
	}
	var expected *core.BindingID
	if evidence.Relaunching {
		old := existing.binding
		if old == nil || existing.identity == nil || evidence.Marker != nil ||
			evidence.Depth != 0 || evidence.Program.PID != uint64(os.Getpid()) {
			return bindingEntry{}, bindingUnverified()
		}
		server.ID = old.Server.ID
		if old.Server != server || old.PaneID != evidence.PaneID ||
			old.PanePID == evidence.Program.PID && (old.PaneIncarnation == nil || *old.PaneIncarnation == evidence.Program.StartIdentity) {
			return bindingEntry{}, bindingUnverified()
		}
		if failure := preflightResume(ctx, b.process, core.ResumeSnapshot{Identity: *existing.identity, PriorBinding: old}); failure != nil {
			return bindingEntry{}, failure
		}
		// A kept terminal clears its public key while its exact launcher runs.
		// Storage still compares the old binding on both reservation and activation.
	} else if evidence.Marker != nil {
		if existing.binding == nil || existing.identity == nil {
			return bindingEntry{}, bindingUnverified()
		}
		old := *existing.binding
		server.ID = old.Server.ID
		marker := old.Marker(*existing.identity)
		if server != old.Server || evidence.PaneID != old.PaneID || !reflect.DeepEqual(marker, *evidence.Marker) {
			return bindingEntry{}, bindingUnverified()
		}
		expected = &old.ID
	} else if old := existing.binding; old != nil {
		state, _ := core.EvaluateBinding(*existing.identity, old, b.recordedProbe(ctx, *old))
		if old.Server.Host == "pty" && b.process != nil && old.Server.PID > 0 && old.Server.PID <= 1<<31-1 {
			recorded := runtime.Incarnation{PID: int(old.Server.PID), Start: old.Server.StartTime}
			if observed, err := b.process(ctx, recorded.PID); err == nil && observed.Match(recorded) == runtime.Gone {
				state = core.BindingEndpointLost
			}
		}
		if state != core.BindingEndpointLost || existing.identity.Lifetime == core.LifetimeTemporary {
			return bindingEntry{}, bindingFailure("NAME_ALREADY_ACTIVE", "Could not prove the previous pane is gone. No agent was launched.", 5)
		}
	}
	target := core.Binding{ID: core.BindingID(talkUUID()), Server: server, PaneID: evidence.PaneID,
		PanePID: evidence.Program.PID, PaneIncarnation: &evidence.Program.StartIdentity}
	identity, reservation, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return bindingEntry{}, failure
	}
	published, err := evidence.PublishBinding(ctx, root, reservation.Target, *identity, expected)
	if err == nil && !published {
		b.compensateBinding(ctx, reservation, *identity, false)
	}
	if err != nil || !published {
		return bindingEntry{}, bindingUnverified()
	}
	probe, err := observePTYBinding(ctx, root, reservation.Target)
	if state, _ := core.EvaluateBinding(*identity, &reservation.Target, probe); err != nil || state != core.BindingActive {
		return bindingEntry{}, bindingUnverified()
	}
	return b.activatePublishedBinding(ctx, *identity, reservation, existing.binding, selected)
}

func observePTYBinding(ctx context.Context, root home.Root, binding core.Binding) (core.EndpointProbe, error) {
	evidence, err := pty.ObserveMemberCaller(ctx, root, binding.PaneID, binding.Server.Socket, os.Getpid())
	if err != nil || evidence == nil {
		return core.EndpointProbe{}, pty.ErrTerminalUnverified
	}
	server := binding.Server
	if server.PID != evidence.Supervisor.PID || server.StartTime != evidence.Supervisor.StartIdentity {
		return core.EndpointProbe{}, pty.ErrTerminalUnverified
	}
	return core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: evidence.PaneID, PID: evidence.Program.PID, Incarnation: &evidence.Program.StartIdentity, Marker: evidence.Marker,
	}}}, nil
}

func (app application) runFreshPTYResume(ctx context.Context, root home.Root, inv invocation, bindings bindingCLI,
	selection identitySelection, member pty.MemberCallerEvidence, closeStore func() error, stdout, stderr io.Writer,
) int {
	fail := func(failure *output.Failure) int { return publish(stdout, stderr, failure, false) }
	snapshot, failure := readResumeSnapshot(ctx, bindings.store, selection, false)
	if failure != nil {
		return fail(failure)
	}
	if failure := preflightResume(ctx, bindings.process, *snapshot); failure != nil {
		return fail(failure)
	}
	driver := snapshot.PreferredDriver
	if snapshot.Selected != nil {
		driver = &snapshot.Selected.Driver
	}
	if driver == nil || (*driver != core.DriverClaude && *driver != core.DriverCodex) {
		return fail(resumeConflict())
	}
	if app.launch == nil {
		return fail(bindingUnverified())
	}
	name, err := core.ValidateExistingName(string(snapshot.Identity.Name))
	if err != nil {
		return fail(bindingRejected(err))
	}
	executable := string(*driver)
	var model, effort string
	if preset := snapshot.ReplayPreset; preset != nil {
		executable = preset.Executable
		if preset.Model != nil {
			model = *preset.Model
		}
		if preset.Effort != nil {
			effort = *preset.Effort
		}
	}
	executable, err = exec.LookPath(executable)
	if err != nil {
		return fail(bindingFailure("LAUNCH_FAILED", "Could not start the requested command.", 1))
	}
	var provider ports.Driver = codex.Driver{Executable: executable}
	if *driver == core.DriverClaude {
		provider = claude.Driver{Executable: executable}
	}
	if inv.has("model") {
		model = inv.options["model"]
	}
	if inv.has("effort") {
		effort = inv.options["effort"]
	}
	dir, err := os.Getwd()
	if err != nil {
		return fail(bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1))
	}
	launch := ports.AgentLaunch{Identity: snapshot.Identity.ID, Name: snapshot.Identity.Name,
		Dir: dir, HomeDir: root.Dir, Model: model, Effort: effort}
	plan := runPlan{binding: bindingSelection{id: snapshot.Identity.ID, name: name, freshResume: snapshot},
		provider: provider.Name(), closeStore: closeStore}
	plan.command, err = provider.LaunchCommand(launch)
	if err != nil {
		return fail(bindingFailure("RESUME_SETTINGS_INVALID", "The driver cannot use the selected launch settings; no new agent was launched.", 1))
	}
	if preset := snapshot.ReplayPreset; preset != nil {
		plan.command.Env = resumeEnvironment(plan.command.Env, preset.Env)
	}
	channelChoice := false
	plan.channelChoice = &channelChoice
	entry, failure := bindings.bindPTY(ctx, root, member, plan.binding)
	if failure != nil {
		return fail(resumeOutputFailure(failure))
	}
	return app.launch(ctx, root, bindings.store, entry, plan, stdout, stderr)
}
