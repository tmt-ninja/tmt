package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func publishNativeMove(ctx context.Context, former NativeInstallation, next release.NativeInstalledVersion,
	evidence release.NativeReleaseEvidence, files map[string][]byte, observe func(release.NativeProgress)) (NativeActivation, error) {
	confirm := func() error {
		observed, err := InspectNativeInstallation(former.Executable())
		if err != nil {
			return err
		}
		if err := checkNativeInspectionLinks(former.receipt.Prefix, false); err != nil {
			return err
		}
		return confirmNativeReceipt(former, observed)
	}
	if err := confirm(); err != nil {
		return NativeActivation{}, err
	}
	if err := ctx.Err(); err != nil {
		return NativeActivation{}, err
	}
	root, err := prepareNativeMoveRoot(former)
	if err != nil {
		return NativeActivation{}, err
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return NativeActivation{}, err
	}
	defer directory.Close()
	// Native acquires new installation, then former installation. This move
	// does not enter the skill namespace.
	if err := confirmNativeDirectory(directory, former.activationRoot()); err != nil {
		return NativeActivation{}, err
	}
	currentLock, err := openNativeInstallLock(directory)
	if err != nil {
		return NativeActivation{}, err
	}
	defer currentLock.Close()
	oldDirectory, formerLock, err := lockNativeNamespace(former.root)
	if err != nil {
		return NativeActivation{}, err
	}
	defer oldDirectory.Close()
	defer formerLock.Close()

	confirmLocked := func() error {
		if err := confirmNativeDirectory(oldDirectory, former.root); err != nil {
			return err
		}
		return confirm()
	}
	if err := confirmLocked(); err != nil {
		return NativeActivation{}, err
	}
	return publishNativePayload(ctx, root, directory, former, next, evidence, files, observe,
		confirmLocked, func() error { return finalizeNativeMove(former.receipt.Prefix) }, nativeReleaseRetention{})
}

// repairNativeMoveLinks is the unchanged protocol 3 publication arm. The
// current pointer already names an intact release. Keep both install locks
// through link finalization, without staging or touching skills.
func repairNativeMoveLinks(ctx context.Context, current NativeInstallation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	directory, lock, err := lockNativeNamespace(current.root)
	if err != nil {
		return err
	}
	defer directory.Close()
	defer lock.Close()

	formerRoot := filepath.Join(current.receipt.Prefix, "lib", "tmux-team")
	if _, err := os.Lstat(formerRoot); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return err
		}
		if err := requireNativeDirectories(formerRoot, filepath.Join(formerRoot, "releases")); err != nil {
			return err
		}
		formerDirectory, formerLock, err := lockNativeNamespace(formerRoot)
		if err != nil {
			return err
		}
		defer formerDirectory.Close()
		defer formerLock.Close()
		if _, err := readRetainedNativeInstallation(formerRoot); err != nil {
			return err
		}
		if err := confirmNativeDirectory(formerDirectory, formerRoot); err != nil {
			return err
		}
	}

	observed, err := InspectNativeInstallation(current.Executable())
	if err != nil {
		return err
	}
	if err := confirmNativeReceipt(current, observed); err != nil {
		return err
	}
	if err := confirmNativeDirectory(directory, current.root); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return finalizeNativeMove(current.receipt.Prefix)
}

// The native current publisher locks any former layout during activation,
// then drops and reacquires its lock before best-effort retirement.
func lockRetainedNativeLayout(prefix, former string) (*os.File, *os.File, error) {
	if !flavor.NativeCompatible || flavor.Trial {
		return nil, nil, nil
	}
	if _, err := os.Lstat(former); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	if err := requireNativeDirectories(prefix, filepath.Join(prefix, "lib"), filepath.Join(prefix, "bin"),
		former, filepath.Join(former, "releases")); err != nil {
		return nil, nil, err
	}
	directory, lock, err := lockNativeNamespace(former)
	if err != nil {
		return nil, nil, err
	}
	if _, err := readRetainedNativeInstallation(former); err != nil {
		lock.Close()
		directory.Close()
		return nil, nil, err
	}
	return directory, lock, nil
}

