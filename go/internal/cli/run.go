package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type foregroundLaunch func(context.Context, home.Root, ports.Store, bindingEntry, runPlan, io.Writer, io.Writer) int

type runPlan struct {
	// retireFailedAuto is native run.rs:827-836: a spawn that failed before
	// any child existed retires the temporary automatic identity it created.
	retireFailedAuto func(context.Context) error
	// admissionOff is native can_admit false: the launch runs, but its
	// foreground is never admitted (automatic delivery is off).
	admissionOff bool
	// builtin: the caller is in no host, so the built-in host runs it.
	builtin       bool
	binding       bindingSelection
	provider      string
	command       ports.ProcessSpec
	resume        *core.ResumeExpectation
	codexChannel  *channel.QualifiedCodexPlan
	claudeChannel bool
	piChannel     bool
	channelChoice *bool
	channelNote   string
	closeStore    func() error
	// launchFailure reports a refusal of a resume --driver with its launch
	// effect (spawned: the new agent started); nil for every other launch.
	launchFailure func(failure *output.Failure, spawned bool) *output.Failure
	// launcher is the agent command as typed, which native LaunchPreset::capture
	// records; command.Path stays the resolved executable that runs.
	launcher string
	// rebound is native switch_driver::rebound_preset for a resume --driver of
	// a remembered record (nil otherwise); it returns nil with no replayed preset.
	rebound func(core.BindingID, core.ProcessIncarnation) *ports.LaunchPresetCapture
	// settings are the model and effort a restart changes for the session it
	// resumes; nil fields stay, and nil records nothing.
	settings *launchSettings
	// autoNameNotice is native run.rs's automatic-name line, printed by the
	// launch just before it spawns.
	autoNameNotice string
	// plain is a command no driver claims (native run.rs claim None);
	// plainProgram is its admitted plain_program, nil for a basic driver.
	plain        bool
	plainProgram *string
	// fileSettings: providers.toml supplied the command or child environment
	// (native run.rs file_settings), so no launch preset is captured.
	fileSettings bool
	// profile is the isolated provider profile this launch uses, "" for none.
	profile       string
	profileReport *providerProfileReport
	// options is what checkStartOptions decided. No agent starts without it.
	options *startOptionsPlan
}

// runCallerHosts are run's lazy caller-host checks: external names the
// shipped host of a verified caller pane, "" for none, and outside reports a
// caller in no host at all. Either may be nil (no such caller).
type runCallerHosts struct {
	external func() string
	outside  func() bool
}

func prepareRun(ctx context.Context, root home.Root, inv invocation, hosts runCallerHosts,
	providers providerconfig.Config) (runPlan, *output.Failure) {
	plan, failure := prepareAgentRun(ctx, root, inv, hosts, providers)
	if failure == nil && !plan.builtin {
		plan.launcher = inv.operands[1]
	}
	return plan, failure
}

// selectRunCommand is native run.rs naming and select_command for a fresh
// run: a bare registered provider with no identity of that name is launched
// under an automatic name (bind_auto_identity); such a name held by an
// identity needs an explicit command; a command never starts with '-'; and
// a name alone relaunches the identity's preferred harness. Native reads no
// configured default besides that remembered preference.
func (app application) selectRunCommand(ctx context.Context, root home.Root, inv invocation) (invocation, bool, *output.Failure) {
	name, command := inv.operands[0], inv.operands[1:]
	registered := freshRelaunchable(core.DriverName(name))
	if !registered && len(command) > 0 && !strings.HasPrefix(command[0], "-") {
		return inv, false, nil
	}
	if registered && len(command) > 0 && command[0] == name {
		return inv, false, nil // The member's name, then its command.
	}
	existing, failure := app.runIdentityPreference(ctx, root, name)
	if failure != nil {
		return inv, false, failure
	}
	if registered && existing.found && (len(command) == 0 || strings.HasPrefix(command[0], "-")) {
		return inv, false, bindingFailure("RUN_NAME_COLLISION", fmt.Sprintf(
			"'%s' is both an identity and a registered command. Use `%s run %s %s` to launch that identity, or `%s run <new-name> %s` for a new one.",
			name, flavor.Binary, name, name, flavor.Binary, name), 5)
	}
	auto := registered && !existing.found
	if auto {
		command = append([]string{name}, command...)
		name = name + "-" + strings.ReplaceAll(talkUUID(), "-", "")[:12]
	}
	if len(command) > 0 && strings.HasPrefix(command[0], "-") {
		return inv, false, bindingFailure("USAGE_ERROR", "The command must not start with '-'. Put TMT options before the name.", 1)
	}
	if len(command) == 0 {
		if existing.preferred == nil || !freshRelaunchable(*existing.preferred) {
			return inv, false, runCommandRequired()
		}
		command = []string{string(*existing.preferred)}
	}
	inv.operands = append([]string{name}, command...)
	return inv, auto, nil
}

