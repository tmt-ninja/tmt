// Package cli is the application layer, the Go port of rust/crates/tmt-cli:
// the grammar registry, typed invocations and use-case composition over ports.
// Owner: go-3. cmd/tmt calls Main only.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/rex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tick"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Version is injected at build time with -ldflags "-X .../cli.Version=...";
// a build without it reports its flavor's dev version.
var Version = flavor.DevVersion

// ProcessMain is the executable's one invocation: it also registers the
// approved host grammars for the process (core.RegisterExternalHosts, written
// once per process) and may start this executable as the built-in host.
// Before anything else it marks inherited descriptors close-on-exec
// (invoke.RetainForCallOnly), so a caller's lease covers this call only.
// Only cmd/tmt calls it.
func ProcessMain(args []string, stdout, stderr io.Writer) int {
	invoke.RetainForCallOnly()
	return runMain(args, stdout, stderr, true)
}

// Main runs one invocation and returns the process exit status. In-process
// callers (tests) may call it repeatedly, so it registers no host grammars.
func Main(args []string, stdout, stderr io.Writer) int {
	return runMain(args, stdout, stderr, false)
}

func runMain(args []string, stdout, stderr io.Writer, processEntry bool) int {
	if processEntry {
		process.ContinueSuspendedChildren()
		process.SuspendBetweenWrites()
	}
	// The Rex driver is this executable. It answers before anything of TMT's
	// is set up, so a driver call opens no store, configuration or notes.
	if len(args) > 0 && args[0] == driverprotocol.Subcommand {
		if _, driverCall := invoke.LookupEnv(driverprotocol.CallEnv); !driverCall {
			return publish(stdout, stderr, bindingFailure("DRIVER_CALL_REFUSED",
				flavor.Binary+" answers "+driverprotocol.Subcommand+" only when "+flavor.Binary+" itself calls a host driver.", 1), slices.Contains(args, "--json"))
		}
		return rex.Serve(args, os.Stdin, stdout, Version)
	}
	app := systemApplication()
	app.processEntry = processEntry
	if executable, err := os.Executable(); err == nil {
		// Native main.rs declare_core: choose the companions' callback once,
		// before any command can change the active release.
		invoke.DeclareCore(install.CallbackExecutable(executable))
		app.hookFlusherExecutable = executable
		app.launch = app.launchForeground
	}
	return app.run(context.Background(), args, stdout, stderr)
}

func systemApplication() application {
	client := sync.OnceValues(newTmuxClient)
	app := application{
		stdin:        os.Stdin,
		caller:       systemCaller(client),
		tmux:         client,
		live:         systemLiveTalkHost(client),
		timerManager: runTimerManager,
		// Before the launcher below is bound, so both share it.
		operationLaunch: &operationLaunch{},
	}
	app.launch = app.launchForeground
	return app
}

type application struct {
	// providers is the providers.toml a run or resume read once at entry.
	providers providerconfig.Config
	stdin     *os.File
	requests  ports.RequestService
	store     ports.Store
	// hookStarted replaces a provider callback's budget start in tests.
	hookStarted        time.Time
	caller             callerSelector
	live               liveTalkHost
	tmux               func() (tmux.Client, error)
	launch             foregroundLaunch
	requestDiagnostics io.Writer
	// cutoverNotice receives native's line about a moved default data
	// directory; nil for the commands that own their output.
	cutoverNotice         io.Writer
	hookFlusherExecutable string
	timerManager          tick.TimerManager
	extensionLatest       extensionLatestVersion
	extensionPreview      func(context.Context, string, string) (release.NativeExtensionPreview, error)
	extensionAcquire      release.ExtensionArchiveAcquirer
	extensionRemoteRunner ports.Process
	upgradeSource         coreUpgradeSource
	upgradeRunner         ports.Process
	upgradeTerminal       *upgradeTerminal
	// processEntry is set only by ProcessMain, the executable's one
	// invocation: core's host registry is written once per process, and only
	// this executable may start itself as the built-in host for a run outside
	// any host (an in-process caller's os.Executable is not tmt).
	processEntry bool
	// callerSession is the post-output caller-session discovery of an
	// invocation that learns one (native main.rs learn_session), run once.
	callerSession func()
	// operationLaunch is what the launch of this invocation left behind for
	// a member operation; nil in an application that launches nothing.
	operationLaunch *operationLaunch
	// held is set once a restore has asked about the start options of all its
	// members, so that no part of it asks again.
	held map[core.IdentityID]bool
	// earlier is the file with the commands that go back to the conversations
	// a restore with new ones leaves, once that restore has told them.
	earlier *string
	// declined takes the names of the members that a person then left out.
	declined *[]string
}

