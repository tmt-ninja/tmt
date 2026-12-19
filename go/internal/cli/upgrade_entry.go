package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var upgradeChannelOption = optionSpec{name: "channel", value: true, help: "Select a release channel"}

func registerUpgradeEntryGrammar() {
	command := grammar.child("upgrade")
	command.summary = "Upgrade TMT and offer missing official integrations"
	command.options = []string{"yes", "channel", "to", "unpin", "allow-schema-ahead"}
	options = append(options,
		optionSpec{name: "to", value: true, help: "Install and pin an exact version"},
		optionSpec{name: "unpin", help: "Remove the version pin and resume channel updates"},
		optionSpec{name: "allow-schema-ahead", help: "Allow a PR schema ahead of latest alpha"})
}

type coreUpgradeSource interface {
	Metadata(context.Context, release.NativeChannel, string, string) (release.NativeUpgradeMetadata, error)
	Acquire(context.Context, release.NativeUpgradeMetadata, func(release.NativeProgress)) (release.NativeCandidate, error)
}

var defaultCoreUpgradeSource = publishedReleaseSource

// publishedReleaseSource reads published releases and keeps the last accepted
// signed pointer sequences under the tmt home. A trial never installs, and a
// root that cannot be resolved keeps no sequences.
func publishedReleaseSource() *release.NativeSource {
	root, failure := adapterRoot()
	if failure != nil || flavor.Trial {
		return release.NewNativeSource("")
	}
	return release.NewNativeSource(root.Dir)
}