func runCommandRequired() *output.Failure {
	return bindingFailure("USAGE_ERROR", "Specify a command, e.g. "+flavor.Binary+" run opus claude; no usable harness is remembered.", 1)
}

type runIdentity struct {
	found     bool
	preferred *core.DriverName
}

// runIdentityPreference is native selected_identity and the identity's
// session preferences: whether NAME names an identity, and its preferred
// harness.
func (app application) runIdentityPreference(ctx context.Context, root home.Root, name string) (runIdentity, *output.Failure) {
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return runIdentity{}, launchStorageFailure(root, err)
		}
		defer opened.Close()
		store = opened
	}
	var found runIdentity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		// Native run.rs:58 resolve_identity: a name no identity holds is
		// not found, and the run's own validation refuses it later.
		identity, err := core.ResolveIdentity(tx.Identities(), name)
		if err != nil || identity == nil {
			return err
		}
		found.found = true
		snapshot, err := tx.Bindings().ReadResume(identity.ID)
		if err == nil && snapshot != nil {
			found.preferred = snapshot.PreferredDriver
		}
		return err
	})
	if err != nil {
		var refusal *output.Failure
		if errors.As(err, &refusal) {
			return runIdentity{}, refusal
		}
		return runIdentity{}, bindingRejected(err)
	}
	return found, nil
}

// externalHostRefused is native run_command.rs execute for an explicit
// external host the caller is not in.
func externalHostRefused(host string) *output.Failure {
	return &output.Failure{Code: "HOST_NOT_AVAILABLE", Status: 3,
		Message:    "This terminal is not in " + host + ". Nothing was started.",
		Suggestion: "Run the same command in a " + host + " pane, or leave out --host."}
}

// launchCaller is native Host::for_caller: the caller's verified pane in a
// host that run and resume know by name (clapLaunchHost), after nested tmux
// precedence, or nil outside one. A host that is too slow to say is a failure.
func (app application) launchCaller(ctx context.Context, root home.Root) (*host.ExternalFocusCaller, *output.Failure) {
	selection, failure := app.selectExternalCaller(ctx, host.ReadExternalApprovals(root).ForStart(), host.RequiredCallerBudget+time.Second)
	if failure != nil && failure.Code == "PANE_NOT_FOUND" {
		return nil, failure
	}
	if failure != nil || selection.Caller == nil || !slices.Contains(clapLaunchHost, selection.Caller.Server.Host) {
		return nil, nil
	}
	return selection.Caller, nil
}

// callerOutsideAnyHost is native run_observed's built-in fallback test:
// no TMUX, no TMUX_PANE, and no non-empty caller variable of an approved
// external driver or the built-in host (host.rs CallerEnvironment
// declared).
func (app application) callerOutsideAnyHost(root home.Root) bool {
	if _, set := app.caller.lookup("TMUX"); set {
		return false
	}
	if _, set := app.caller.lookup("TMUX_PANE"); set {
		return false
	}
	for _, name := range append(host.ExternalCallerVariables(root), "TMT_PTY_PANE", "TMT_PTY_SOCKET") {
		if value, _ := app.caller.lookup(name); value != "" {
			return false
		}
	}
	return true
}