func (app application) run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	// Native main.rs Invocation::Version: the version alone. A bare -V or
	// --version needs no grammar, help pages or state.
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-V") {
		if _, err := fmt.Fprintf(stdout, "%s%s\n", Version, release.VersionLabel); err == nil {
			return 0
		}
	}
	ensureGrammar()
	app.cutoverNotice = stderr
	_, driverCall := invoke.LookupEnv(driverprotocol.CallEnv)
	if !driverCall || adapterHelpOnly(args) {
		if status, handled := app.runAdapterCommand(ctx, args, stdout, stderr); handled {
			return status
		}
	}
	invocation, failure := parse(args)
	if driverCall {
		adapterCommand := isDriverAdapterCommand(args)
		if adapterCommand || failure == nil && !invocation.help && !invocation.version {
			_, extensionHelp := externalHelpCandidate(args)
			prefixed, _ := prefixedExtensionCandidate(args)
			return publish(stdout, stderr, bindingFailure("DRIVER_CALL_REFUSED",
				flavor.Binary+" runs no command for a host driver; a driver gets what it needs in its request.", 1),
				!extensionHelp && prefixed == "" && (invocation.json || adapterCommand && slices.Contains(args, "--json")))
		}
	}
	if failure != nil {
		return publish(stdout, stderr, failure, invocation.json)
	}
	if !invocation.combinedRestore() && learnsCallerSession(invocation) {
		// Native main.rs: flush the user's result, then optional discovery.
		// execute runs it earlier, before its workspace refresh; this covers
		// the paths that return before that point, at most once.
		app.callerSession = sync.OnceFunc(func() { app.observeCallerSession(ctx, stdout, stderr) })
		defer app.callerSession()
	}
	var err error
	switch {
	case invocation.help:
		if len(args) == 0 {
			err = writeStartHere(ctx, stdout)
		}
		if err == nil {
			err = renderHelp(stdout, invocation.path)
		}
		out, _ := stdout.(*os.File)
		if err == nil && len(invocation.path) == 0 && !invocation.json && clistyle.DetectInteraction(false, app.stdin, out, nil).Stdout {
			if setup, ok := inspectCompletion(invocation, invoke.LookupEnv).(completionReport); ok && !setup.Installed {
				_, err = fmt.Fprintf(stdout, "Tip: shell completion is not set up; run %s completion to see the line to add.\n", flavor.Binary)
			}
		}
	case invocation.version:
		// Native main.rs Invocation::Version: the version alone.
		_, err = fmt.Fprintf(stdout, "%s%s\n", Version, release.VersionLabel)
	case invocation.path[0] == "learn":
		err = writeLearn(stdout, invocation)
	case invocation.path[0] == "__completion-script":
		err = writeCompletionScript(stdout, invocation.operands[0])
	case invocation.path[0] == "__complete":
		err = writeCompletion(ctx, stdout, invocation)
	default:
		return app.execute(ctx, invocation, stdout, stderr)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: Could not write CLI output: %s\n", err)
		return 1
	}
	return 0
}

