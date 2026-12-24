//go:build darwin || linux

package install

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"

	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type RemoteUpgradeStatus uint8

const (
	RemoteUpgradeUnknown RemoteUpgradeStatus = iota
	RemoteUpgradeRunning
	RemoteUpgradeStopped
	RemoteUpgradeLegacy
)

const (
	remoteStatusTimeout = 2 * time.Second
	// RemoteUpgradeRestartBound is the native post-upgrade restart budget.
	RemoteUpgradeRestartBound = 155 * time.Second
	remoteUpgradeOutput       = 64 << 10

	remoteUpgradeRestartedHint = "Remote upgraded and restarted in the background."
	remoteUpgradeRunningHint   = "Remote was upgraded while its door is running. Finish active pairing and held approvals, then restart: tmt remote stop && tmt remote serve."
	remoteUpgradeLegacyHint    = "Remote was upgraded while a legacy door is running. Finish active pairing and held approvals, then press Ctrl-C in its terminal and start it again with: tmt remote serve. Do not start a second door."
	remoteUpgradeUnknownHint   = "Remote was upgraded, but its door status could not be confirmed. Finish active pairing and held approvals, then restart if running: tmt remote stop && tmt remote serve."
)

// RemoteUpgradeHooks supply the CLI's lazy Core callback root and runner
// for one consented replacement. Fresh and pinned paths never resolve them.
type RemoteUpgradeHooks struct {
	ResolveRoot func() (home.Root, bool)
	Runner      ports.Process
	// Deferred, when set, receives the admitted restart of a replaced Remote
	// that was observed running, instead of running it: a whole upgrade runs
	// it once after its last item, so no other product waits behind it
	// (native post_upgrade.rs DeferredRestart). It returns the restart hint.
	Deferred *func() string
}

func (hooks *RemoteUpgradeHooks) observe(ctx context.Context, product string,
	selected *localExtensionSelection) func(LocalExtensionInstallation) string {
	if hooks == nil || product != "remote" || selected == nil {
		return nil
	}
	root, available := hooks.ResolveRoot()
	before := RemoteUpgradeUnknown
	if available {
		executable, err := captureRemoteUpgradeExecutable(selected.prefix)
		if err == nil && selected.matches(executable.selection) {
			before = observeRemoteUpgradeExecutable(ctx, executable, root, hooks.Runner)
		}
	}
	return func(result LocalExtensionInstallation) string {
		if !isRemoteVersionReplacement(result) {
			return ""
		}
		if hooks.Deferred != nil && before == RemoteUpgradeRunning {
			// The restart still runs when a later item failed or the upgrade
			// was interrupted (complete.rs Run::restart).
			restart := context.WithoutCancel(ctx)
			*hooks.Deferred = func() string {
				return CompleteRemoteUpgrade(restart, selected.prefix, root, hooks.Runner, before, result)
			}
			return ""
		}
		return CompleteRemoteUpgrade(ctx, selected.prefix, root, hooks.Runner, before, result)
	}
}

// ObserveRemoteUpgradeStatus runs the native post-upgrade predecessor probe
// through the exact verified release path captured from the managed product
// slot. The product lock is released before the bounded status command.
func ObserveRemoteUpgradeStatus(ctx context.Context, prefix string, root home.Root, runner ports.Process) RemoteUpgradeStatus {
	if prefix == "" || ctx.Err() != nil {
		return RemoteUpgradeUnknown
	}
	executable, err := captureRemoteUpgradeExecutable(prefix)
	if err != nil {
		return RemoteUpgradeUnknown
	}
	return observeRemoteUpgradeExecutable(ctx, executable, root, runner)
}

func observeRemoteUpgradeExecutable(ctx context.Context, executable remoteUpgradeExecutable, root home.Root, runner ports.Process) RemoteUpgradeStatus {
	environment, err := remoteUpgradeEnvironment(root)
	if err != nil {
		return RemoteUpgradeUnknown
	}
	result, ok := executable.run(ctx, runner, environment, remoteStatusTimeout, "status", "--json")
	if !ok {
		return RemoteUpgradeUnknown
	}
	return decodeRemoteUpgradeStatus(result.ExitCode, result.Stdout)
}

func isRemoteVersionReplacement(installed LocalExtensionInstallation) bool {
	return installed.Changed && installed.previousVersion != "" && installed.Version != installed.previousVersion &&
		filepath.Base(installed.activeExecutable) == "tmt-remote"
}

// CompleteRemoteUpgrade applies native post_upgrade.rs::observe after a
// recorded Remote version change. Its return value is the restart notice, if
// any. Unknown outcomes permit one status probe of the same executable.
func CompleteRemoteUpgrade(ctx context.Context, prefix string, root home.Root, runner ports.Process,
	before RemoteUpgradeStatus, installed LocalExtensionInstallation) string {
	if !isRemoteVersionReplacement(installed) {
		return ""
	}
	switch before {
	case RemoteUpgradeStopped:
		return ""
	case RemoteUpgradeLegacy:
		return remoteUpgradeLegacyHint
	case RemoteUpgradeRunning:
		// Only the running branch can perform a restart.
	default:
		return remoteUpgradeUnknownHint
	}
	if prefix == "" || ctx.Err() != nil {
		return remoteUpgradeUnknownHint
	}
	executable, err := captureRemoteUpgradeExecutable(prefix)
	if err != nil || executable.path != installed.activeExecutable || executable.version != installed.Version ||
		executable.receipt != installed.activeReceipt {
		return remoteUpgradeUnknownHint
	}
	environment, err := remoteUpgradeEnvironment(root)
	if err != nil {
		return remoteUpgradeUnknownHint
	}
	hint := remoteUpgradeUnknownHint
	result, ok := executable.run(ctx, runner, environment, RemoteUpgradeRestartBound, "restart", "--json", "--no-open")
	if ok && result.ExitCode == 0 {
		hint = decodeRemoteUpgradeRestart(result.Stdout)
	}
	if hint == remoteUpgradeUnknownHint {
		_, _ = executable.run(ctx, runner, environment, remoteStatusTimeout, "status", "--json")
	}
	return hint
}

