package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var upgradeChannelOption = optionSpec{name: "channel", value: true, help: "Select a release channel"}

func init() {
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

var defaultCoreUpgradeSource = release.NewNativeSource

func (app application) runUpgrade(ctx context.Context, invocation invocation, stdout, stderr io.Writer) int {
	if flavor.Trial {
		return publish(stdout, stderr, bindingFailure("NATIVE_UPGRADE_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1), invocation.json)
	}
	channel, exact, unpin, failure := upgradeIntent(invocation)
	if failure != nil {
		return publish(stdout, stderr, failure, invocation.json)
	}
	if strings.HasPrefix(string(channel), "pr") || invocation.has("allow-schema-ahead") {
		return publish(stdout, stderr, failedUpgrade(errors.New("Native PR upgrade admission is unavailable.")), invocation.json)
	}
	readInstallation := install.ReadNativeInstallation
	if flavor.NativeCompatible {
		readInstallation = install.InspectNativeInstallation
	}
	current, err := readInstallation(app.hookFlusherExecutable)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	if invocation.has("to") && exact == "" {
		return publish(stdout, stderr, failedUpgrade(errors.New("Select a valid exact version or unpin, not both.")), invocation.json)
	}
	selection, err := release.SelectNativeUpgrade(current.State(), channel, exact, unpin)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	noninteractive := !app.caller.mayPromptUpgrade(ctx, app.upgradeInteraction(invocation, stdout, stderr), os.Getpid())
	report := upgradeReport{launcher: current.Launcher(), state: current.State(), before: current.State().Version, skippedPinned: selection.SkippedPinned}
	if selection.SkippedPinned {
		if noninteractive {
			plan, failure := app.preparePublicCompleteUpgrade(ctx, current.Prefix(), true, invocation.has("yes"))
			if failure != nil {
				return publish(stdout, stderr, failure, invocation.json)
			}
			report.recordCompleteUpgrade(completeUpgradeWithoutConsent(plan))
		}
		return publish(stdout, stderr, report, invocation.json)
	}

	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	source := app.upgradeSource
	if source == nil {
		source = defaultCoreUpgradeSource()
	}
	runner := app.upgradeRunner
	if runner == nil {
		runner = process.Runner{}
	}
	env := os.Environ()
	metadata, err := source.Metadata(ctx, selection.Channel, selection.Exact, current.Target())
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	next, err := selection.Plan(current.State(), metadata.Version)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	changed := next != current.State() || current.RequiresLayoutMove() && next.Version == metadata.Version
	explicit := channel != "" || exact != "" || unpin
	var complete *completeExtensionUpgradePlan
	var frozen extensionUpgradeChildPlan
	var planErr error
	extensionConsent := invocation.has("yes")
	if noninteractive {
		var failure *output.Failure
		complete, failure = app.preparePublicCompleteUpgrade(ctx, current.Prefix(), false, extensionConsent)
		if failure != nil {
			return publish(stdout, stderr, failure, invocation.json)
		}
	} else {
		frozen, planErr = readExtensionUpgradeChildPlan(ctx, runner, current, env, nil)
		if err := ctx.Err(); err != nil {
			return publish(stdout, stderr, failedUpgrade(err), invocation.json)
		}
		var pending []extensionUpgradePlanPending
		if planErr == nil {
			pending = frozen.plan.Pending
		}
		var proceed bool
		proceed, extensionConsent, err = app.approveUpgrade(invocation, stdout, stderr, current.State().Version, next.Version, changed || explicit, pending)
		if err != nil {
			return publish(stdout, stderr, failedUpgrade(err), invocation.json)
		}
		if !proceed {
			return 0
		}
	}
	if err := ctx.Err(); err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	finish := func(progress *upgradeProgress, active string) int {
		report.finishActivatedUpgrade(ctx, runner, progress, current.Executable(), active)
		if report.failure == nil {
			switch {
			case complete != nil:
				result := finishCompleteExtensionUpgrade(ctx, runner, env, active, current.Prefix(), complete,
					extensionConsent, stdout, invocation.json)
				report.recordCompleteUpgrade(result)
			case ctx.Err() == nil:
				report.extensions = finishInstalledExtensionUpgrade(ctx, runner, env, active, frozen, planErr, extensionConsent, stdout, stderr, invocation.json)
			}
		}
		return publish(stdout, stderr, report, invocation.json)
	}
	if next.Version != metadata.Version {
		return finish(nil, current.Executable())
	}

	var progress *upgradeProgress
	if changed || explicit {
		progress = newUpgradeProgress(stdout, invocation.json)
		defer progress.close()
	}
	candidate, err := source.Acquire(ctx, metadata, progress.observe)
	if err != nil {
		progress.settle(true, false)
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	var activation install.NativeActivation
	if flavor.NativeCompatible {
		activation, err = install.ActivateNativeHandoff(ctx, runner, env, current, selection, candidate, progress.observe)
	} else {
		activation, err = install.ActivateNativeUpgrade(ctx, current, selection, candidate, progress.observe)
	}
	report.changed = activation.Changed
	if activation.Changed {
		report.state = activation.State
	}
	if err != nil {
		progress.settle(true, false)
		if !activation.Changed {
			return publish(stdout, stderr, failedUpgrade(err), invocation.json)
		}
		failed := failedUpgrade(err)
		report.failure, report.exitStatus = failed.failure, failed.exitStatus
		return publish(stdout, stderr, report, invocation.json)
	}
	return finish(progress, activation.ActiveExecutable)
}

func (app application) preparePublicCompleteUpgrade(ctx context.Context, prefix string, pinned, extensions bool) (*completeExtensionUpgradePlan, *output.Failure) {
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
	return plan.withDefaults(extensions), nil
}

func (r *upgradeReport) finishActivatedUpgrade(ctx context.Context, runner ports.Process, progress *upgradeProgress, running, active string) {
	if ctx.Err() == nil {
		r.skills = observeUpgradeSkills(ctx, runner, active)
	}
	if ctx.Err() != nil {
		progress.settle(true, false)
		message := "Native binary installation completed; managed skill refresh was interrupted."
		if r.skills != nil {
			message = "Native binary installation completed; update was interrupted during managed skill refresh. Inspect the skill report."
		}
		r.failure = &upgradeFailure{Code: "NATIVE_UPGRADE_INTERRUPTED", Message: message, Cause: ctx.Err().Error()}
		r.exitStatus = 130
		return
	}
	if r.changed {
		progress.settle(false, r.skills.Status == "warning")
	} else {
		progress.close()
	}
	// Close progress before the advisory workers.
	r.observePostUpgrade(ctx, runner, running, active)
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

func (app application) upgradeInteraction(inv invocation, stdout, stderr io.Writer) clistyle.Interaction {
	outputFile, _ := stdout.(*os.File)
	diagnostic, _ := stderr.(*os.File)
	return clistyle.DetectInteraction(inv.json, app.stdin, outputFile, diagnostic)
}

func (app application) approveUpgrade(inv invocation, stdout, stderr io.Writer, current, selected string, material bool,
	pending []extensionUpgradePlanPending) (proceed, extensions bool, err error) {
	if app.upgradeInteraction(inv, stdout, stderr).Prompt() != clistyle.Interactive || !material && len(pending) == 0 {
		return true, inv.has("yes"), nil
	}
	if _, err := fmt.Fprintf(stdout, "  %s  %s → %s\n", flavor.Binary, current, selected); err != nil {
		return false, false, err
	}
	for _, row := range pending {
		if _, err := fmt.Fprintf(stdout, "  tmt-%s  %s → %s\n", row.Product, row.Version, row.Selected); err != nil {
			return false, false, err
		}
	}
	if inv.has("yes") {
		return true, true, nil
	}
	if _, err := io.WriteString(stderr, "  Upgrade? [Y/n] "); err != nil {
		return false, false, err
	}
	answer, err := bufio.NewReaderSize(app.stdin, 256).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return false, false, err
	}
	switch strings.ToLower(strings.TrimSpace(string(answer))) {
	case "", "y", "yes":
		return true, true, nil
	default:
		_, err := io.WriteString(stdout, "  No components were changed.\n")
		return false, false, err
	}
}

func (r *upgradeReport) observePostUpgrade(ctx context.Context, runner ports.Process, running, active string) {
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
	r.observePostUpgradeWorkers(ctx, runner, root, running, active)
}

func (r *upgradeReport) observePostUpgradeWorkers(ctx context.Context, runner ports.Process, root home.Root, running, active string) {
	if flavor.NativeCompatible {
		r.databaseRename = runUpgradeRename(ctx, runner, root, active)
	}
	r.databaseCompaction = runUpgradeCompaction(ctx, runner, root, running, active)
	if ctx.Err() == nil {
		report := runUpgradeIntegrations(ctx, runner, root, active)
		r.integrations = &report
	}
}

func runUpgradeRename(ctx context.Context, runner ports.Process, root home.Root, active string) *upgradeRenameReport {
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
	data, err := runUpgradeDatabaseStep(ctx, runner, root, active, "__native-rename-database")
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
func runUpgradeCompaction(ctx context.Context, runner ports.Process, root home.Root, running, active string) *upgradeCompactionReport {
	if root.TrialNative && active != running {
		return failedUpgradeCompaction("the activated executable has no verified trial backup protection")
	}
	data, err := runUpgradeDatabaseStep(ctx, runner, root, active, "__native-compact-database")
	if err != nil {
		return failedUpgradeCompaction(err.Error())
	}
	if report := decodeUpgradeCompaction(data); report != nil {
		return report
	}
	return failedUpgradeCompaction("the new executable returned an invalid report")
}

// Match native_upgrade_command/database.rs for both advisory workers.
func runUpgradeDatabaseStep(ctx context.Context, runner ports.Process, root home.Root, active, command string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, errors.New("the new executable did not complete")
	}
	out, err := runner.Run(ctx, ports.ProcessSpec{
		Path: active, Args: []string{command, "--json"},
		Env: home.CompanionEnv(os.Environ(), root), Timeout: 60 * time.Second, MaxOut: 16 << 10,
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