// launchCallerUnverified is native run_command.rs execute when a run or
// resume names no built-in member and the caller pane cannot be resolved.
func launchCallerUnverified() *output.Failure {
	return bindingFailure("PANE_NOT_FOUND",
		"The caller pane could not be verified; no member was launched and no fallback was used.", 3)
}

// settingsRefused is native run.rs settings_refused: --model or --effort
// that the command's driver cannot apply (new_launch_settings_admitted).
func settingsRefused() *output.Failure {
	return bindingFailure("RESUME_SETTINGS_INVALID",
		"--model and --effort need a known agent whose driver can apply them; pass other flags after the command instead. No agent was launched.", 1)
}

// admitLaunchSettings is native run.rs new_launch_settings_admitted, before
// any lookup: --model and --effort need a driver with a runtime (claude,
// codex, pi, agy) whose resume_settings accepts each value (valid_model);
// Antigravity accepts no effort. Any other command accepts neither.
func admitLaunchSettings(provider, model, effort string) bool {
	if model == "" && effort == "" {
		return true
	}
	switch provider {
	case "claude", "codex", "pi", "agy":
	default:
		return false
	}
	if provider == "agy" && effort != "" {
		return false
	}
	return (model == "" || usage.ValidModel(model)) && (effort == "" || usage.ValidModel(effort))
}

// preparePlainRun is native run.rs for a command no driver claims: a plain
// program, or a basic driver (opencode, muse, cursor-agent) that runs without
// a driver session. It runs verbatim; admitLaunchSettings already refused
// --model and --effort, and --channel is refused here (channel.rs prepare).
func preparePlainRun(root home.Root, name core.ValidatedName, executable string, args []string, inv invocation) (runPlan, *output.Failure) {
	if inv.has("channel") {
		return runPlan{}, bindingFailure("CHANNEL_UNSUPPORTED", "This command has no message channel support.", 1)
	}
	dir, err := os.Getwd()
	if err != nil {
		return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1)
	}
	plan := runPlan{binding: bindingSelection{name: name, save: inv.has("save")}, plain: true,
		command: ports.ProcessSpec{Path: executable, Args: args, Dir: dir,
			Env: invoke.OverlayEnv(os.Environ(), []string{home.EnvHome + "=" + root.Dir, "TMT_AGENT=1"})}}
	// Native admission keeps plain_program only when no descriptor names the
	// executable's basename.
	program, nativeExecutables := core.PlainProgramName(inv.operands[1]), drivers.NativeExecutables()
	if program != nil && !slices.Contains(nativeExecutables[:], *program) {
		plan.plainProgram = program
	}
	return plan, nil
}

// requireLaunchSettings is native run_command.rs run_observed's prelude for
// every run and resume: the configuration loads (an invalid file refuses as
// its ConfigError), then a required channel needs experimental.channel,
// both before providers.toml is read.
func requireLaunchSettings(root home.Root, inv invocation) *output.Failure {
	settings, err := loadSettings(root)
	if err != nil {
		return configFileFailure(err)
	}
	if inv.has("channel") && settings["experimental.channel"].value != true {
		return bindingFailure("CHANNEL_DISABLED", "Message channels require experimental.channel=true.", 1)
	}
	if inv.headless && settings[headlessSetting].value != true {
		return headlessDisabled()
	}
	return nil
}

