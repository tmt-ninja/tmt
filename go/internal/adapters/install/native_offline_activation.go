//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// OfflineCLIInstallation is the native direct installer report.
type OfflineCLIInstallation struct {
	Executable string `json:"executable"`
	Version    string `json:"version"`
	Changed    bool   `json:"changed"`
}

// InstallOfflineCLI validates an explicit local artifact and activates it in
// the current native layout. It does not acquire or execute a release.
func InstallOfflineCLI(ctx context.Context, archive, manifest, prefix, target string,
	channel release.NativeChannel, pin, unpin bool) (OfflineCLIInstallation, error) {
	var report OfflineCLIInstallation
	if err := ctx.Err(); err != nil {
		return report, err
	}
	candidate, err := verifyLocalCLIArchive(manifest, archive, target)
	if err != nil {
		return report, err
	}
	if _, err := planOfflineNativeVersion(nil, candidate.version, channel, pin, unpin); err != nil {
		return report, err
	}
	if err := release.CheckNativeGoExecutable(bytes.NewReader(candidate.files["tmt"])); err != nil {
		return report, err
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	return activateOfflineCLI(ctx, prefix, candidate, channel, pin, unpin)
}

func activateOfflineCLI(ctx context.Context, requested string, candidate localCLIArchive,
	channel release.NativeChannel, pin, unpin bool) (OfflineCLIInstallation, error) {
	var report OfflineCLIInstallation
	prefix, err := openOfflineCLIPrefix(requested)
	if err != nil {
		return report, err
	}
	defer prefix.Close()
	lib, err := openNativeChildDirectory(prefix, "lib", 0700)
	if err != nil {
		return report, err
	}
	defer lib.Close()
	bin, err := openNativeChildDirectory(prefix, "bin", 0700)
	if err != nil {
		return report, err
	}
	defer bin.Close()
	root, err := openNativeChildDirectory(lib, "tmt", 0700)
	if err != nil {
		return report, err
	}
	defer root.Close()
	if _, err := root.Lstat("releases"); errors.Is(err, fs.ErrNotExist) {
		if err := checkEmptyNativeNamespace(root); err != nil {
			return report, err
		}
	}
	releases, err := openNativeChildDirectory(root, "releases", 0700)
	if err != nil {
		return report, err
	}
	defer releases.Close()
	directory, err := root.Open(".")
	if err != nil {
		return report, err
	}
	defer directory.Close()
	lock, err := openNativeInstallLock(directory)
	if err != nil {
		return report, err
	}
	defer lock.Close()
	current, err := readOfflineCLICurrent(root, releases, prefix.Name())
	if err != nil {
		return report, err
	}
	selected := current
	confirmFormer := func() error { return nil }
	var formerDirectory, formerLock *os.File
	formerPath := filepath.Join(lib.Name(), "tmux-team")
	if _, err := lib.Lstat("tmux-team"); err == nil {
		former, err := openNativeChildDirectory(lib, "tmux-team", 0)
		if err != nil {
			return report, err
		}
		defer former.Close()
		formerDirectory, err = former.Open(".")
		if err != nil {
			return report, err
		}
		defer formerDirectory.Close()
		if err := confirmNativeDirectory(formerDirectory, former.Name()); err != nil {
			return report, err
		}
		formerLock, err = openNativeInstallLock(formerDirectory)
		if err != nil {
			return report, err
		}
		defer formerLock.Close()
		observed, err := readRetainedNativeInstallation(former.Name())
		if err != nil {
			return report, err
		}
		if selected == nil {
			if observed == nil {
				return report, errors.New("The former installation has no current release.")
			}
			selected = &observed.receipt
		}
		confirmFormer = func() error {
			if err := confirmNativeDirectory(formerDirectory, former.Name()); err != nil {
				return err
			}
			live, err := readRetainedNativeInstallation(former.Name())
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(observed, live) {
				return errNativeReleaseChanged
			}
			return nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return report, err
	}
	hasFormer := formerLock != nil
	if err := offlineCLICommandLinks(bin, current != nil, hasFormer, false); err != nil {
		return report, err
	}
	var currentState *release.NativeInstalledVersion
	var retention nativeReleaseRetention
	if selected != nil {
		state, err := selected.state()
		if err != nil {
			return report, err
		}
		currentState = &state
	}
	if current != nil {
		retention = nativeReleaseRetention{previous: current.ReleaseID, verify: func(dir *os.File, id string) error {
			receipt, err := readNativeInstallReceipt(dir, prefix.Name(), id)
			if err != nil {
				return err
			}
			if _, err := receipt.state(); err != nil {
				return err
			}
			return verifyNativeInstallPayload(dir, receipt, false)
		}}
	}
	next, err := planOfflineNativeVersion(currentState, candidate.version, channel, pin, unpin)
	if err != nil {
		return report, err
	}
	if selected != nil && (selected.Target != candidate.target || selected.Version == candidate.version &&
		(selected.Archive != candidate.name || selected.ArchiveSHA256 != candidate.digest || !equalNativePayload(*selected, candidate.files))) {
		return report, errors.New("Installed target or equal-version artifact integrity does not match.")
	}
	report = OfflineCLIInstallation{Executable: filepath.Join(bin.Name(), "tmt"), Version: candidate.version}
	finalize := func() error {
		if err := offlineCLICommandLinks(bin, true, hasFormer, false); err != nil {
			return err
		}
		return offlineCLICommandLinks(bin, true, hasFormer, true)
	}
	if current != nil && next == *currentState {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if err := confirmFormer(); err != nil {
			return report, err
		}
		return report, finalize()
	}
	confirm := func() error {
		freshReleases, err := openNativeChildDirectory(root, "releases", 0)
		if err != nil {
			return err
		}
		defer freshReleases.Close()
		observed, err := readOfflineCLICurrent(root, freshReleases, prefix.Name())
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, observed) {
			return errNativeReleaseChanged
		}
		if err := confirmFormer(); err != nil {
			return err
		}
		return offlineCLICommandLinks(bin, current != nil, hasFormer, false)
	}
	result, err := publishNativePayloadWithReceipt(ctx, root, directory, next, candidate.files, candidate.executable,
		func(id string) (nativeInstallReceipt, error) {
			var pinned *string
			if next.PinnedVersion != "" {
				pinned = &next.PinnedVersion
			}
			pinJSON, err := json.Marshal(pinned)
			return nativeInstallReceipt{
				SchemaVersion: 1, ReleaseID: id, Prefix: prefix.Name(), Version: next.Version,
				Channel: next.Channel, PinnedVersion: pinJSON, Archive: candidate.name, Target: candidate.target,
				ArchiveSHA256: candidate.digest, FileSHA256: make(map[string]string), Source: []byte(`"local-archive"`),
			}, err
		}, nil, confirm, finalize, retention)
	report.Changed = result.Changed
	if err == nil && result.Changed && current != nil && hasFormer {
		_ = formerLock.Close()
		id := filepath.Base(filepath.Dir(result.ActiveExecutable))
		_ = retireNativeFormerLayout(root, prefix.Name(), formerPath, id, formerDirectory, retention.verify)
	}
	return report, err
}

func openOfflineCLIPrefix(requested string) (*os.Root, error) {
	if requested == "" {
		return nil, errors.New("Installation prefix must not be empty.")
	}
	absolute, err := filepath.Abs(requested)
	if err != nil {
		return nil, err
	}
	if err := createNativePrefixAncestors(filepath.Dir(absolute)); err != nil {
		return nil, err
	}
	canonicalParent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(canonicalParent)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	if filepath.Dir(absolute) == absolute {
		return os.OpenRoot(absolute)
	}
	return openNativeChildDirectory(parent, filepath.Base(absolute), 0700)
}

func readOfflineCLICurrent(root, releases *os.Root, prefix string) (*nativeInstallReceipt, error) {
	target, err := root.Readlink("current")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id := filepath.Base(target)
	if !core.ValidUUID(id) || target != filepath.Join("releases", id) {
		return nil, errors.New("Native current pointer is not an owned release.")
	}
	active, err := openNativeChildDirectory(releases, id, 0)
	if err != nil {
		return nil, err
	}
	defer active.Close()
	directory, err := active.Open(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	receipt, err := readNativeInstallReceipt(directory, prefix, id)
	if err != nil {
		return nil, err
	}
	if err := verifyNativeInstallPayload(directory, receipt, false); err != nil {
		return nil, err
	}
	return &receipt, nil
}

func offlineCLICommandLinks(bin *os.Root, hasCurrent, hasFormer, repair bool) error {
	target := nativeManagedLinkTarget()
	for _, name := range []string{"tmt", "tmux-team"} {
		link, err := bin.Readlink(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if repair {
				if err := bin.Symlink(target, name); errors.Is(err, fs.ErrExist) {
					if err := checkNativeCommandLink(filepath.Join(bin.Name(), name), target); err != nil {
						return err
					}
				} else if err != nil {
					return err
				}
			}
		case err == nil && hasCurrent && link == target:
		case err == nil && hasFormer && link == nativeFormerLinkTarget():
			if repair {
				if err := retargetNativeMoveLink(bin, name); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("Refusing to replace %s. Remove it using its original package manager or choose another prefix.",
				filepath.Join(bin.Name(), name))
		}
	}
	if repair {
		return syncNativeDirectory(bin, ".")
	}
	return nil
}

// planOfflineNativeVersion is the local stable/alpha branch of native
// plan_candidate_version. Local archives do not carry PR provenance.
func planOfflineNativeVersion(current *release.NativeInstalledVersion, candidate string, channel release.NativeChannel,
	pin, unpin bool) (release.NativeInstalledVersion, error) {
	next := release.NativeInstalledVersion{Version: candidate, Channel: channel}
	if pin && unpin {
		return next, errors.New("Select a valid exact version or unpin, not both.")
	}
	if current != nil {
		if admitExtensionChannel(current.Version, current.Channel) != nil ||
			current.PinnedVersion != "" && current.PinnedVersion != current.Version {
			return next, errors.New("Installed version, channel and pin disagree.")
		}
		next.PinnedVersion = current.PinnedVersion
	}
	if err := admitExtensionChannel(candidate, channel); err != nil {
		return next, err
	}
	switch {
	case pin:
		next.PinnedVersion = candidate
	case unpin:
		next.PinnedVersion = ""
	}
	if next.PinnedVersion != "" && next.PinnedVersion != candidate {
		return next, errors.New("The installation is pinned; explicitly select a version or unpin it.")
	}
	if current != nil {
		version, _ := parseExtensionVersion(candidate)
		installed, _ := parseExtensionVersion(current.Version)
		order := version.compareMinimum(installed)
		switch {
		case order < 0:
			return next, errors.New("Native installation does not permit a version downgrade.")
		case order == 0 && candidate != current.Version:
			return next, errors.New("Build metadata alone cannot select a different installed release.")
		}
	}
	return next, nil
}