type remoteUpgradeExecutable struct {
	path, version string
	info          os.FileInfo
	receipt       [sha256.Size]byte
	selection     *localExtensionSelection
}

func captureRemoteUpgradeExecutable(prefix string) (remoteUpgradeExecutable, error) {
	const product, binary = "remote", "tmt-remote"
	var executable remoteUpgradeExecutable
	err := withLockedExtensionSlot(prefix, product, binary, os.O_RDONLY, extensionSlotOptions{},
		func(control *os.Root, _ *os.File, selected *localExtensionSelection) error {
			active, err := openSelectedExtensionRelease(control, binary, selected)
			if err != nil {
				return err
			}
			defer active.Close()
			executable.path = filepath.Join(selected.prefix, "lib", binary, "releases", selected.releaseID, binary)
			executable.version = selected.receipt.versionText
			executable.receipt = selected.receipt.fingerprint
			executable.selection = selected
			executable.info, err = os.Lstat(executable.path)
			if err != nil {
				return err
			}
			return verifyNativeFileDigest(active, binary, selected.receipt.fileDigests[binary], nativeInstalledFileLimit, true, false)
		})
	return executable, err
}

func remoteUpgradeEnvironment(root home.Root) ([]string, error) {
	environment, err := extcmd.Environment(root)
	if err != nil {
		return nil, err
	}
	// Native post_upgrade.rs invoke (:193-220) runs the release through
	// "/usr/bin/env -u GH_TOKEN -u GITHUB_TOKEN TMT_EXECUTABLE=<core>" on the
	// caller's own environment. extcmd.Environment already hands the
	// caller's TMT_HOME on unchanged in the merged build (home.ChildEnv), so
	// a caller without one gives the child none; only the tokens go.
	return slices.DeleteFunc(environment, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "GH_TOKEN" || key == "GITHUB_TOKEN"
	}), nil
}

func (executable remoteUpgradeExecutable) run(ctx context.Context, runner ports.Process, env []string,
	timeout time.Duration, args ...string) (ports.Bounded, bool) {
	live, err := os.Lstat(executable.path)
	expected := executable.info
	if err != nil || !os.SameFile(live, expected) || live.Mode() != expected.Mode() ||
		!live.Mode().IsRegular() || live.Size() != expected.Size() || !live.ModTime().Equal(expected.ModTime()) {
		return ports.Bounded{}, false
	}
	resolved, err := filepath.EvalSymlinks(executable.path)
	if err != nil || resolved != executable.path || ctx.Err() != nil {
		return ports.Bounded{}, false
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: executable.path, Args: args, Env: env, Timeout: timeout, MaxOut: remoteUpgradeOutput,
	})
	return result, err == nil && !result.Truncated && utf8.Valid(result.Stdout)
}

// decodeRemoteUpgradeRestart requires the native outcome/reason pair and
// leaves every ambiguous document unconfirmed.
func decodeRemoteUpgradeRestart(body []byte) string {
	var fields map[string]jsontext.Value
	if json.Unmarshal(body, &fields, jsontext.AllowDuplicateNames(true)) != nil {
		return remoteUpgradeUnknownHint
	}
	switch extensionReceiptText(fields["outcome"]) {
	case "restarted":
		if fields["reason"].Kind() == 'n' {
			if origin := extensionReceiptText(fields["networkOrigin"]); remoteprotocol.NetworkOrigin(origin) {
				return remoteUpgradeRestartedHint + " Its network entry is open again at " + origin + "."
			}
			return remoteUpgradeRestartedHint
		}
	case "not-running":
		if fields["reason"].Kind() == 'n' {
			return ""
		}
	case "deferred":
		switch extensionReceiptText(fields["reason"]) {
		case "legacy":
			return remoteUpgradeLegacyHint
		case "busy", "foreground":
			return remoteUpgradeRunningHint
		}
	}
	return remoteUpgradeUnknownHint
}

// decodeRemoteUpgradeStatus follows native_install/post_upgrade.rs::capture
// and remote_status. Only the fields required by the selected case are read.
func decodeRemoteUpgradeStatus(exit int, body []byte) RemoteUpgradeStatus {
	var fields map[string]jsontext.Value
	if json.Unmarshal(body, &fields, jsontext.AllowDuplicateNames(true)) != nil {
		return RemoteUpgradeUnknown
	}
	switch exit {
	case 1:
		var failure struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(fields["error"], &failure, jsontext.AllowDuplicateNames(true)) == nil && failure.Code == "REMOTE_SERVE_OUTDATED" {
			return RemoteUpgradeLegacy
		}
	case 0:
		switch fields["running"].Kind() {
		case 't':
			if fields["origin"].Kind() == '"' && fields["path"].Kind() == '"' {
				return RemoteUpgradeRunning
			}
		case 'f':
			var port uint16
			if fields["lastPort"].Kind() == 'n' || json.Unmarshal(fields["lastPort"], &port) == nil && port != 0 {
				return RemoteUpgradeStopped
			}
		}
	}
	return RemoteUpgradeUnknown
}