// prepareAgentRun prepares a run for the caller's own host.
func prepareAgentRun(ctx context.Context, root home.Root, inv invocation, hosts runCallerHosts,
	providers providerconfig.Config) (prepared runPlan, refused *output.Failure) {
	if len(inv.operands) < 2 {
		// selectRunCommand always names the command a run launches.
		return runPlan{}, runCommandRequired()
	}
	// Native parses run's name without validating it (parser.rs:345-353)
	// and validates it when binding, after host startup. This early check
	// keeps only the built-in target rules; the approved hosts' targets
	// refuse at the bind in runProvider.
	name, err := (core.HostTargets{}).ValidateName(inv.operands[0])
	if err != nil {
		return runPlan{}, bindingRejected(err)
	}
	if !admitLaunchSettings(filepath.Base(inv.operands[1]), inv.options["model"], inv.options["effort"]) {
		return runPlan{}, settingsRefused()
	}
	// Native run_observed: with no --host, Host::for_caller may elect the
	// caller's external pane, which then launches as an explicit run there.
	// Any other explicit host, tmux included, is not the caller's.
	if host := inv.options["host"]; host != "pty" && !inv.has("session") {
		external := ""
		if hosts.external != nil {
			external = hosts.external()
		}
		if host == "" {
			inv.options["host"] = external
		} else if host != external && (host != "tmux" || external != "" || hosts.outside != nil && hosts.outside()) {
			return runPlan{}, externalHostRefused(host)
		}
	}
	// Native run_observed (run_command.rs:270-279): a caller in no host at
	// all, with no --host, starts the built-in host before the command is
	// resolved.
	if inv.options["host"] == "" && hosts.outside != nil && hosts.outside() {
		return runPlan{builtin: true}, nil
	}
	// Native run.rs applies the file command only outside a resume.
	// The child environment applies to both.
	provider := filepath.Base(inv.operands[1])
	command, args := inv.operands[1], inv.operands[2:]
	selectedProfile, failure := launchProfile(inv)
	if failure != nil {
		return runPlan{}, failure
	}
	if selectedProfile != "" {
		if failure := profileProviderAdmitted(provider); failure != nil {
			return runPlan{}, failure
		}
		// The person's launch defaults are part of their setup, too.
		providers = providerconfig.Config{}
	}
	defer func() {
		if refused == nil {
			prepared, refused = applyProfile(ctx, root, prepared, selectedProfile)
		}
	}()
	fileCommand := false
	if len(inv.path) == 0 || inv.path[0] != "resume" {
		command, args, fileCommand = providers.ApplyCommand(provider, command, args)
	}
	fileEnv := providers.ChildEnvironment(provider)
	if inv.has("channel") && providerEnvChangesChild(fileEnv, invoke.LookupEnv) {
		return runPlan{}, providerEnvChannelRefused()
	}
	if fileCommand || len(fileEnv) > 0 {
		defer func() {
			if refused == nil {
				prepared.command.Env = invoke.OverlayEnv(prepared.command.Env, fileEnv)
				prepared.fileSettings = true
			}
		}()
	}
	executable, err := exec.LookPath(command)
	if err != nil {
		return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not find the requested executable. No agent was launched.", 1)
	}
	var driver ports.Driver
	switch provider {
	case "claude":
		driver = claude.Driver{Executable: executable}
	case "codex":
		driver = codex.Driver{Executable: executable}
	case "gemini":
		driver = gemini.Driver{Executable: executable}
	case "pi", "agy":
		// These explicit commands are composed below.
	default:
		return preparePlainRun(root, name, executable, args, inv)
	}
	dir, err := os.Getwd()
	if err != nil {
		return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not resolve the working directory. No agent was launched.", 1)
	}
	launch := ports.AgentLaunch{
		Name: name.DisplayName(), Dir: dir, HomeDir: root.Dir,
		Model: inv.options["model"], Effort: inv.options["effort"], Extra: args,
	}
	if provider == "agy" {
		if inv.has("channel") {
			return runPlan{}, bindingFailure("CHANNEL_UNSUPPORTED", "This command has no message channel support.", 1)
		}
		command, err := drivers.Command(provider, executable, launch, agy.WithLaunchModel(launch.Extra, launch.Model))
		if err != nil {
			return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the requested agent launch. No agent was launched.", 1)
		}
		return runPlan{binding: bindingSelection{name: name, save: inv.has("save")}, provider: provider,
			command: command, channelChoice: new(false)}, nil
	}
	if provider == "pi" {
		plan := runPlan{binding: bindingSelection{name: name, save: inv.has("save")}, provider: provider}
		args := slices.Clone(launch.Extra)
		for _, setting := range []struct{ flag, value string }{{"--model", launch.Model}, {"--thinking", launch.Effort}} {
			if setting.value == "" {
				continue
			}
			if index := slices.Index(args, setting.flag); index >= 0 {
				args = slices.Delete(args, index, min(index+2, len(args)))
			}
			args = append(args, setting.flag, setting.value)
		}
		plan.command, err = drivers.Command(provider, executable, launch, args)
		if err != nil {
			return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the requested agent launch. No agent was launched.", 1)
		}
		if inv.has("channel") {
			command, failure := preflightPiLaunch(ctx, root, plan.command)
			if failure != nil {
				return runPlan{}, failure
			}
			plan.command, plan.piChannel = command, true
		}
		plan.channelChoice = new(plan.piChannel)
		return plan, nil
	}
	plan := runPlan{binding: bindingSelection{name: name, save: inv.has("save")}, provider: driver.Name()}
	if inv.has("channel") && driver.Name() == string(core.DriverCodex) {
		return prepareCodexChannel(ctx, root, plan, driver.(codex.Driver), launch)
	}
	if inv.has("channel") && driver.Name() != string(core.DriverClaude) {
		return runPlan{}, bindingFailure("CHANNEL_UNSUPPORTED", "This command has no message channel support.", 1)
	}
	plan.command, err = driver.LaunchCommand(launch)
	if err != nil {
		return runPlan{}, bindingFailure("RUN_LAUNCH_FAILED", "Could not prepare the requested agent launch. No agent was launched.", 1)
	}
	if inv.has("channel") {
		command, note, failure := preflightClaudeLaunch(ctx, root, plan.command)
		if failure != nil {
			return runPlan{}, failure
		}
		plan.command, plan.channelNote, plan.claudeChannel = command, note, true
	}
	if driver.Name() == string(core.DriverClaude) || driver.Name() == string(core.DriverCodex) {
		choice := plan.claudeChannel
		plan.channelChoice = &choice
	}
	return plan, nil
}