func retireNativeFormerLayout(root *os.Root, prefix, former, active string, observed *os.File,
	verify func(*os.File, string) error) error {
	if err := checkNativeActiveRelease(root, active, verify); err != nil {
		return err
	}
	libPath := filepath.Join(prefix, "lib")
	if err := requireNativeDirectories(prefix, libPath, filepath.Join(prefix, "bin"), former, filepath.Join(former, "releases")); err != nil {
		return err
	}
	directory, lock, err := lockNativeNamespace(former)
	if err != nil {
		return err
	}
	defer directory.Close()
	defer lock.Close()
	if err := confirmNativeDirectory(observed, former); err != nil {
		return err
	}
	lib, err := os.OpenRoot(libPath)
	if err != nil {
		return err
	}
	defer lib.Close()
	retained, err := openNativeChildDirectory(lib, "tmux-team", 0)
	if err != nil {
		return err
	}
	defer retained.Close()
	if err := checkEmptyNativeNamespace(retained); err != nil {
		return err
	}
	settings, err := nativeFormerSettings()
	if err != nil {
		return err
	}
	audit, err := auditNativeFormerReferences(prefix, former, settings)
	if err != nil {
		return err
	}
	if blockers := audit.blockers(); len(blockers) != 0 {
		return fmt.Errorf("%s still points into the former installation.", strings.Join(blockers, " and "))
	}
	info, err := directory.Stat()
	if err != nil {
		return err
	}
	if !sameNativeStageEntry(lib, "tmux-team", info) || confirmNativeDirectory(directory, former) != nil {
		return errNativeReleaseChanged
	}
	if err := lib.RemoveAll("tmux-team"); err != nil {
		return err
	}
	return syncNativeDirectory(lib, ".")
}

func lockNativeNamespace(path string) (*os.File, *os.File, error) {
	directory, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, nil, err
	}
	if err := confirmNativeDirectory(directory, path); err != nil {
		directory.Close()
		return nil, nil, err
	}
	lock, err := openNativeInstallLock(directory)
	if err != nil {
		directory.Close()
		return nil, nil, err
	}
	return directory, lock, nil
}

func confirmNativeDirectory(directory *os.File, path string) error {
	pinned, err := directory.Stat()
	if err != nil {
		return err
	}
	selected, err := os.Lstat(path)
	if err != nil || !selected.IsDir() || !os.SameFile(pinned, selected) {
		return errNativeReleaseChanged
	}
	return nil
}

func prepareNativeMoveRoot(former NativeInstallation) (*os.Root, error) {
	lib, err := os.OpenRoot(filepath.Dir(former.activationRoot()))
	if err != nil {
		return nil, err
	}
	defer lib.Close()
	if err := lib.Mkdir(flavor.Binary, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := requireNativeDirectories(former.activationRoot()); err != nil {
		return nil, err
	}
	root, err := lib.OpenRoot(flavor.Binary)
	if err != nil {
		return nil, err
	}
	err = func() error {
		directory, err := root.Open(".")
		if err != nil {
			return err
		}
		defer directory.Close()
		if err := confirmNativeDirectory(directory, former.activationRoot()); err != nil {
			return err
		}
		info, err := root.Lstat("releases")
		if errors.Is(err, fs.ErrNotExist) {
			if err := checkEmptyNativeNamespace(root); err != nil {
				return err
			}
			if err := root.Mkdir("releases", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
			if err := syncNativeDirectory(root, "."); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() {
			return errNativeUpgradeUnmanaged
		}
		return syncNativeDirectory(lib, ".")
	}()
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func checkEmptyNativeNamespace(root *os.Root) error {
	directory, err := root.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	for {
		names, err := directory.Readdirnames(64)
		for _, name := range names {
			switch {
			case name == "install.lock", name == "current", name == "releases", utf8.ValidString(name) && strings.HasPrefix(name, ".current-"):
			default:
				return errors.New("Native installation directory holds files that TMT did not write; refusing to use it.")
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func finalizeNativeMove(prefix string) error {
	if err := checkNativeInspectionLinks(prefix, true); err != nil {
		return err
	}
	bin, err := os.OpenRoot(filepath.Join(prefix, "bin"))
	if err != nil {
		return err
	}
	defer bin.Close()
	directory, err := bin.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := confirmNativeDirectory(directory, filepath.Join(prefix, "bin")); err != nil {
		return err
	}
	for _, name := range []string{flavor.Binary, "tmux-team"} {
		if err := retargetNativeMoveLink(bin, name); err != nil {
			return err
		}
	}
	return directory.Sync()
}

func retargetNativeMoveLink(bin *os.Root, name string) error {
	target, err := bin.Readlink(name)
	if errors.Is(err, fs.ErrNotExist) {
		return bin.Symlink(nativeManagedLinkTarget(), name)
	}
	if err != nil || target != nativeFormerLinkTarget() && target != nativeManagedLinkTarget() {
		return errNativeReleaseChanged
	}
	if target == nativeManagedLinkTarget() {
		return nil
	}
	temporary := "." + name + "." + installUUID()
	if err := bin.Symlink(nativeManagedLinkTarget(), temporary); err != nil {
		return err
	}
	defer bin.Remove(temporary)
	if observed, err := bin.Readlink(name); err != nil || observed != target {
		return errNativeReleaseChanged
	}
	return bin.Rename(temporary, name)
}
