package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type NativeUninstallEntry struct {
	Path string
	Kind string
}

type NativeUninstallKeep struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// NativeUninstallPlan keeps the discovered release and root evidence for
// rereading at the confirmation boundary.
type NativeUninstallPlan struct {
	Entries    []NativeUninstallEntry
	Kept       []NativeUninstallKeep
	Data       string
	DataExists bool

	prefix       string
	installation *NativeInstallation
	former       *NativeInstallation
	dataInfo     fs.FileInfo
	dataTarget   string
	launchers    []nativeUninstallLauncher
	root         home.Root
	userHome     string
	skills       bool
	piExtension  bool
	herdrKeys    string
	hooks        []hookStep
	extensions   []extensionProductRemoval
}

type nativeUninstallLauncher struct {
	name   string
	info   fs.FileInfo
	target string
}

func PlanNativeUninstall(executable, requestedPrefix, userHome string, root home.Root, purge bool) (NativeUninstallPlan, error) {
	plan := NativeUninstallPlan{Data: root.Dir, Entries: []NativeUninstallEntry{}, Kept: []NativeUninstallKeep{}}
	current, currentErr := readNativeInstallationForRemoval(executable)
	var prefix string
	switch {
	case requestedPrefix != "":
		prefix = requestedPrefix
	case currentErr == nil:
		prefix = current.receipt.Prefix
	default:
		prefix = filepath.Join(userHome, ".local")
	}
	absolute, err := filepath.Abs(prefix)
	if err != nil {
		return plan, err
	}
	if info, err := os.Lstat(absolute); err == nil {
		if !info.IsDir() {
			return plan, errors.New("Installation prefix must be a real directory.")
		}
		absolute, err = filepath.EvalSymlinks(absolute)
		if err != nil {
			return plan, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return plan, err
	}
	plan.prefix = absolute
	plan.root, plan.userHome = root, userHome
	// The isolated flavor refuses every setup and install that writes provider
	// settings, the Pi extension, Herdr keys or shared skills, so it owns
	// nothing there: whatever it would find is the native installation's.
	// Its uninstall plans only its own prefix namespace and data root.
	if flavor.NativeCompatible {
		if err := plan.planSharedIntegrations(root, userHome); err != nil {
			return plan, err
		}
	}

	// Native removes every official extension in the prefix before the CLI.
	if plan.extensions, err = planExtensionProductsUninstall(absolute); err != nil {
		return plan, err
	}
	for _, product := range plan.extensions {
		for _, link := range product.links {
			plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: link, Kind: "command"})
		}
		if product.root {
			plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: product.namespace, Kind: "files"})
		}
		for _, link := range product.kept {
			plan.Kept = append(plan.Kept, NativeUninstallKeep{Path: link, Reason: "it is not TMT's command"})
		}
	}

	namespace := filepath.Join(absolute, "lib", flavor.Binary)
	managed, managedErr := readNativeInstallationForRemoval(filepath.Join(namespace, "current", flavor.Binary))
	if managedErr == nil {
		if managed.receipt.Prefix != absolute {
			return plan, errors.New("The uninstall prefix does not own the selected managed release.")
		}
		plan.installation = &managed
	} else if _, err := os.Lstat(namespace); err == nil {
		return plan, managedErr
	} else if !errors.Is(err, fs.ErrNotExist) {
		return plan, err
	}
	names := []string{flavor.Binary}
	if flavor.NativeCompatible {
		names = append(names, "tmux-team")
	}
	for _, name := range names {
		path := filepath.Join(absolute, "bin", name)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return plan, err
		}
		target, _ := os.Readlink(path)
		// Native remove.rs plan_current_product_removal (:131-137, :169-171):
		// a link is TMT's when it is the managed target or the former one,
		// whether or not the installation behind it is still there.
		owned := plan.installation != nil && target == nativeManagedLinkTarget()
		if flavor.NativeCompatible && !flavor.Trial {
			owned = info.Mode()&fs.ModeSymlink != 0 && (target == nativeManagedLinkTarget() || target == nativeFormerLinkTarget())
		}
		if owned {
			plan.launchers = append(plan.launchers, nativeUninstallLauncher{name: name, info: info, target: target})
			plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: path, Kind: "command"})
		} else {
			plan.Kept = append(plan.Kept, NativeUninstallKeep{Path: path, Reason: "it is not TMT's command"})
		}
	}
	if plan.installation != nil {
		plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: managed.root, Kind: "files"})
	}
	// Then a verified former installation (remove.rs former_product_removal
	// :9-58). One that cannot be verified refuses the uninstall, as native's
	// Layout::existing_former and "Former product has no verified
	// activation."; nothing of it is listed.
	if flavor.NativeCompatible && !flavor.Trial {
		formerRoot := filepath.Join(absolute, "lib", "tmux-team")
		if _, err := os.Lstat(formerRoot); err == nil {
			// Native's own refusals first, in its order and words: the layout
			// (publication.rs existing_identity :96-121, directory :61-76),
			// then the activation (remove.rs :26-27).
			for _, path := range []string{filepath.Join(absolute, "lib"), filepath.Join(absolute, "bin"), formerRoot, filepath.Join(formerRoot, "releases")} {
				info, err := os.Lstat(path)
				if err != nil {
					return plan, errors.New(sys.IOErrorText(err))
				}
				if !info.IsDir() {
					return plan, errors.New("Native installation directory is occupied by another entry.")
				}
			}
			// Native takes the former namespace's install lock in the plan
			// too (remove.rs :24), which creates install.lock when absent.
			directory, lock, err := lockNativeNamespace(formerRoot)
			if err != nil {
				return plan, err
			}
			defer directory.Close()
			defer lock.Close()
			// publication.rs current_directory :190-204.
			pointer, err := os.Readlink(filepath.Join(formerRoot, "current"))
			if errors.Is(err, fs.ErrNotExist) {
				return plan, errors.New("Former product has no verified activation.")
			} else if err != nil {
				return plan, errors.New(sys.IOErrorText(err))
			}
			id, owned := strings.CutPrefix(pointer, "releases/")
			if !owned || !core.ValidUUID(id) {
				return plan, errors.New("Native current pointer is not an owned release.")
			}
			if info, err := os.Lstat(filepath.Join(formerRoot, pointer)); err != nil {
				return plan, errors.New(sys.IOErrorText(err))
			} else if !info.IsDir() {
				return plan, errors.New("Native current release is not a real directory.")
			}
			former, err := readNativeInstallation(filepath.Join(formerRoot, "current", flavor.Binary), nativeRetainedInstallation)
			if err != nil {
				return plan, err
			}
			// The reader resolves links: this comparison is what refuses a
			// tree that belongs to another prefix.
			if former.receipt.Prefix != absolute {
				return plan, errors.New("The uninstall prefix does not own the selected managed release.")
			}
			plan.former = &former
			plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: former.root, Kind: "files"})
		} else if !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
	}
	plan.Kept = append(plan.Kept, plan.backupKeeps()...)

	info, err := os.Lstat(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	plan.DataExists = nativeDataDirectoryExists(root.Dir)
	if !purge {
		return plan, nil
	}
	if !info.IsDir() || filepath.Base(root.Dir) != flavor.Binary {
		return plan, fmt.Errorf("%s is not TMT's data directory; it was not deleted.", root.Dir)
	}
	actualData, err := filepath.EvalSymlinks(root.Dir)
	if err != nil {
		return plan, err
	}
	if plan.installation != nil && (pathContains(actualData, plan.installation.root) || pathContains(plan.installation.root, actualData)) {
		return plan, errors.New("The data directory overlaps the managed release.")
	}
	plan.dataInfo, plan.dataTarget = info, actualData
	plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: root.Dir, Kind: "data"})
	return plan, nil
}

