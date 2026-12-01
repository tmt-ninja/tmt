//go:build darwin || linux

package install

import (
	"context"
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
)

type RemoteUpgradeStatus uint8

const (
	RemoteUpgradeUnknown RemoteUpgradeStatus = iota
	RemoteUpgradeRunning
	RemoteUpgradeStopped
	RemoteUpgradeLegacy
)

// ObserveRemoteUpgradeStatus runs the native post-upgrade predecessor probe
// through the exact verified release path captured from the managed product
// slot. The product lock is released before the bounded status command.
func ObserveRemoteUpgradeStatus(ctx context.Context, prefix string, root home.Root, runner ports.Process) RemoteUpgradeStatus {
	if prefix == "" || ctx.Err() != nil {
		return RemoteUpgradeUnknown
	}
	const product, binary = "remote", "tmt-remote"
	var path string
	var expected os.FileInfo
	err := withLockedExtensionSlot(prefix, product, binary, os.O_RDONLY, extensionSlotOptions{},
		func(control *os.Root, _ *os.File, selected *localExtensionSelection) error {
			active, err := openSelectedExtensionRelease(control, binary, selected)
			if err != nil {
				return err
			}
			defer active.Close()
			path = filepath.Join(selected.prefix, "lib", binary, "releases", selected.releaseID, binary)
			expected, err = os.Lstat(path)
			if err != nil {
				return err
			}
			return verifyNativeFileDigest(active, binary, selected.receipt.fileDigests[binary], nativeInstalledFileLimit, true, false)
		})
	if err != nil {
		return RemoteUpgradeUnknown
	}
	environment, err := extcmd.Environment(root)
	if err != nil {
		return RemoteUpgradeUnknown
	}
	environment = slices.DeleteFunc(environment, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "GH_TOKEN" || key == "GITHUB_TOKEN"
	})
	if live, err := os.Lstat(path); err != nil || !os.SameFile(live, expected) ||
		live.Mode() != expected.Mode() || !live.Mode().IsRegular() || live.Size() != expected.Size() || !live.ModTime().Equal(expected.ModTime()) {
		return RemoteUpgradeUnknown
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return RemoteUpgradeUnknown
	}
	result, err := runner.Run(ctx, ports.ProcessSpec{
		Path: path, Args: []string{"status", "--json"}, Env: environment, Timeout: 2 * time.Second, MaxOut: 64 << 10,
	})
	if err != nil || result.Truncated || !utf8.Valid(result.Stdout) {
		return RemoteUpgradeUnknown
	}
	return decodeRemoteUpgradeStatus(result.ExitCode, result.Stdout)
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