func applyRememberedOptions(inv *invocation, options *startOptionsPlan, typed bool) *output.Failure {
	if options == nil || typed {
		return nil
	}
	dir, _ := os.Getwd()
	if inv.options == nil {
		inv.options = map[string]string{}
	}
	if options.next.Model != nil && !inv.has("model") {
		inv.options["model"] = *options.next.Model
	}
	if options.next.Effort != nil && !inv.has("effort") {
		inv.options["effort"] = *options.next.Effort
	}
	words, ok := options.give(dir, nil)
	if !ok {
		return startOptionsUnavailable()
	}
	inv.operands = append(inv.operands, words...)
	return nil
}

func (app application) runProvider(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	if inv.has("session") && !inv.has("dry-run") {
		return publish(stdout, stderr, app.runInSession(ctx, root, inv, stderr), inv.json)
	}
	if inv.has("resume") {
		return app.runResume(ctx, root, inv, stdout, stderr)
	}
	if inv.has("dry-run") {
		return publish(stdout, stderr, profileDryRun(ctx, root, inv), inv.json)
	}
	// Native run_command.rs run_observed (:245) fences the implicit caller
	// before anything can bind or execute the supplied child.
	if len(inv.operands) > 0 {
		if failure := requireIndependentHost(ctx, inv.operands[0]); failure != nil {
			return publish(stdout, stderr, failure, false)
		}
	}
	if failure := requireLaunchSettings(root, inv); failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	providers, failure := readLaunchProviders(root)
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	app.providers = providers
	var member *pty.MemberCallerEvidence
	if len(inv.operands) >= 1 {
		var failure *output.Failure
		member, failure = app.launchMember(ctx, root, inv.options["host"], inv.operands[0])
		if failure != nil {
			return publish(stdout, stderr, failure, false)
		}
		if member == nil && inv.options["host"] == "" {
			own, failure := app.anotherMembersTerminal(ctx, root, inv, false)
			if failure != nil {
				return publish(stdout, stderr, failure, false)
			}
			if own {
				inv.options["host"] = "pty"
			}
		}
		if member != nil {
			inv.options["host"] = "pty"
		} else if inv.options["host"] == "pty" {
			if failure := announcePTYProfile(ctx, root, inv, stderr); failure != nil {
				return publish(stdout, stderr, failure, false)
			}
			return app.startPTYLaunch(ctx, root, inv, false, inv.operands[0], stdout, stderr)
		}
	}
	typed := len(inv.operands) > 1
	inv, autoNamed, failure := app.selectRunCommand(ctx, root, inv)
	typed = typed || autoNamed
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	var external *host.ExternalFocusCaller
	var slow *output.Failure
	hosts := runCallerHosts{external: func() string {
		if external, slow = app.launchCaller(ctx, root); external == nil {
			return ""
		}
		return external.Server.Host
	}}
	if app.processEntry {
		hosts.outside = func() bool { return app.callerOutsideAnyHost(root) }
	}
	// The built-in host checks before it opens a terminal, and once more in it.
	var options *startOptionsPlan
	after := ctx
	builtin := false
	if hosts.outside != nil {
		// Asked once: a start that goes to the built-in host keeps no mark here.
		outside := hosts.outside()
		builtin = outside && inv.options["host"] == ""
		hosts.outside = func() bool { return outside }
	}
	if !builtin {
		// The first look at the store is already part of the start.
		var started func()
		ctx, started = waitForStore(ctx, root, inv.operands[0])
		defer started()
		options, failure = app.checkRunOptions(ctx, root, inv, typed, member != nil, stderr)
		if failure != nil {
			return publish(stdout, stderr, calledOff(ctx, failure), false)
		}
		if !storage.StillWanted(ctx) {
			return publish(stdout, stderr, calledOff(ctx, nil), false)
		}
		if failure := applyRememberedOptions(&inv, options, typed); failure != nil {
			return publish(stdout, stderr, failure, false)
		}
	}
	plan, failure := prepareRun(ctx, root, inv, hosts, app.providers)
	if slow != nil {
		failure = slow
	}
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	plan.options = options
	if plan.builtin {
		if failure := announcePTYProfile(ctx, root, inv, stderr); failure != nil {
			return publish(stdout, stderr, failure, false)
		}
		return app.startPTYLaunch(ctx, root, inv, false, inv.operands[0], stdout, stderr)
	}
	plan.binding.autoNamed = autoNamed
	if plan.profileReport != nil {
		_ = plan.profileReport.Human(stderr)
	}
	if plan.channelNote != "" {
		_ = warn(stderr, flavor.Binary+": "+plan.channelNote)
	}
	if app.launch == nil {
		// Production supplies the foreground launcher at startup.
		return publish(stdout, stderr, bindingUnavailable("foreground runtime admission"), false)
	}

	bindings := newBindingCLI(app.store, app.caller.lookup).forStart()
	var claim callerClaim
	if member == nil && external == nil {
		claim, failure = bindings.callerClaim(ctx)
		if failure != nil {
			return publish(stdout, stderr, bindings.slowStart(launchCallerUnverified()), false)
		}
	}
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return publish(stdout, stderr, calledOff(ctx, launchStorageFailure(root, err)), false)
		}
		plan.closeStore = sync.OnceValue(opened.Close)
		store = opened
	}
	defer app.finishObservedRun(after, root, member == nil && external == nil, plan.closeStore, stderr,
		"could not close launch state cleanly; inspect identity status before retrying")
	bindings.store, bindings.root = store, root
	// Native create_or_resolve and create_auto_named both validate the
	// binding name after host preflight. Automatic runs use the generated
	// name selected above, and PTY supervisor re-entry reaches this check.
	if _, err := core.ValidateName(string(plan.binding.name.DisplayName())); err != nil {
		return publish(stdout, stderr, bindingRejected(err), false)
	}
	plan.binding.reconcileSavedName = true
	var entry bindingEntry
	switch {
	case external != nil:
		entry, failure = bindings.bindExternalCaller(ctx, root, external, plan.binding)
	case member == nil:
		plan.binding.reconcileTemporaryName = !autoNamed
		entry, failure = bindings.bind(ctx, claim.pane, claim, plan.binding)
	default:
		plan.binding.reconcileTemporaryName = !autoNamed
		entry, failure = bindings.bindPTY(ctx, root, *member, plan.binding)
	}
	if failure != nil {
		return publish(stdout, stderr, calledOff(ctx, failure), false)
	}
	if retiresFailedAutoLaunch(plan.binding.autoNamed, entry) {
		created := entry
		plan.retireFailedAuto = func(ctx context.Context) error { return bindings.retireFailedAutoLaunch(ctx, created) }
	}
	if plan.binding.autoNamed && entry.identity != nil {
		// Native run.rs:688-695: the launch reports an automatic name just
		// before it spawns the agent.
		kind := map[bool]string{true: "Saved", false: "Temporary"}[plan.binding.save]
		plan.autoNameNotice = fmt.Sprintf("%s name: %s; name this agent with %s this <name>", kind, entry.identity.Name, flavor.Binary)
	}
	return app.launch(ctx, root, store, entry, plan, stdout, stderr)
}