// planSharedIntegrations plans what the merged build owns outside its prefix
// and data root, in native's removal order.
func (p *NativeUninstallPlan) planSharedIntegrations(root home.Root, userHome string) error {
	// Native lists hooks and their mods, the Pi extension, the Herdr keys,
	// then skills, before the prefix's products, in removal order.
	var err error
	if p.hooks, err = planHookRemoval(root, userHome); err != nil {
		return err
	}
	for _, step := range p.hooks {
		switch step.kind {
		case hookStepRemove:
			p.Entries = append(p.Entries, NativeUninstallEntry{Path: step.settings, Kind: "hooks"})
		case hookStepKeep:
			p.Kept = append(p.Kept, NativeUninstallKeep{Path: step.settings, Reason: step.reason})
		}
		if step.mod != nil && step.kind != hookStepKeep {
			p.Entries = append(p.Entries, NativeUninstallEntry{Path: step.mod.target, Kind: "mod"})
		}
	}
	piTarget, piManaged, piForeign, err := planPiExtensionUninstall(userHome)
	if err != nil {
		return err
	}
	if piManaged {
		p.Entries = append(p.Entries, NativeUninstallEntry{Path: piTarget, Kind: "extension"})
	} else if piForeign {
		p.Kept = append(p.Kept, NativeUninstallKeep{Path: piTarget, Reason: "it is not TMT's extension"})
	}
	p.piExtension = piManaged
	if p.herdrKeys, err = managedHerdrConfig(invoke.LookupEnv); err != nil {
		return err
	}
	if p.herdrKeys != "" {
		p.Entries = append(p.Entries, NativeUninstallEntry{Path: p.herdrKeys, Kind: "keys"})
	}
	removal, err := planSkillsUninstall(root, userHome)
	if err != nil {
		return err
	}
	for _, target := range removal.removed {
		p.Entries = append(p.Entries, NativeUninstallEntry{Path: target, Kind: "skill"})
	}
	for _, target := range removal.kept {
		p.Kept = append(p.Kept, NativeUninstallKeep{Path: target, Reason: "it is no longer TMT's link"})
	}
	p.skills = len(removal.removed) != 0 || len(removal.kept) != 0
	return nil
}

// nativeDataDirectoryExists is native's data_exists (uninstall_command.rs
// :222, Path::is_dir): a link to a directory counts, so the note and the
// closing hint about the data are shown for it. Deleting is another matter:
// --purge still refuses anything that is not a real directory.
func nativeDataDirectoryExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func pathContains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

const settingsBackupReason = "backup of your settings before TMT removed its hooks"

func (p NativeUninstallPlan) backupKeeps() []NativeUninstallKeep {
	var keeps []NativeUninstallKeep
	for _, backup := range settingsBackups(p.hooks) {
		keeps = append(keeps, NativeUninstallKeep{Path: backup, Reason: settingsBackupReason})
	}
	return keeps
}

// Empty is native Plan::is_empty: nothing to remove and no recorded hook
// to forget.
func (p NativeUninstallPlan) Empty() bool {
	return len(p.Entries) == 0 && !slices.ContainsFunc(p.hooks, func(step hookStep) bool {
		return step.kind == hookStepForget
	})
}

// KeptNow lists what stays with settings backups as they are on disk now,
// so a call after removal includes the ones it wrote, as native kept().
func (p NativeUninstallPlan) KeptNow() []NativeUninstallKeep {
	kept := slices.DeleteFunc(slices.Clone(p.Kept), func(keep NativeUninstallKeep) bool {
		return keep.Reason == settingsBackupReason
	})
	return append(kept, p.backupKeeps()...)
}
