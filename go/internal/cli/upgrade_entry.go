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

func (app application) runUpgrade(ctx context.Context, invocation invocation, stdout, stderr io.Writer) int {
	channel, exact, unpin, failure := upgradeIntent(invocation)
	if failure != nil {
		return publish(stdout, stderr, failure, invocation.json)
	}
	if strings.HasPrefix(string(channel), "pr") || invocation.has("allow-schema-ahead") {
		return publish(stdout, stderr, failedUpgrade(errors.New("Native PR upgrade admission is unavailable.")), invocation.json)
	}
	current, err := install.ReadNativeInstallation(app.hookFlusherExecutable)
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
	report := upgradeReport{launcher: current.Launcher(), state: current.State(), before: current.State().Version, skippedPinned: selection.SkippedPinned}
	if selection.SkippedPinned {
		return publish(stdout, stderr, report, invocation.json)
	}

	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	source := release.NewNativeSource()
	metadata, err := source.Metadata(ctx, selection.Channel, selection.Exact, current.Target())
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	next, err := selection.Plan(current.State(), metadata.Version)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	changed := next != current.State()
	explicit := channel != "" || exact != "" || unpin
	approved, err := app.approveUpgrade(invocation, stdout, stderr, current.State().Version, next.Version, changed || explicit)
	if err != nil {
		return publish(stdout, stderr, failedUpgrade(err), invocation.json)
	}
	if !approved {
		return 0
	}
	if next.Version != metadata.Version {
		report.databaseCompaction = observeUpgradeCompaction(ctx, current.Executable(), current.Executable())
		return publish(stdout, stderr, report, invocation.json)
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
	activation, err := install.ActivateNativeUpgrade(ctx, current, selection, candidate, progress.observe)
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
	if activation.Changed {
		// The new executable must own refresh. Its native managed refresh
		// entry is pending, so do not attribute stale guidance to this release.
		report.skillsWarning = "Native binary installation completed, but managed skill refresh from the new executable is unavailable."
		progress.settle(false, true)
	} else {
		progress.close()
	}
	// The release block is closed before advisory work or final output.
	report.databaseCompaction = observeUpgradeCompaction(ctx, current.Executable(), activation.ActiveExecutable)
	return publish(stdout, stderr, report, invocation.json)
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

func (app application) approveUpgrade(inv invocation, stdout, stderr io.Writer, current, selected string, material bool) (bool, error) {
	outputFile, _ := stdout.(*os.File)
	diagnostic, _ := stderr.(*os.File)
	interaction := clistyle.DetectInteraction(inv.json, app.stdin, outputFile, diagnostic)
	if interaction.Prompt() != clistyle.Interactive || !material {
		return true, nil
	}
	if _, err := fmt.Fprintf(stdout, "  %s  %s → %s\n", flavor.Binary, current, selected); err != nil {
		return false, err
	}
	if inv.has("yes") {
		return true, nil
	}
	if _, err := io.WriteString(stderr, "  Upgrade? [Y/n] "); err != nil {
		return false, err
	}
	answer, err := bufio.NewReaderSize(app.stdin, 256).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(string(answer))) {
	case "", "y", "yes":
		return true, nil
	default:
		_, err := io.WriteString(stdout, "  No components were changed.\n")
		return false, err
	}
}

func observeUpgradeCompaction(ctx context.Context, running, active string) *upgradeCompactionReport {
	if ctx.Err() != nil {
		return failedUpgradeCompaction("the new executable did not complete")
	}
	root, failure := adapterRoot()
	if failure != nil {
		return failedUpgradeCompaction(failure.Message)
	}
	return runUpgradeCompaction(ctx, process.Runner{}, root, running, active)
}

// The activated executable owns the worker, matching native_upgrade_command's
// bounded advisory step. A different trial executable has no proved trial gate.
func runUpgradeCompaction(ctx context.Context, runner ports.Process, root home.Root, running, active string) *upgradeCompactionReport {
	if root.TrialNative && active != running {
		return failedUpgradeCompaction("the activated executable has no verified trial backup protection")
	}
	out, err := runner.Run(ctx, ports.ProcessSpec{
		Path: active, Args: []string{"__native-compact-database", "--json"},
		Env: home.CompanionEnv(os.Environ(), root), Timeout: 60 * time.Second, MaxOut: 16 << 10,
	})
	if err != nil || out.Truncated || out.ExitCode != 0 && out.ExitCode != 1 {
		return failedUpgradeCompaction("the new executable did not complete")
	}
	if len(out.Stderr) != 0 || !utf8.Valid(out.Stdout) || !json.Valid(out.Stdout) {
		return failedUpgradeCompaction("the new executable returned an invalid report")
	}
	if out.ExitCode == 1 {
		var failure struct {
			Error struct{ Message *string }
		}
		_ = json.Unmarshal(out.Stdout, &failure)
		if failure.Error.Message != nil {
			return failedUpgradeCompaction(*failure.Error.Message)
		}
		return failedUpgradeCompaction("it failed")
	}
	if report := decodeUpgradeCompaction(out.Stdout); report != nil {
		return report
	}
	return failedUpgradeCompaction("the new executable returned an invalid report")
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