// Native run_command.rs closes launch storage before its advisory caller event.
// The caller's tmux coordinates select the candidate; topology proves ancestry.
func (app application) finishObservedRun(ctx context.Context, root home.Root, tmuxCaller bool, closeStore func() error, stderr io.Writer, closeWarning string) {
	if closeStore != nil {
		if err := closeStore(); err != nil {
			_ = warn(stderr, closeWarning)
		}
	}
	if tmuxCaller {
		app.captureCallerWorkspace(ctx, root, nil)
	}
}

func (app application) captureCallerWorkspace(ctx context.Context, root home.Root, commandAt *uint64) {
	if app.caller.lookup == nil || app.tmux == nil {
		return
	}
	raw, _ := app.caller.lookup("TMUX")
	pane, _ := app.caller.lookup("TMUX_PANE")
	claim, ok := parseCallerClaim(raw, pane)
	if !ok {
		return
	}
	client, err := app.tmux()
	if err != nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	if commandAt == nil {
		_, _ = workspace.CaptureTmuxCallerEvent(ctx, root, claim.pane.Server, claim.pane.PaneID, os.Getpid(), client)
		return
	}
	_, _ = workspace.RefreshTmuxCaller(ctx, root, claim.pane.Server, claim.pane.PaneID, os.Getpid(), *commandAt, client)
}

// launchStorageFailure is native run_command.rs:292-300: a data directory
// that cannot be written is STORAGE_NOT_WRITABLE naming it, any other open
// failure IDENTITY_ERROR.
func launchStorageFailure(root home.Root, err error) *output.Failure {
	return storageAccessFailure(root, err, "No command was launched.",
		bindingFailure("IDENTITY_ERROR", "Could not access launch identity state.", 1))
}

// retiresFailedAutoLaunch is native run.rs:832 'auto_named && bound.created':
// a failed spawn retires the automatic identity only when this run inserted
// it (BindResult.created), never one a repeated automatic bind resolved.
func retiresFailedAutoLaunch(autoNamed bool, entry bindingEntry) bool {
	return autoNamed && entry.identityCreated
}
