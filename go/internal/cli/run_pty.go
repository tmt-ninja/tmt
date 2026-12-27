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
	cols, colsErr := parsePTYUnsigned(inv.operands[2], 16)
	rows, rowsErr := parsePTYUnsigned(inv.operands[3], 16)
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
	if savedShellHasMemberOwner(id, inv) {
		return publish(stdout, stderr, bindingFailure("PTY_SERVE_FAILED", "A saved shell has no member owner.", 2), false)
	}
	var launchDirectory string
	if auxiliary {
		var err error
		launchDirectory, err = resolveTerminalDirectory(inv.options["terminal-directory"])
		if err != nil {
			return publish(stdout, stderr, bindingFailure("PTY_SERVE_FAILED", "The member's launch directory could not be entered.", 1), false)
		}
	}
	err := process.EnterDetachedSession()
	if err == nil {
		ready := func(pid uint32) error {
			_, err := fmt.Fprintf(stdout, "ready %d\n", pid)
			return err
		}
		spec := ports.ProcessSpec{Path: inv.operands[4], Args: inv.operands[5:]}
		if auxiliary {
			err = serveAuxiliaryPTY(ctx, root, inv, id, size, spec, launchDirectory, ready)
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

func savedShellHasMemberOwner(id string, inv invocation) bool {
	if !inv.has("terminal-owner") || !pty.IsSavedShellID(id) {
		return false
	}
	// The parser has already checked the optional native u64 operand.
	pid, _ := parsePTYUnsigned(inv.options["member-pid"], 64)
	return pid != 0 || inv.options["member-start"] != ""
}

// Resolve and check the directory before opening the terminal socket.
// The child still enters its own working directory during launch.
func resolveTerminalDirectory(path string) (string, error) {
	if path == "" {
		return "", os.ErrInvalid
	}
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		// Preserve components such as link/.. for the kernel to resolve.
		path = cwd + string(filepath.Separator) + path
	}
	if err := pty.CheckTerminalLaunchDirectory(path); err != nil {
		return "", err
	}
	return path, nil
}

func serveAuxiliaryPTY(ctx context.Context, root home.Root, inv invocation, id string, size ptyprotocol.Size, spec ports.ProcessSpec, launchDirectory string, ready func(uint32) error) error {
	created, err := parsePTYUnsigned(inv.options["created-ms"], 64)
	if err != nil && inv.has("created-ms") {
		return os.ErrInvalid
	}
	spec.Dir = launchDirectory
	// The shell must not inherit the member's native host or runtime identity.
	omit := append(host.ExternalCallerVariables(root),
		"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CODEX_THREAD_ID", "CODEX_SANDBOX",
		"PI_CODING_AGENT", "PI_SESSION_ID", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_CONVERSATION_ID")
	spec.Env = ptyServeEnvironment(omit)
	owner := inv.options["terminal-owner"]
	if pty.IsSavedShellID(id) {
		return pty.ServeSavedShell(ctx, root, id, size, spec, owner, created, ready)
	}
	pid, err := parsePTYUnsigned(inv.options["member-pid"], 31)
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

// memberLaunchArguments is the parent-to-member re-entry command. The
// separator preserves the name and the original provider argv as operands.
func memberLaunchArguments(inv invocation, resume bool, name, host string) []string {
	command := "run"
	if resume {
		command = "resume"
	}
	args := []string{command, "--host", host}
	for _, option := range []string{"no-channel", "channel", acceptMissingOptions} {
		if inv.has(option) {
			args = append(args, "--"+option)
		}
	}
	if resume {
		// Native pty.rs arguments: --move whenever the resume moves, and
		// --driver always moves (parser.rs move_running).
		if inv.has("move") || inv.has("driver") {
			args = append(args, "--move")
		}
		if inv.has("now") {
			args = append(args, "--now")
		}
		for _, option := range []string{"retry", "new"} {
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
	if !resume && inv.has("isolated") {
		args = append(args, "--isolated")
	}
	if !resume && inv.has("profile") {
		args = append(args, "--profile", inv.options["profile"])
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
	if errors.Is(err, pty.ErrShellUnreported) {
		return nil, olderTerminalShell()
	}
	if err != nil || evidence == nil || evidence.WaitLauncher(ctx, root) != nil {
		return nil, bindingUnverified()
	}
	return evidence, nil
}

// launchMember is the built-in terminal that a run or resume of name starts
// in. Only --host pty may be a launcher's own re-entry; a person who types the
// command in a member's shell needs no option. Nil starts the member elsewhere:
// a new built-in terminal with --host pty, or the caller's own host without.
func (app application) launchMember(ctx context.Context, root home.Root, host, name string) (*pty.MemberCallerEvidence, *output.Failure) {
	if host == "pty" {
		member, failure := app.ptyLaunchCaller(ctx, root)
		if failure == nil && member != nil && app.marksAnother(ctx, root, *member, name) {
			// Another member's terminal: the named one gets its own.
			return nil, nil
		}
		return member, failure
	}
	member, failure := app.implicitMember(ctx, root, host)
	if failure != nil && failure.Code == terminalShellOlder {
		return nil, failure
	}
	if member == nil || app.marksAnother(ctx, root, *member, name) {
		return nil, nil
	}
	return member, nil
}

// implicitMember is the built-in terminal of a caller that names no host.
func (app application) implicitMember(ctx context.Context, root home.Root, host string) (*pty.MemberCallerEvidence, *output.Failure) {
	if host != "" || app.caller.lookup == nil {
		return nil, nil
	}
	return selectPTYCaller(ctx, root, app.caller.lookup)
}

// marksAnother: the terminal belongs to a member other than name.
func (app application) marksAnother(ctx context.Context, root home.Root, member pty.MemberCallerEvidence, name string) bool {
	if member.Marker == nil || name == "" || string(member.Marker.IdentityID) == name {
		return false
	}
	identity, err := app.namedIdentity(ctx, root, name)
	return err == nil && (identity == nil || identity.ID != member.Marker.IdentityID)
}

func (app application) namedIdentity(ctx context.Context, root home.Root, name string) (*core.Identity, error) {
	app, closeStore, failure := app.openRestartStore(ctx, root)
	if failure != nil {
		return nil, failure
	}
	defer closeStore()
	var identity *core.Identity
	err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = core.ResolveIdentity(tx.Identities(), name)
		return err
	})
	return identity, err
}

// anotherMembersTerminal decides about a launch that names one member in the
// terminal of another. In the shell that a person has there after the agent
// ended, the named member starts in a terminal of its own (own) and shows here.
// Next to a running agent it is refused, with the command that does so.
func (app application) anotherMembersTerminal(ctx context.Context, root home.Root, inv invocation, resume bool) (own bool, _ *output.Failure) {
	member, _ := app.implicitMember(ctx, root, inv.options["host"])
	if member == nil || member.Marker == nil || len(inv.operands) == 0 {
		return false, nil
	}
	name := inv.operands[0]
	identity, err := app.namedIdentity(ctx, root, name)
	if err == nil && identity == nil && resume {
		return false, identityMissing(name)
	}
	owner := member.Marker.Name
	if current, err := app.namedIdentity(ctx, root, string(member.Marker.IdentityID)); err == nil && current != nil {
		owner = current.Name
	}
	failure := terminalOfAnother(owner, "No agent was launched.")
	if err == nil && identity == nil && freshRelaunchable(core.DriverName(name)) {
		// A tool alone: the name to start it under is the terminal's own.
		failure.Suggestion = "Start it here with: " + flavor.Binary + " run -- " + core.CommandWord(string(owner)) + " " + name
		return false, failure
	}
	if err == nil && member.Shell {
		return true, nil
	}
	command := memberLaunchArguments(inv, resume, name, inv.builtinHostWord())
	for i := range command {
		command[i] = core.CommandWord(command[i])
	}
	failure.Suggestion = "Start " + name + " in a terminal of its own with: " + flavor.Binary + " " + strings.Join(command, " ")
	return false, failure
}

func terminalOfAnother(owner core.Name, effect string) *output.Failure {
	return bindingFailure("PANE_ALREADY_BOUND", fmt.Sprintf("This is the terminal of %s. %s", owner, effect), 5)
}

func (app application) startPTYLaunch(ctx context.Context, root home.Root, inv invocation, resume bool, name string, stdout, stderr io.Writer) int {
	// Native run_command.rs launch_failure: a resume that moves (--move, or
	// --driver) reports its startup refusal with the move's effect and remedy.
	wrap := func(failure *output.Failure) *output.Failure { return failure }
	switch {
	case resume && inv.has("driver"):
		wrap = func(failure *output.Failure) *output.Failure {
			return switchLaunchFailure(failure, switchRequestFrom(inv), inv.options["driver"], effectNotLaunched)
		}
	case resume && inv.has("move"):
		wrap = func(failure *output.Failure) *output.Failure {
			return moveLaunchFailure(failure, name, effectNotLaunched)
		}
	}
	if !inv.has("move") && !inv.has("driver") {
		failure := app.runningElsewhere(ctx, root, name)
		if failure != nil && !resume {
			failure = app.nameRuns(ctx, root, name, failure)
		}
		if failure != nil {
			return publish(stdout, stderr, failure, false)
		}
	}
	executable, err := os.Executable()
	if err != nil {
		return publish(stdout, stderr, wrap(bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: the Core executable could not be located.", 1)), false)
	}
	dir, err := os.Getwd()
	if err != nil {
		return publish(stdout, stderr, wrap(bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: built-in host startup failed.", 1)), false)
	}
	if inv.headless && !resume {
		if failure := app.checkHeadlessRun(ctx, dir, inv); failure != nil {
			return publish(stdout, stderr, failure, false)
		}
	}
	folder, failure := app.checkBuiltInStart(ctx, root, inv, resume, name, stderr)
	if failure != nil {
		return publish(stdout, stderr, wrap(failure), false)
	}
	if folder != "" {
		dir = folder
	}
	args := memberLaunchArguments(inv, resume, name, inv.builtinHostWord())
	started, err := app.launchBuiltIn(ctx, root, executable, args, name, name, dir, resume && !inv.has("new"), stderr)
	if late := app.startedLate(ctx, root, name, err); late != nil {
		started, err = *late, nil
	}
	out, _ := stdout.(*os.File)
	diagnostics, _ := stderr.(*os.File)
	// A person who attaches sees the agent itself.
	attach := !inv.headless && clistyle.DetectInteraction(false, app.stdin, out, diagnostics).View() == clistyle.Interactive
	if err == nil && !attach {
		if exited := app.watchStart(ctx, root, started); exited != nil {
			err = exited
		}
	}
	if exited := launchExited(err); exited != nil && resume {
		return publish(stdout, stderr, resumeEnded(name, exited), false)
	}
	if err != nil {
		return reportPTYLaunchError(stdout, stderr, err, name, wrap)
	}
	if started.CleanupWarning != "" {
		_ = warn(stderr, flavor.Binary+": "+started.CleanupWarning)
	}
	app.recordStartedBeside(ctx, root, started.IdentityID)
	// Native pty.rs diagnostic() names tmt as the source of each warning.
	_ = warn(stderr, fmt.Sprintf("%s: started %s on host pty (%s)", flavor.Binary, started.Name, started.Pane))
	if attach {
		entry, failure := app.attachTarget(ctx, root, string(started.IdentityID), &started)
		if failure != nil {
			return publish(stdout, stderr, failure, false)
		}
		return app.attachEntry(ctx, root, entry, false, out, stdout, stderr)
	}
	return 0
}

// recordStartedBeside keeps whose extra terminal the start was typed in, for the
// board to decide about the member's squad. The start stands without it.
func (app application) recordStartedBeside(ctx context.Context, root home.Root, id core.IdentityID) {
	if app.caller.lookup == nil || !app.callerOutsideAnyHost(root) {
		return
	}
	owner := pty.CallerTerminalOwner(ctx, root, os.Getpid())
	if owner == "" || owner == id {
		return
	}
	app, closeStore, failure := app.openRestartStore(ctx, root)
	if failure != nil {
		return
	}
	defer closeStore()
	document := core.StartedBeside{OwnerID: owner, AtMs: uint64(wallClock{}.NowMs())}.Document()
	_ = app.store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Identities().ApplyMetadata(id, []core.MetadataChange{{Key: core.StartedBesideKey, Value: &document}})
		return err
	})
}

// launchBuiltIn starts the member in the terminal it keeps, or in a new one
// when it has none. label names it in the message about a long start.
func (app application) launchBuiltIn(ctx context.Context, root home.Root, executable string, args []string,
	target, label, dir string, resume bool, stderr io.Writer,
) (pty.StartedMember, error) {
	quiet := announceWait(stderr, "Waiting for "+label+" to start in its built-in terminal (at most 1 minute)")
	defer quiet()
	started, kept, err := app.startKeptPTYLaunch(ctx, root, executable, args, target, resume, func(question string) personAnswer {
		quiet() // No other line comes between a question and its answer.
		return app.askPerson(ctx, false, stderr)(question)
	})
	if !kept && err == nil {
		// Its terminal may be too old to keep a headless agent. The new one
		// takes its place.
		var identity *core.Identity
		var old *core.Binding
		if pty.HeadlessProgram(args) {
			identity, old, _ = app.builtInBinding(ctx, root, target)
		}
		started, err = pty.StartMember(ctx, root, executable, args, dir)
		if err == nil && old != nil && old.PaneID != started.Pane {
			_ = pty.CloseLeftMember(ctx, root, *identity, *old)
		}
	}
	return started, err
}

// builtInBinding reads the member's identity and its binding on the built-in
// host. The binding is nil for a member without one.
func (app application) builtInBinding(ctx context.Context, root home.Root, name string) (*core.Identity, *core.Binding, error) {
	var identity *core.Identity
	var previous *core.Binding
	store := app.store
	if store == nil {
		var err error
		store, err = storage.Open(ctx, root)
		if err != nil {
			return nil, nil, err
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
	if err != nil || previous == nil || previous.Server.Host != "pty" {
		return nil, nil, err
	}
	return identity, previous, nil
}

// endedInBuiltIn reports a member whose program ended and whose built-in
// terminal is kept, also when a shell runs there now.
func (app application) endedInBuiltIn(ctx context.Context, root home.Root, name string) bool {
	identity, binding, err := app.builtInBinding(ctx, root, name)
	if err != nil || binding == nil {
		return false
	}
	state, err := app.settledTerminal(ctx, root, *identity, *binding)
	return err == nil && (state.Ended != nil || state.Shell)
}

func (app application) startKeptPTYLaunch(ctx context.Context, root home.Root, executable string,
	args []string, name string, resume bool, ask func(string) personAnswer,
) (pty.StartedMember, bool, error) {
	var empty pty.StartedMember
	identity, previous, err := app.builtInBinding(ctx, root, name)
	if err != nil {
		return empty, false, &pty.LaunchNotStarted{Cause: err}
	}
	if previous == nil {
		return empty, false, nil
	}
	state, stateErr := app.settledTerminal(ctx, root, *identity, *previous)
	switch {
	case pty.TerminalStarting(stateErr):
		return empty, true, &keptTerminalBusy{Message: "Another command is starting " + string(identity.Name) + " in its terminal.",
			Next: "Go to it with", Attach: true}
	case stateErr == nil && state.Shell || pty.TerminalSilent(stateErr):
		free, failure := app.terminalOccupant(ctx, root, *identity, previous,
			flavor.Binary+" resume -- "+core.CommandWord(string(identity.Name)), ask)
		if failure == nil && free != nil {
			failure = free()
		}
		if failure != nil {
			return empty, true, failure
		}
		if stateErr != nil {
			// The silent terminal is gone; the member gets a new one.
			return empty, false, nil
		}
	case stateErr == nil && state.Ended == nil:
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
	var notStarted *pty.LaunchNotStarted
	if errors.As(err, &notStarted) {
		return empty, true, notStarted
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

// keptTerminalBusy is a kept terminal that cannot take a launch now. Nothing
// was sent to it.
type keptTerminalBusy struct {
	Message, Next string
	Attach        bool
}

func (e *keptTerminalBusy) Error() string { return e.Message }

func keepLaunchFailure(failure *output.Failure) *output.Failure { return failure }

func reportPTYLaunchError(stdout, stderr io.Writer, err error, name string, wrap func(*output.Failure) *output.Failure) int {
	var occupied *output.Failure
	if errors.As(err, &occupied) {
		return publish(stdout, stderr, wrap(occupied), false)
	}
	var busy *keptTerminalBusy
	if errors.As(err, &busy) {
		failure := bindingFailure("PTY_LAUNCH_FAILED", "No member was launched. "+busy.Message, 1)
		command := flavor.Binary + " resume -- " + core.CommandWord(name)
		if busy.Attach {
			command = flavor.Binary + " attach -- " + core.CommandWord(name)
		}
		failure.Suggestion = busy.Next + ": " + command
		return publish(stdout, stderr, wrap(failure), false)
	}
	if exited := launchExited(err); exited != nil {
		code, outcome := launchOutcome(exited)
		message := "The requested command ended during startup (" + outcome + ")."
		if tail := strings.TrimSpace(exited.Output); tail != "" {
			message += "\n" + tail
		}
		if code == 0 {
			_ = warn(stderr, flavor.Binary+": "+message)
			return 0
		}
		return publish(stdout, stderr, wrap(bindingFailure("COMMAND_EXITED", message, code)), false)
	}
	var refused *pty.RelaunchRefused
	if errors.As(err, &refused) {
		message := fmt.Sprintf("No member was launched: its terminal refused (%s).", refused.Reason)
		return publish(stdout, stderr, wrap(bindingFailure("PTY_LAUNCH_FAILED", message, 1)), false)
	}
	var unconfirmed *pty.LaunchUnconfirmed
	if errors.As(err, &unconfirmed) {
		failure := bindingFailure("PTY_LAUNCH_FAILED", name+" did not confirm its start. It may still be starting.", 1)
		if pty.TerminalSilent(err) {
			failure.Message = name + " did not confirm its start within 1 minute. It may still be starting."
		}
		failure.Suggestion = fmt.Sprintf("Look before you start it again: %s ls -- %s, or %s check -- %s",
			flavor.Binary, core.CommandWord(name), flavor.Binary, core.CommandWord(unconfirmed.Pane))
		return publish(stdout, stderr, wrap(failure), false)
	}
	return publish(stdout, stderr, wrap(bindingFailure("PTY_LAUNCH_FAILED", "No member was launched: built-in host startup failed.", 1)), false)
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
	server, failure := b.ptyServer(ctx, evidence)
	if failure != nil {
		return bindingEntry{}, failure
	}
	selected.destination = core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: evidence.PaneID}
	// A resume --new (freshResume) reconciles the prior binding like a resume:
	// native fresh binds through bind_existing_identity (reconcile_before_bind).
	prior := &selected.resume
	if selected.freshResume != nil {
		prior = &selected.freshResume
	}
	snapshot := *prior
	resumePrior := snapshot != nil && snapshot.PriorBinding != nil
	namedSaved := selected.reconcileSavedName && existing.identity != nil && existing.identity.Lifetime == core.LifetimeSaved
	namedTemporary := selected.reconcileTemporaryName && existing.identity != nil && existing.identity.Lifetime == core.LifetimeTemporary
	reconcileNamed := !evidence.Relaunching && (namedSaved || namedTemporary)
	if !evidence.Relaunching && (resumePrior || reconcileNamed && existing.binding != nil) {
		fresh, err := pty.ObserveMemberCaller(ctx, root, evidence.PaneID, evidence.Socket, os.Getpid())
		if err != nil || fresh == nil || fresh.Relaunching || fresh.Supervisor != evidence.Supervisor ||
			fresh.Program != evidence.Program || !reflect.DeepEqual(fresh.Marker, evidence.Marker) {
			return bindingEntry{}, bindingUnverified()
		}
		if resumePrior {
			*prior, err = b.reconcilePriorBinding(ctx, selected, snapshot, b.probePriorBinding(ctx, root, *snapshot.PriorBinding))
			if err != nil {
				return bindingEntry{}, bindingRejected(err)
			}
			existing.binding = (*prior).PriorBinding
		}
	}
	if reconcileNamed {
		if namedTemporary {
			selected, err = b.reconcileTemporaryNameBinding(ctx, selected, existing)
		} else {
			selected, err = b.reconcileSavedNameBinding(ctx, root, selected, existing)
		}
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
		if reconcileNamed && namedTemporary && existing.identity != nil && evidence.Marker.IdentityID != existing.identity.ID {
			return bindingEntry{}, b.occupiedPTYRunRefusal(ctx, selected, existing.identity.ID, server, evidence)
		}
		if existing.identity == nil || existing.identity.ID != evidence.Marker.IdentityID {
			// Only a name that another member has comes here; a new one renames.
			owner := evidence.Marker.Name
			if current, err := b.findEntry(ctx, string(evidence.Marker.IdentityID)); err == nil && current.identity != nil {
				owner = current.identity.Name
			}
			failure := terminalOfAnother(owner, "Nothing changed.")
			failure.Suggestion = "Use its own name here: " + flavor.Binary + " this -- " + core.CommandWord(string(owner))
			return bindingEntry{}, failure
		}
		if existing.binding == nil {
			return bindingEntry{}, bindingUnverified()
		}
		old := *existing.binding
		server.ID = old.Server.ID
		if server != old.Server || evidence.PaneID != old.PaneID || !sameMarkedBinding(old, *existing.identity, *evidence.Marker) {
			return bindingEntry{}, bindingUnverified()
		}
		expected = &old.ID
	} else if old := existing.binding; old != nil && !movedBinding(old, selected.moving) {
		state, _ := core.EvaluateBinding(*existing.identity, old, b.probePriorBinding(ctx, root, *old))
		if state != core.BindingEndpointLost || existing.identity.Lifetime == core.LifetimeTemporary {
			return bindingEntry{}, b.nameUnproven(ctx, *existing.identity, *old, state)
		}
	}
	target := core.Binding{ID: core.BindingID(talkUUID()), Server: server, PaneID: evidence.PaneID,
		PanePID: evidence.Program.PID, PaneIncarnation: &evidence.Program.StartIdentity}
	identity, reservation, _, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return bindingEntry{}, failure
	}
	if reconcileNamed && namedTemporary && existing.identity == nil {
		// Freeze the replacement inserted by reservation before activation.
		selected.savedNameEntry = &bindingEntry{identity: identity}
	}
	published, err := evidence.PublishBinding(ctx, root, reservation.Target, *identity, expected)
	if err == nil && !published {
		b.compensateBinding(ctx, reservation, *identity, false)
	}
	if err != nil || !published {
		return bindingEntry{}, bindingUnverified()
	}
	fromShell := evidence.Shell
	evidence.Shell = false // The publication made the shell the member's program.
	probe, err := observePTYBinding(ctx, root, reservation.Target)
	if state, _ := core.EvaluateBinding(*identity, &reservation.Target, probe); err != nil || state != core.BindingActive {
		return bindingEntry{}, bindingUnverified()
	}
	entry, failure := b.activatePublishedBinding(ctx, *identity, reservation, existing.binding, selected)
	if failure != nil {
		if expected == nil || fromShell {
			// Another start came first: this terminal must not keep the mark.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			_, _ = evidence.ClearBinding(cleanup, root, reservation.Target)
		}
		b.compensateBinding(ctx, reservation, *identity, false)
	}
	return entry, failure
}

const terminalShellOlder = "TERMINAL_SHELL_OLDER"

// olderTerminalShell: a supervisor that an older version started runs this
// shell and cannot name it, so no command here can act for its member.
func olderTerminalShell() *output.Failure {
	failure := bindingFailure(terminalShellOlder, "This terminal was started by an older "+flavor.Binary+
		", which cannot start its agent from a shell. Nothing changed.", 1)
	failure.Suggestion = "Choose Resume over this terminal on the board, or leave this shell with: exit"
	return failure
}

// occupiedPTYRunRefusal diagnoses a different exact owner without claiming
// the destination or changing the reconciled name.
func (b bindingCLI) occupiedPTYRunRefusal(ctx context.Context, selected bindingSelection, identity core.IdentityID,
	server core.ServerEvidence, evidence pty.MemberCallerEvidence,
) *output.Failure {
	key := core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: evidence.PaneID}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{
		ID: evidence.PaneID, PID: evidence.Program.PID, Incarnation: &evidence.Program.StartIdentity, Marker: evidence.Marker,
	}}}
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		if err := verifyBindingLaunchSelection(tx, selected); err != nil {
			return err
		}
		bindings := tx.Bindings()
		occupied, err := bindings.FindByEndpoint(key)
		if err != nil {
			return err
		}
		if occupied == nil || occupied.Server != server || occupied.IdentityID == identity {
			return bindingUnverified()
		}
		owner, err := tx.Identities().FindByID(occupied.IdentityID)
		if err != nil {
			return err
		}
		if owner == nil {
			return bindingUnverified()
		}
		if state, _ := core.EvaluateBinding(*owner, occupied, probe); state != core.BindingActive {
			return bindingUnverified()
		}
		pendingPane, err := bindings.FindReservationByEndpoint(key)
		if err != nil {
			return err
		}
		pendingIdentity, err := bindings.FindReservationByIdentity(identity)
		if err != nil {
			return err
		}
		if pendingPane != nil || pendingIdentity != nil {
			return bindingUnverified()
		}
		return bindingFailure("PANE_ALREADY_BOUND", "Pane is already bound to another name.", 5)
	})
	return bindingRejected(err)
}

// ptyServer is the member's server evidence. Native host/pty.rs resolve
// takes the server ID from the shared host_servers registry for this
// supervisor incarnation, so native and Go readers match the same binding.
func (b bindingCLI) ptyServer(ctx context.Context, evidence pty.MemberCallerEvidence) (core.ServerEvidence, *output.Failure) {
	recorder, ok := b.store.(externalServerRecorder)
	if !ok {
		return core.ServerEvidence{}, bindingUnverified()
	}
	serverID, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: "pty", SocketPath: evidence.Socket,
		ServerPID: evidence.Supervisor.PID, ServerStartTime: evidence.Supervisor.StartIdentity}, b.now())
	if err != nil {
		return core.ServerEvidence{}, bindingRejected(err)
	}
	if !core.ValidUUID(serverID) {
		return core.ServerEvidence{}, bindingUnverified()
	}
	return core.ServerEvidence{Host: "pty", ID: serverID, Socket: evidence.Socket,
		PID: evidence.Supervisor.PID, StartTime: evidence.Supervisor.StartIdentity}, nil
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