// presentPostamble is native main.rs:206-214 for a command that returned
// before execute resolved its root: the Herdr driver hint whatever the
// status, else one drift warning after a success. The root is only read
// from the environment here (native skill_reminder.rs present_driver_hint
// :175-177 shows nothing when its paths cannot be discovered); no store is
// opened, no host is asked and no root is moved. Recording a shown hint is
// the one write, as in native (hint_cadence.rs due_today).
func (app application) presentPostamble(inv invocation, status int, stderr io.Writer) {
	hinted, drift := driverHintEligible(inv), driftEligible(inv)
	if !hinted && !drift {
		return
	}
	userHome, err := processHome()
	if err != nil {
		return
	}
	// Native discovers its paths, admitting or refusing the root, before
	// it records a hint (skill_reminder.rs :175-180, config/paths.rs
	// :127-145). This postamble moves no state, so a root that still waits
	// for its managed move gets neither line.
	if rootCutoverPending(userHome) {
		return
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		return
	}
	if hinted && presentDriverHint(root, stderr) {
		return
	}
	if drift && status == 0 {
		app.presentSkillDrift(root, userHome, stderr)
	}
}

// API help is rendered from embedded pages and cannot open request storage.
func adapterHelpOnly(args []string) bool {
	return slices.Equal(args, []string{"help", "api"}) ||
		len(args) == 2 && args[0] == "api" && (args[1] == "-h" || args[1] == "--help")
}

func isDriverAdapterCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if strings.HasPrefix(args[0], "-") {
		name, _ := prefixedExtensionCandidate(args)
		return name != ""
	}
	if _, help := externalHelpCandidate(args); help {
		return true
	}
	if args[0] == "api" {
		return true
	}
	if grammar.child(args[0]) != nil {
		return false
	}
	executable, err := extcmd.Resolve(args[0], os.Getenv("PATH"))
	return err != nil || executable != ""
}