func (app application) runUpgrade(ctx context.Context, invocation invocation, stdout, stderr io.Writer) int {
	invoke.PinCore()
	if flavor.Trial {
		return publish(stdout, stderr, bindingFailure("NATIVE_UPGRADE_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1), invocation.json)
	}
	channel, exact, unpin, failure := upgradeIntent(invocation)
	if failure != nil {
		return publish(stdout, stderr, failure, invocation.json)
	}
	// Before any warning, fetch or write: an Intel Mac has nothing to
	// upgrade to (native native_upgrade_command.rs, #7273).
	if refusal := platformRefusal("NATIVE_INSTALL_UNSUPPORTED"); refusal != nil {
		return publish(stdout, stderr, refusal, invocation.json)
	}
	// Native warns before it inspects anything, in every output mode.
	if invocation.has("allow-schema-ahead") {
		if _, err := fmt.Fprintln(stderr, "Warning: allowing a PR application schema ahead of latest alpha. Local data is never downgraded; returning to alpha may be unavailable until alpha catches up."); err != nil {
			return 1
		}
	}
	readInstallation := install.ReadNativeInstallation
	if flavor.NativeCompatible {
		readInstallation = install.InspectNativeInstallation
	}
	// Native prepare_upgrade inspects the installation first, so an unmanaged
	// executable is refused as such whatever channel was asked for.
	current, err := readInstallation(app.hookFlusherExecutable)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	// Only the merged CLI has PR candidates and their installer protocol.
	if !flavor.NativeCompatible && (channel.IsPR() || current.State().Channel.IsPR()) {
		return publish(stdout, stderr, failedUpgrade(install.ErrNativeHandoffUnsupported), invocation.json)
	}
	if invocation.has("to") && exact == "" {
		return publish(stdout, stderr, failedUpgrade(errors.New("Select a valid exact version or unpin, not both.")), invocation.json)
	}
	selection, err := release.SelectNativeUpgrade(current.State(), channel, exact, unpin)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	screen := app.upgradeScreen(invocation, stdout, stderr)
	human := app.caller.mayPromptUpgrade(ctx, screen.interaction, os.Getpid())
	report := upgradeReport{
		launcher: current.Launcher(), state: current.State(), skippedPinned: selection.SkippedPinned,
		before: installedUpgradeVersions(current.Prefix(), current.State().Version),
		repeat: upgradeRepeatCommand(invocation, channel, exact),
	}

	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	runner := app.upgradeRunner
	if runner == nil {
		runner = process.Runner{}
	}
	env := os.Environ()
	yes := invocation.has("yes")
	explicit := channel != "" || exact != "" || unpin
	if selection.SkippedPinned {
		plan, failure := app.preparePublicCompleteUpgrade(ctx, current.Prefix(), true)
		if failure != nil {
			return publish(stdout, stderr, failure, invocation.json)
		}
		preview := upgradePreview{current: current.State().Version, migration: "migration unknown", human: human, yes: yes, explicit: explicit}
		proceed, consent, err := approveUpgradePlan(ctx, screen, preview, plan, stdout, stderr)
		if err != nil {
			return publish(stdout, stderr, failedUpgrade(err), invocation.json)
		}
		if !proceed {
			return 0
		}
		if flavor.NativeCompatible {
			report.recordCompleteUpgrade(finishCompleteExtensionUpgrade(ctx, runner, env, current.Executable(), current.Prefix(), plan, consent, stdout, stderr, invocation.json))
			report.retiredSquadHint = retiredSquadUpgradeHint(current.Prefix())
		}
		report.readGuidance(ctx, current.Prefix())
		return report.publish(stdout, stderr, invocation.json)
	}

	candidate, err := app.upgradeCandidate(ctx, current, selection, invocation.has("allow-schema-ahead"))
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	next, err := selection.Plan(current.State(), candidate.version)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	complete, failure := app.preparePublicCompleteUpgrade(ctx, current.Prefix(), false)
	if failure != nil {
		return publish(stdout, stderr, failure, invocation.json)
	}
	migration := "migration unknown"
	if human {
		migration = upgradeMigrationDetail(ctx, candidate.coreSchema)
	}
	preview := upgradePreview{current: current.State().Version, selected: next.Version, migration: migration, human: human, yes: yes, explicit: explicit}
	proceed, extensionConsent, err := approveUpgradePlan(ctx, screen, preview, complete, stdout, stderr)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	if !proceed {
		return 0
	}
	if err := ctx.Err(); err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	finish := func(progress *upgradeProgress, active string) int {
		report.finishActivatedUpgrade(ctx, runner, progress, current.Executable(), active, env)
		if flavor.NativeCompatible && report.failure == nil {
			result := finishCompleteExtensionUpgrade(ctx, runner, env, active, current.Prefix(), complete,
				extensionConsent, stdout, stderr, invocation.json)
			report.recordCompleteUpgrade(result)
			if !result.Interrupted {
				report.paneRenameHints = app.upgradePaneRenameHints(ctx)
				report.pickerHint = install.ClaudePickerHint(ctx)
				if !current.RequiresLayoutMove() {
					report.formerPrefixHint = install.NativeFormerPrefixHint(active)
				}
			}
			report.retiredSquadHint = retiredSquadUpgradeHint(current.Prefix())
		}
		report.readGuidance(ctx, current.Prefix())
		return report.publish(stdout, stderr, invocation.json)
	}
	if next.Version != candidate.version {
		return finish(nil, current.Executable())
	}

	var progress *upgradeProgress
	if showUpgradeProgress(current.State().Version, next.Version, explicit) {
		progress = newUpgradeProgress(stdout, invocation.json)
		defer progress.close()
	}
	activation, err := candidate.activate(ctx, runner, env, progress.observe)
	report.changed = activation.Changed
	if activation.Changed {
		report.state = activation.State
	}
	if err != nil {
		progress.settle(true, false)
		if !activation.Changed {
			return publish(stdout, stderr, failedUpgrade(err), invocation.json)
		}
		report.failActivated(err)
		report.readGuidance(ctx, current.Prefix())
		return report.publish(stdout, stderr, invocation.json)
	}
	return finish(progress, activation.ActiveExecutable)
}

// upgradeCandidate is the release an upgrade previews and then activates:
// published channel metadata, or an admitted PR candidate (native
// upgrade/preview.rs prepare_product_with).
type upgradeCandidate struct {
	version    string
	coreSchema func() (uint32, bool)
	activate   func(context.Context, ports.Process, []string, func(release.NativeProgress)) (install.NativeActivation, error)
}

func (app application) upgradeCandidate(ctx context.Context, current install.NativeInstallation,
	selection release.NativeUpgradeSelection, allowSchemaAhead bool,
) (upgradeCandidate, error) {
	var root home.Root
	if selection.Channel.IsPR() || current.State().Channel.IsPR() {
		// Native reads the local schema from the discovered Core database.
		var failure *output.Failure
		if root, failure = adapterRoot(); failure != nil {
			return upgradeCandidate{}, errors.New(failure.Message)
		}
	}
	if selection.Channel.IsPR() {
		source := install.NativePRSource{Client: release.NewNativeHTTPSClient(), Lookup: invoke.LookupEnv, Root: root}
		prepared, err := install.PrepareNativePRUpgrade(ctx, source, current, selection, allowSchemaAhead)
		if err != nil {
			return upgradeCandidate{}, err
		}
		return upgradeCandidate{
			version:    prepared.Version,
			coreSchema: func() (uint32, bool) { return prepared.CoreSchema, true },
			activate: func(ctx context.Context, runner ports.Process, env []string, observe func(release.NativeProgress)) (install.NativeActivation, error) {
				return install.ActivateNativePRUpgrade(ctx, runner, env, current, prepared, source, observe)
			},
		}, nil
	}
	source := app.upgradeSource
	if source == nil {
		source = defaultCoreUpgradeSource()
	}
	metadata, err := source.Metadata(ctx, selection.Channel, selection.Exact, current.Target())
	if err != nil {
		return upgradeCandidate{}, err
	}
	return upgradeCandidate{
		version:    metadata.Version,
		coreSchema: metadata.CoreSchemaVersion,
		activate: func(ctx context.Context, runner ports.Process, env []string, observe func(release.NativeProgress)) (install.NativeActivation, error) {
			acquired, err := source.Acquire(ctx, metadata, observe)
			if err != nil {
				return install.NativeActivation{}, err
			}
			if flavor.NativeCompatible {
				return install.ActivateNativeHandoff(ctx, runner, env, root, current, selection, acquired, observe)
			}
			return install.ActivateNativeUpgrade(ctx, current, selection, acquired, observe)
		},
	}, nil
}

// showUpgradeProgress is native execute_with_schema_consent's show_progress:
// the Core block is drawn when the selected version differs from the installed
// one or the selection was explicit. A same-version activation that only moves
// the installation to the current layout draws none.
func showUpgradeProgress(current, selected string, explicit bool) bool {
	return selected != current || explicit
}

// The former installation is reported from directory entries alone. Its files,
// executables and symlink targets are never opened.
func retiredSquadUpgradeHint(prefix string) string {
	retired := filepath.Join(prefix, "lib", "tmt-squad")
	if _, err := os.Lstat(retired); err != nil {
		return ""
	}
	note := fmt.Sprintf("Squad at %s is left as it is: TMT no longer upgrades it, replaces it with Ops or switches its board.", retired)
	if _, err := os.Lstat(filepath.Join(prefix, "bin", "tmt-ops")); err != nil {
		note += " Install Ops with: tmt extension install ops --yes."
	}
	note += " Ops moves your Squad config and data on first use; a running former board defers that until it exits."
	if root, failure := adapterRoot(); failure == nil {
		consents, err := exthooks.List(root)
		if err == nil && slices.ContainsFunc(consents, func(consent exthooks.Consent) bool { return consent.Name == "squad" }) {
			note += " Withdraw its hook consent with: tmt extension hooks disable squad."
		}
	}
	var leftovers []string
	for _, command := range []string{"tmt-squad", "tmt-sq"} {
		path := filepath.Join(prefix, "bin", command)
		if _, err := os.Lstat(path); err == nil {
			leftovers = append(leftovers, path)
		}
	}
	return note + " Remove " + strings.Join(append(leftovers, retired), ", ") + " by hand when you no longer need them."
}

func (app application) preparePublicCompleteUpgrade(ctx context.Context, prefix string, pinned bool) (*completeExtensionUpgradePlan, *output.Failure) {
	if !flavor.NativeCompatible {
		return &completeExtensionUpgradePlan{installed: &extensionUpgradePlan{}}, nil
	}
	root, failure := adapterRoot()
	if failure != nil {
		return nil, failure
	}
	latest := app.extensionLatest
	if !pinned && latest == nil {
		latest = defaultPublishedExtensionSource().LatestExtensionVersion
	}
	plan := prepareCompleteExtensionProducts(ctx, root, prefix, pinned, nil, latest)
	plan.providers = prepareCompleteExtensionProviders(root, prefix)
	return plan, nil
}

func (r *upgradeReport) finishActivatedUpgrade(ctx context.Context, runner ports.Process, progress *upgradeProgress, running, active string, env []string) {
	if !flavor.NativeCompatible {
		if ctx.Err() != nil {
			progress.settle(true, false)
			r.failure = &upgradeFailure{Code: "NATIVE_UPGRADE_INTERRUPTED", Message: "Binary installation completed; upgrade was interrupted."}
			r.exitStatus = 130
		} else if r.changed {
			progress.settle(false, false)
		} else {
			progress.close()
		}
		return
	}
	if ctx.Err() == nil {
		r.skills = observeUpgradeSkills(ctx, runner, active, env)
	}
	if ctx.Err() != nil {
		progress.settle(true, false)
		message := "Native binary installation completed; managed skill refresh was interrupted."
		if r.skills != nil {
			message = "Native binary installation completed; update was interrupted during managed skill refresh. Inspect the skill report."
		}
		r.failure = &upgradeFailure{Code: "NATIVE_UPGRADE_INTERRUPTED", Message: message}
		r.exitStatus = 130
		if r.skills == nil {
			// Native leaves here through publish() (native_upgrade_command.rs
			// :183-196), whose Notices::default() (:487-510) holds no prior
			// versions: the failed Core row shows only its version. An
			// interrupt during the refresh goes through finish() and keeps
			// them.
			r.before = nil
		}
		return
	}
	if r.changed {
		progress.settle(false, r.skills.Status == "warning")
	} else {
		progress.close()
	}
	// Close progress before the advisory workers.
	r.observePostUpgrade(ctx, runner, running, active, env)
}

// failActivated is native's exit for an activation error that carries an
// activated report (native_upgrade_command.rs :154-166): publish() with
// Notices::default() (:487-510), so the account has no prior versions and the
// failed Core row shows only its version.
func (r *upgradeReport) failActivated(err error) {
	failed := failedUpgrade(err)
	r.failure, r.exitStatus = failed.failure, failed.exitStatus
	r.before = nil
}

func upgradeIntent(inv invocation) (release.NativeChannel, string, bool, *output.Failure) {
	missing := func(message string) *output.Failure {
		return &output.Failure{Code: "USAGE_ERROR", Message: message, Status: 1}
	}
	raw := inv.options["channel"]
	channel := release.NativeChannel(strings.ToLower(raw))
	if inv.has("channel") && channel != release.NativeStable && channel != release.NativeAlpha && !validUpgradePR(raw) {
		return "", "", false, missing(fmt.Sprintf("error: invalid value '%s' for '--channel <channel>': Select stable, alpha or pr<N> with a positive bounded PR number.\n", raw))
	}
	if inv.has("to") && inv.has("unpin") {
		usage := "Usage: " + flavor.Binary + " upgrade --to <to>"
		if inv.json {
			usage += " --json"
		}
		return "", "", false, missing("error: the argument '--to <to>' cannot be used with '--unpin'\n\n" + usage + "\n")
	}
	return channel, inv.options["to"], inv.has("unpin"), nil
}

func validUpgradePR(value string) bool {
	number, ok := strings.CutPrefix(value, "pr")
	parsed, err := strconv.ParseUint(number, 10, 31)
	return ok && err == nil && parsed > 0 && strconv.FormatUint(parsed, 10) == number
}

func (r *upgradeReport) observePostUpgrade(ctx context.Context, runner ports.Process, running, active string, env []string) {
	root, failure := adapterRoot()
	if failure != nil {
		if flavor.NativeCompatible {
			r.databaseRename = failedUpgradeRename(failure.Message)
		}
		r.databaseCompaction = failedUpgradeCompaction(failure.Message)
		report := install.IntegrationRefreshUnavailable(failure.Message)
		r.integrations = &report
		return
	}
	r.observePostUpgradeWorkers(ctx, runner, root, running, active, env)
}

func (r *upgradeReport) observePostUpgradeWorkers(ctx context.Context, runner ports.Process, root home.Root, running, active string, env []string) {
	// Native runs the three bounded workers whenever the upgrade has not
	// failed (native_upgrade_command.rs execute_with_schema_consent and
	// finish): an interrupt arriving here is reported by the extension phase
	// and never cuts a worker short or skips the integrations.
	ctx = context.WithoutCancel(ctx)
	if flavor.NativeCompatible {
		r.databaseRename = runUpgradeRename(ctx, runner, root, active, env)
	}
	r.databaseCompaction = runUpgradeCompaction(ctx, runner, root, running, active, env)
	report := runUpgradeIntegrations(ctx, runner, root, active, env)
	r.integrations = &report
}

func runUpgradeRename(ctx context.Context, runner ports.Process, root home.Root, active string, env []string) *upgradeRenameReport {
	if root.TrialNative {
		// Trial observes the names locally. An activated executable can be
		// a replacement build with authority to carry out the rename.
		result, err := storage.RenameDatabase(ctx, root)
		if err != nil {
			return failedUpgradeRename(err.Error())
		}
		report := &upgradeRenameReport{Status: string(result.Status)}
		if result.Status == storage.DatabaseRenameRefused {
			report.Reason = &result.Reason
		}
		return report
	}
	data, err := runUpgradeDatabaseStep(ctx, runner, root, active, "__native-rename-database", env)
	if err != nil {
		return failedUpgradeRename(err.Error())
	}
	var keys map[string]json.RawMessage
	var report upgradeRenameReport
	if json.Unmarshal(data, &keys) == nil && json.Unmarshal(keys["status"], &report.Status) == nil {
		switch report.Status {
		case "absent", "current", "renamed", "in-use":
			if len(keys) == 1 {
				return &report
			}
		case "refused":
			if len(keys) == 2 && json.Unmarshal(keys["reason"], &report.Reason) == nil && report.Reason != nil {
				return &report
			}
		}
	}
	return failedUpgradeRename("the new executable returned an invalid report")
}

// A different trial executable has no proved trial gate.
func runUpgradeCompaction(ctx context.Context, runner ports.Process, root home.Root, running, active string, env []string) *upgradeCompactionReport {
	if root.TrialNative && active != running {
		return failedUpgradeCompaction("the activated executable has no verified trial backup protection")
	}
	data, err := runUpgradeDatabaseStep(ctx, runner, root, active, "__native-compact-database", env)
	if err != nil {
		return failedUpgradeCompaction(err.Error())
	}
	if report := decodeUpgradeCompaction(data); report != nil {
		return report
	}
	return failedUpgradeCompaction("the new executable returned an invalid report")
}

// Activated workers in the replacement build discover the invocation's
// native defaults themselves. Other builds still pin their guarded root.
func activatedWorkerEnv(env []string, root home.Root) []string {
	if nativeWorkerCutover && !root.TrialNative {
		return env
	}
	return home.CompanionEnv(env, root)
}

// Match native_upgrade_command/database.rs for both advisory workers.
func runUpgradeDatabaseStep(ctx context.Context, runner ports.Process, root home.Root, active, command string, env []string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, errors.New("the new executable did not complete")
	}
	out, err := runner.Run(ctx, ports.ProcessSpec{
		Path: active, Args: []string{command, "--json"},
		Env: activatedWorkerEnv(env, root), Timeout: 60 * time.Second, MaxOut: 16 << 10,
	})
	if err != nil || out.Truncated || out.ExitCode != 0 && out.ExitCode != 1 {
		return nil, errors.New("the new executable did not complete")
	}
	if len(out.Stderr) != 0 || !utf8.Valid(out.Stdout) || !json.Valid(out.Stdout) {
		return nil, errors.New("the new executable returned an invalid report")
	}
	if out.ExitCode == 1 {
		var failure struct {
			Error struct{ Message *string }
		}
		_ = json.Unmarshal(out.Stdout, &failure)
		if failure.Error.Message != nil {
			return nil, errors.New(*failure.Error.Message)
		}
		return nil, errors.New("it failed")
	}
	return out.Stdout, nil
}

func decodeUpgradeCompaction(data []byte) *upgradeCompactionReport {
	var keys map[string]json.RawMessage
	if json.Unmarshal(data, &keys) != nil {
		return nil
	}
	var report upgradeCompactionReport
	if json.Unmarshal(keys["status"], &report.Status) != nil {
		return nil
	}
	switch report.Status {
	case "absent", "current", "in-use":
		if len(keys) == 1 {
			return &report
		}
	case "compacted":
		if len(keys) == 3 && json.Unmarshal(keys["bytesBefore"], &report.BytesBefore) == nil &&
			json.Unmarshal(keys["bytesAfter"], &report.BytesAfter) == nil && report.BytesBefore != nil && report.BytesAfter != nil {
			return &report
		}
	case "refused":
		if len(keys) == 2 && json.Unmarshal(keys["reason"], &report.Reason) == nil && report.Reason != nil {
			return &report
		}
	}
	return nil
}

// platformRefusal is native native_install_command::platform_refusal: the
// plain refusal on a platform with no native artifact, such as an Intel Mac
// (#7273). It is checked before anything is fetched, written or pinned.
func platformRefusal(code string) *output.Failure {
	return platformRefusalFor(runtime.GOOS, runtime.GOARCH, code)
}

func platformRefusalFor(goos, goarch, code string) *output.Failure {
	if _, ok := release.NativeTarget(goos, goarch); ok {
		return nil
	}
	return bindingFailure(code, release.UnsupportedPlatformMessage(goos, goarch), 1)
}