func (app application) execute(ctx context.Context, invocation invocation, stdout, stderr io.Writer) (status int) {
	if invocation.path[0] == "upgrade" {
		return app.runUpgrade(ctx, invocation, stdout, stderr)
	}

	if invocation.path[0] == "__native-schema" {
		return runNativeSchemaExport(invocation, stdout, stderr)
	}

	if invocation.path[0] == "__native-install" && flavor.NativeCompatible {
		return app.runNativeHandoff(ctx, invocation, stdout, stderr)
	}

	if len(invocation.path) == 2 && invocation.path[0] == "extension" {
		// These three run before the root is resolved; native's are
		// ExtensionInstall, which reaches the ordinary postamble.
		code, early := 0, true
		switch invocation.path[1] {
		case "install":
			code = app.runExtensionInstall(ctx, invocation, stdout, stderr)
		case "upgrade":
			code = app.runExtensionUpgrade(ctx, invocation, stdout, stderr)
		case "rm":
			code = app.runExtensionRemove(ctx, invocation, stdout, stderr)
		default:
			early = false
		}
		if early {
			app.presentPostamble(invocation, code, stderr)
			return code
		}
	}

	if flavor.Trial {
		switch invocation.path[0] {
		case "__native-refresh-integrations", "__native-refresh-skills", "__native-upgrade-extensions":
			return publish(stdout, stderr, bindingFailure("NATIVE_UPGRADE_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1), invocation.json)
		}
	}

	if !flavor.NativeCompatible {
		switch invocation.path[0] {
		case "__native-refresh-integrations", "__native-refresh-skills", "__native-upgrade-extensions":
			return publish(stdout, stderr, bindingFailure("ISOLATED_INSTALLATION_REFUSED",
				"This worker can change shared installation state and requires the merged tmt build.", 1), invocation.json)
		}
	}

	if invocation.path[0] == "__native-upgrade-extensions" {
		return app.runExtensionUpgradeWorker(ctx, invocation, stdout, stderr)
	}

	if invocation.path[0] == "__native-refresh-integrations" {
		return app.runIntegrationRefresh(stdout)
	}

	if invocation.path[0] == "__native-refresh-skills" {
		return app.runGuidanceRefresh(ctx, invocation, stdout, stderr)
	}

	if invocation.path[0] == "__native-rename-database" && flavor.NativeCompatible {
		root, failure := app.quietCutover().activatedWorkerRoot(true, "DATABASE_RENAME_FAILED")
		if failure != nil {
			return publish(stdout, stderr, failure, invocation.json)
		}
		return publish(stdout, stderr, runStorageRename(ctx, root), invocation.json)
	}

	if invocation.path[0] == "__native-compact-database" && nativeWorkerCutover {
		root, failure := app.quietCutover().activatedWorkerRoot(true, "DATABASE_COMPACTION_FAILED")
		if failure != nil {
			return publish(stdout, stderr, failure, invocation.json)
		}
		return publish(stdout, stderr, runStorageCompaction(ctx, root), invocation.json)
	}

	if invocation.path[0] == "__allowance" {
		return app.runAllowance(ctx, invocation.operands[0])
	}

	if invocation.path[0] == "__consumption-sample" {
		return app.runUsageSample(ctx, stdout)
	}

	userHome, err := processHome()
	if invocation.path[0] == "__rule-hook" {
		// This callback only reads an existing managed root. Discovery
		// failures are silent and no post-command work belongs to it.
		if err == nil {
			if root, err := home.Resolve(invoke.LookupEnv, userHome); err == nil {
				app.observeRuleHook(ctx, root, invocation)
			}
		}
		return 0
	}
	if err != nil {
		failure := &output.Failure{Code: "HOME_UNKNOWN", Message: err.Error(), Status: 1}
		return publish(stdout, stderr, failure, invocation.json)
	}
	var root home.Root
	if nativeWorkerCutover && !plainNativeRoot(invocation.path) && !invocation.combinedRestore() {
		var failure *output.Failure
		root, failure = app.activatedWorkerRoot(true, "INTERNAL_ERROR")
		if failure != nil {
			refused := rootDiscoveryFailure(invocation.path, failure)
			if report, deferred := app.runRefusedRoot(ctx, invocation, refused, stderr); deferred {
				return publish(stdout, stderr, report, invocation.json)
			}
			return publish(stdout, stderr, refused, invocation.json)
		}
	} else {
		root, err = home.Resolve(invoke.LookupEnv, userHome)
		if err != nil {
			failure := &output.Failure{Code: "NATIVE_ROOT_REFUSED", Message: err.Error(), Status: 2}
			return publish(stdout, stderr, failure, invocation.json)
		}
	}
	if isHostList(invocation.path) {
		return publish(stdout, stderr, app.listHostStatus(ctx, root), invocation.json)
	}
	if invocation.combinedRestore() {
		// A preview or a rejected confirmation must not refresh approvals,
		// record programs, migrate a store or run extension hooks.
		return publish(stdout, stderr, app.workspaceCommand(ctx, root, invocation, stderr), invocation.json)
	}
	if invocation.path[0] == "providers" {
		// Native main.rs dispatches ProvidersShow before every optional effect.
		return publish(stdout, stderr, runProvidersShow(root), invocation.json)
	}
	if hinted, drift := driverHintEligible(invocation), driftEligible(invocation); hinted || drift {
		// Native main.rs:206-214: after the command's own effects, hook
		// delivery and workspace refresh (the defers registered below run
		// first). A Herdr pane without its driver gets the driver hint
		// whatever the result, and it replaces the passive drift line;
		// otherwise a successful human result may add one drift warning.
		defer func() {
			if hinted && presentDriverHint(root, stderr) {
				return
			}
			if drift && status == 0 && invocation.path[0] != approveCommand {
				app.hintWaitingPrograms(context.WithoutCancel(ctx), root, stderr)
				app.presentSkillDrift(root, userHome, stderr)
			}
		}()
	}
	refreshShippedHostApproval(ctx, root, invocation, stderr)
	if !flavor.Trial && shippedHostApprovalEligible(invocation) {
		recordOwnPrograms(ctx, root)
	}
	app.caller.external = app.observeImplicitCaller(root)
	app.caller.selectExternal = app.selectImplicitCaller(root)
	if app.processEntry && registersExternalHosts(invocation) {
		// Native main.rs:173 register_approved: approved hosts' pane IDs and
		// targets are known to every name check and identity lookup.
		core.RegisterExternalHosts(host.ReadExternalApprovals(root).Targets())
	}
	// Native main.rs order after dispatch and extension hooks: caller-session
	// discovery, then the workspace refresh.
	defer func() {
		for _, step := range postCommandSteps(app.callerSession != nil, workspaceRefreshEligible(invocation)) {
			switch step {
			case postCommandCallerSession:
				app.callerSession()
			case postCommandWorkspace:
				if buffered, ok := stdout.(interface{ Flush() error }); ok && buffered.Flush() != nil {
					return
				}
				now := uint64(time.Now().UnixMilli())
				app.captureCallerWorkspace(ctx, root, &now)
			}
		}
	}()
	ctx, flushHooks := extensionHookInvocation(ctx, root, invocation.path[0])
	defer flushHooks()
	switch invocation.path[0] {
	case "install":
		return publish(stdout, stderr, app.runInstallGuidance(ctx, root, invocation, stderr), invocation.json)
	case "uninstall":
		return app.runUninstall(ctx, invocation, root, userHome, stdout, stderr)
	case "setup":
		return app.runSetup(ctx, root, userHome, invocation, stdout, stderr)
	case "mcp":
		return app.runMCP(ctx, root, invocation, stdout, stderr)
	case "workspace":
		if report := app.workspaceCommand(ctx, root, invocation, stderr); report != nil {
			return publish(stdout, stderr, report, invocation.json)
		}
	case "service":
		if len(invocation.path) == 2 {
			return app.runService(ctx, root, invocation, stdout, stderr)
		}
	case tick.BackgroundCommand:
		return app.runBackgroundClock(ctx, root)
	case "tick":
		if len(invocation.path) == 2 && invocation.path[1] == "status" {
			return runTickStatus(root, invocation, stdout, stderr)
		}
		if len(invocation.path) == 1 || invocation.path[1] == "run" {
			return app.runTick(ctx, root, invocation, stdout, stderr)
		}
	case "orch":
		if len(invocation.path) == 3 && invocation.path[1] == "route" && invocation.path[2] == "allow" {
			return app.runOrchRouteAllow(ctx, root, invocation, stdout, stderr)
		}
		if len(invocation.path) == 3 && invocation.path[1] == "talks" && invocation.path[2] == "resume" {
			return app.runOrchTalkResume(ctx, root, invocation, stdout, stderr)
		}
		if orchConfigWriteCommand(invocation) {
			return app.runOrchConfigWrite(ctx, root, invocation, stdout, stderr)
		}
		if orchJobSendCommand(invocation) {
			return app.runOrchJobSend(ctx, root, invocation, stdout, stderr)
		}
		if orchJobApproveCommand(invocation) {
			return app.runOrchJobApprove(ctx, root, invocation, stdout, stderr)
		}
		if orchJobWriteCommand(invocation) {
			status := app.runOrchJobWrite(ctx, root, invocation, stdout, stderr)
			if status == 0 {
				_ = tick.WantClock(root) // advisory, like the start
				app.ensureClock(ctx, root, nil)
			}
			return status
		}
		return publish(stdout, stderr, runOrch(ctx, root, invocation), invocation.json)
	case approveCommand:
		return app.runApprove(ctx, root, invocation, stdout, stderr)
	case "evaluator":
		if len(invocation.path) == 2 {
			return app.runEvaluator(ctx, root, invocation, stdout, stderr)
		}
	case "storage":
		return publish(stdout, stderr, runStorage(ctx, root), invocation.json)
	case "terminal":
		return publish(stdout, stderr, app.runTerminal(ctx, root, invocation), invocation.json)
	case "__native-compact-database":
		return publish(stdout, stderr, runStorageCompaction(ctx, root), invocation.json)
	case "room":
		return publish(stdout, stderr, app.runRoom(ctx, root, invocation), invocation.json)
	case "extension":
		if len(invocation.path) > 1 && invocation.path[1] == "hooks" {
			return publish(stdout, stderr, runExtensionHooks(ctx, root, invocation), invocation.json)
		}
		if len(invocation.path) == 2 && invocation.path[1] == "ls" {
			return publish(stdout, stderr, app.listExtensions(ctx, invocation, os.Getenv("PATH")), invocation.json)
		}
	case "driver":
		if len(invocation.path) == 2 {
			switch invocation.path[1] {
			case "install":
				return app.runDriverInstall(ctx, root, userHome, invocation, stdout, stderr)
			case "ls":
				return publish(stdout, stderr, listDrivers(ctx, root, userHome), invocation.json)
			case "rm":
				return publish(stdout, stderr, removeDriver(ctx, root, invocation.operands[0]), invocation.json)
			}
		}
	case "host":
		if len(invocation.path) == 2 && invocation.path[1] == "templates" {
			return publish(stdout, stderr, listHostTemplates(ctx, root, invoke.LookupEnv), invocation.json)
		}
	case "completion":
		return publish(stdout, stderr, inspectCompletion(invocation, invoke.LookupEnv), invocation.json)
	case "init":
		return publish(stdout, stderr, initializeWorkspace(root), invocation.json)
	case "config":
		return publish(stdout, stderr, app.runConfig(ctx, root, invocation), invocation.json)
	case "identity":
		return app.presentIdentity(ctx, root, stdout, stderr, invocation)
	case "notes":
		return publish(stdout, stderr, app.runNotes(ctx, resolvedRoot(root), invocation), invocation.json)
	case "role", "preamble":
		return publish(stdout, stderr, app.runProfile(ctx, resolvedRoot(root), invocation), invocation.json)
	case "reply", "result", "inbox", "answer", "x", "talk", "send-now":
		return publish(stdout, stderr, app.runRequest(ctx, resolvedRoot(root), invocation, stderr), invocation.json)
	case "check":
		return publish(stdout, stderr, app.check(ctx, root, invocation), invocation.json)
	case "channel":
		return publish(stdout, stderr, app.runChannel(ctx, root, invocation), invocation.json)
	case "attach":
		return app.runAttach(ctx, root, invocation, stdout, stderr)
	case "focus":
		return app.runFocus(ctx, root, invocation, stdout, stderr)
	case "stop":
		return publish(stdout, stderr, app.runStop(ctx, root, invocation, stderr), invocation.json)
	case "unbind":
		return app.presentBinding(ctx, root, stdout, stderr, app.runUnbind(ctx, root), invocation.json)
	case "discover":
		return publish(stdout, stderr, app.runDiscover(ctx, root, invocation), invocation.json)
	case "marked":
		return app.presentBinding(ctx, root, stdout, stderr, app.runMarked(ctx, root, invocation), invocation.json)
	case "whoami":
		if invocation.has("context") {
			return publish(stdout, stderr, app.whoamiContext(ctx, root, invocation), invocation.json)
		}
		app.requestDiagnostics = stderr
		return publish(stdout, stderr, app.runBinding(ctx, root, invocation), invocation.json)
	case "add", "name", "rm", "mv", "ls":
		if status, continued := app.continueHere(ctx, root, invocation, stdout, stderr); continued {
			return status
		}
		return app.presentBinding(ctx, root, stdout, stderr, app.runBinding(ctx, root, invocation), invocation.json)
	case "resume":
		defer app.watchClock(ctx, root)()
		return app.runMemberLaunch(ctx, root, invocation, stdout, stderr, application.runResume)
	case "run":
		defer app.watchClock(ctx, root)()
		return app.runMemberLaunch(ctx, root, invocation, stdout, stderr, application.runProvider)
	case "restart":
		return publish(stdout, stderr, app.runRestart(ctx, root, invocation, stderr), invocation.json)
	case "__member-operation":
		return app.runMemberOperationWorker(ctx, root, invocation, stdout)
	case takeOverCommand:
		return app.runTakeOver(ctx, root, invocation, stdout)
	case "__hook":
		if invocation.has("caller-session") {
			return app.runCallerSessionWorker(ctx, root, invocation, stderr)
		}
		if invocation.has("worker") {
			return app.runHookWorker(ctx, root, invocation, stdout, stderr)
		}
		status := app.runHookParent(ctx, root, invocation, stdout, stderr)
		app.ensureClock(ctx, root, nil)
		return status
	case "__channel-server":
		return app.runChannelServerCommand(ctx, root, invocation, stdout, stderr)
	case "__pty-serve":
		defer app.watchClock(ctx, root)()
		return runPTYServe(ctx, root, invocation, stdout, stderr)
	case runtime.HeadlessCommand:
		return app.runHeadless(ctx, root, invocation, stdout, stderr)
	case "__reply-notice-worker", "__request-observer":
		return app.runNoticeWorker(ctx, root, invocation, stdout, stderr)
	case "__flush":
		return app.runHookFlush(ctx, root, invocation, stdout, stderr)
	case "__digest-hook":
		return app.runDigestHook(ctx, root, invocation, stdout, stderr)
	}
	// NOT PORTED (CLI-24,
	// CLI-30, CLI-31, CLI-32, CLI-33, CLI-34, CLI-35, CLI-36, CLI-37, CLI-38,
	// CLI-39, CLI-41, CLI-42, CLI-47, CLI-48, CLI-49):
	// Remaining public commands and internal entry points.
	failure := &output.Failure{
		Code: "NOT_PORTED", Message: fmt.Sprintf("Command '%s' is not yet ported.", strings.Join(invocation.path, " ")), Status: 2,
	}
	return publish(stdout, stderr, failure, invocation.json)
}

// plainNativeRoot identifies entry points that handle or skip managed discovery.
func plainNativeRoot(path []string) bool {
	// Native provider_config_command::show explicitly uses discover_read_only.
	if isHostList(path) || slices.Equal(path, []string{"providers", "show"}) {
		return true
	}
	switch path[0] {
	case "name":
		// Native binding_command.rs resolves the caller before ConfigPaths
		// discovery. runBinding activates this root after preflight.
		return true
	case "completion":
		// Native completion_command::run only inspects the selected shell startup file.
		return true
	case "__channel-server", "__pty-serve":
		// Native passes these workers their private directory explicitly (main::dispatch).
		return true
	case "__hook", "__digest-hook":
		// These callbacks own their provider-facing discovery failure output.
		return true
	}
	return false
}

func (app application) callbackRoot(root home.Root) (home.Root, *output.Failure) {
	if explicit, _ := invoke.LookupEnv(home.EnvHome); !nativeWorkerCutover || explicit != "" {
		return root, nil
	}
	return app.activatedWorkerRoot(true, "INTERNAL_ERROR")
}

// workspaceRefreshEligible mirrors native workspace_command.rs. Pure reads
// and commands with their own workspace events avoid the interval path.
func workspaceRefreshEligible(inv invocation) bool {
	switch inv.path[0] {
	case "talk", "reply", "answer", "check", "stop":
		return true
	case "focus":
		return !inv.has("client")
	}
	if len(inv.path) < 2 {
		return false
	}
	switch inv.path[0] {
	case "identity":
		if inv.path[1] == "create" {
			return true
		}
		if len(inv.path) != 3 {
			return false
		}
		switch inv.path[1] {
		case "meta":
			return inv.path[2] == "apply" || inv.path[2] == "set" || inv.path[2] == "rm"
		case "status":
			return inv.path[2] == "set" || inv.path[2] == "rm"
		}
	case "room":
		switch inv.path[1] {
		case "create", "rm", "join", "leave", "send", "broadcast":
			return true
		}
	case "role", "preamble":
		return inv.path[1] == "set" || inv.path[1] == "rm"
	case "x":
		switch inv.path[1] {
		case "ack", "ackall", "withdraw":
			return true
		}
	}
	return false
}
