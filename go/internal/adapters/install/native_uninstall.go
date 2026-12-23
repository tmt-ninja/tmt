package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type NativeUninstallResult struct {
	Removed []string
	Deleted bool
}

func (p NativeUninstallPlan) Apply(ctx context.Context) (NativeUninstallResult, error) {
	result := NativeUninstallResult{Removed: []string{}}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if p.dataInfo != nil {
		if err := p.confirmData(); err != nil {
			return result, err
		}
	}
	for _, step := range p.hooks {
		removed, err := removeHooks(p.root, step)
		result.Removed = append(result.Removed, removed...)
		if err != nil {
			return result, err
		}
	}
	if p.piExtension {
		removed, err := uninstallPiExtension(p.userHome)
		if removed != "" {
			result.Removed = append(result.Removed, removed)
		}
		if err != nil {
			return result, err
		}
	}
	if p.herdrKeys != "" {
		removed, err := removeHerdrKeys(p.herdrKeys)
		if err != nil {
			return result, err
		}
		if removed {
			result.Removed = append(result.Removed, p.herdrKeys)
		}
	}
	if p.skills {
		removal, err := uninstallSkills(p.root, p.userHome)
		result.Removed = append(result.Removed, removal.removed...)
		if err != nil {
			return result, err
		}
	}
	for _, product := range p.extensions {
		if len(product.links) == 0 && !product.root {
			continue
		}
		removed, err := removeExtensionProduct(p.prefix, product)
		result.Removed = append(result.Removed, removed...)
		if err != nil {
			return result, err
		}
	}
	// Native remove_product: the retained former installation is validated
	// before the current one is touched, and reverified under its own lock
	// when its removal runs (remove.rs :156-158, :178).
	if p.former != nil {
		if _, err := readNativeInstallation(filepath.Join(p.former.root, "current", flavor.Binary), nativeRetainedInstallation); err != nil {
			return result, err
		}
	}
	if p.installation != nil {
		if err := p.removeInstallation(ctx, &result); err != nil {
			return result, err
		}
	} else if len(p.launchers) != 0 {
		if err := p.removeLaunchers(&result); err != nil {
			return result, err
		}
	}
	if p.former != nil {
		if err := p.removeFormerInstallation(ctx, &result); err != nil {
			return result, err
		}
	}
	if err := removeSetupRecord(p.root); err != nil {
		return result, err
	}
	if p.dataInfo != nil {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		parent, err := os.OpenRoot(filepath.Dir(p.dataTarget))
		if err != nil {
			return result, err
		}
		defer parent.Close()
		name := filepath.Base(p.dataTarget)
		info, err := parent.Lstat(name)
		if err != nil || !os.SameFile(info, p.dataInfo) {
			return result, errors.New("The data directory changed after planning.")
		}
		// First, because a second run no longer finds a deleted data directory.
		records, err := userstate.Forget(p.root)
		if records != "" {
			result.Removed = append(result.Removed, records)
		}
		if err != nil {
			return result, err
		}
		if err := parent.RemoveAll(name); err != nil {
			return result, err
		}
		result.Removed = append(result.Removed, p.Data)
		result.Deleted = true
		if err := syncNativeDirectory(parent, "."); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (p NativeUninstallPlan) confirmData() error {
	if filepath.Base(p.dataTarget) != flavor.Binary {
		return errors.New("The selected data directory is outside the uninstall scope.")
	}
	info, err := os.Lstat(p.dataTarget)
	if err != nil || !os.SameFile(info, p.dataInfo) {
		return errors.New("The data directory changed after planning.")
	}
	return nil
}

// confirmNativeRemoval re-reads the installation as the plan read it.
// Native's removal inspects no command link (remove.rs remove_product
// :166-182), so a foreign second command beside the installation does not
// stop it: the publication read's link check is not the removal's.
func confirmNativeRemoval(before NativeInstallation) error {
	observed, err := readNativeInstallationForRemoval(before.Executable())
	if err != nil {
		return err
	}
	return confirmNativeReceipt(before, observed)
}

func (p NativeUninstallPlan) removeInstallation(ctx context.Context, result *NativeUninstallResult) error {
	current := *p.installation
	if err := confirmNativeRemoval(current); err != nil {
		return err
	}
	prefix, err := os.OpenRoot(p.prefix)
	if err != nil {
		return err
	}
	defer prefix.Close()
	relative := filepath.Join("lib", flavor.Binary)
	layout, err := prefix.OpenRoot(relative)
	if err != nil {
		return err
	}
	defer layout.Close()
	directory, err := layout.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	lock, err := openNativeInstallLock(directory)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := verifyNativeUninstallInventory(ctx, layout, p.prefix); err != nil {
		return err
	}
	if err := confirmNativeRemoval(current); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := prefix.Lstat(relative)
	opened, openedErr := directory.Stat()
	if err != nil || openedErr != nil || !os.SameFile(info, opened) {
		return errors.New("The managed release directory changed after planning.")
	}
	for _, planned := range p.launchers {
		link := filepath.Join("bin", planned.name)
		entry, err := prefix.Lstat(link)
		target, readErr := prefix.Readlink(link)
		if err != nil || readErr != nil || !os.SameFile(entry, planned.info) || target != planned.target {
			return errors.New("The managed command changed after planning.")
		}
	}
	for _, planned := range p.launchers {
		link := filepath.Join("bin", planned.name)
		if err := prefix.Remove(link); err != nil {
			return err
		}
		result.Removed = append(result.Removed, filepath.Join(p.prefix, link))
	}
	if len(p.launchers) != 0 {
		if err := syncNativeDirectory(prefix, "bin"); err != nil {
			return err
		}
	}
	if err := prefix.RemoveAll(relative); err != nil {
		return err
	}
	result.Removed = append(result.Removed, current.root)
	return syncNativeDirectory(prefix, "lib")
}

// removeLaunchers removes TMT's command links when no current installation
// stands behind them (remove.rs :169-171): each is still the entry and the
// target the plan saw.
func (p NativeUninstallPlan) removeLaunchers(result *NativeUninstallResult) error {
	prefix, err := os.OpenRoot(p.prefix)
	if err != nil {
		return err
	}
	defer prefix.Close()
	for _, planned := range p.launchers {
		link := filepath.Join("bin", planned.name)
		entry, err := prefix.Lstat(link)
		target, readErr := prefix.Readlink(link)
		if err != nil || readErr != nil || !os.SameFile(entry, planned.info) || target != planned.target {
			return errors.New("The managed command changed after planning.")
		}
	}
	for _, planned := range p.launchers {
		link := filepath.Join("bin", planned.name)
		if err := prefix.Remove(link); err != nil {
			return err
		}
		result.Removed = append(result.Removed, filepath.Join(p.prefix, link))
	}
	return syncNativeDirectory(prefix, "bin")
}

// removeFormerInstallation is native former_product_removal with remove
// (remove.rs :22-57): under the former namespace's install lock the
// activation is verified again, then the whole directory goes and lib is
// synced. Its command links are the current product's and are gone already.
func (p NativeUninstallPlan) removeFormerInstallation(ctx context.Context, result *NativeUninstallResult) error {
	former := p.former.root
	directory, lock, err := lockNativeNamespace(former)
	if err != nil {
		return err
	}
	defer directory.Close()
	defer lock.Close()
	verified, err := readNativeInstallation(filepath.Join(former, "current", flavor.Binary), nativeRetainedInstallation)
	if err != nil {
		return err
	}
	if verified.root != former || verified.receipt.ReleaseID != p.former.receipt.ReleaseID {
		return errors.New("The managed release directory changed after planning.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lib, err := os.OpenRoot(filepath.Dir(former))
	if err != nil {
		return err
	}
	defer lib.Close()
	info, err := directory.Stat()
	if err != nil {
		return err
	}
	if !sameNativeStageEntry(lib, filepath.Base(former), info) || confirmNativeDirectory(directory, former) != nil {
		return errNativeReleaseChanged
	}
	if err := lib.RemoveAll(filepath.Base(former)); err != nil {
		return err
	}
	result.Removed = append(result.Removed, former)
	return syncNativeDirectory(lib, ".")
}

func verifyNativeUninstallInventory(ctx context.Context, layout *os.Root, prefix string) error {
	root, err := layout.Open(".")
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := root.Readdirnames(4)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for _, name := range entries {
		if name != "current" && name != "releases" && name != "install.lock" {
			return fmt.Errorf("Native installation inventory includes an unowned entry: %s.", name)
		}
	}
	info, err := layout.Lstat("releases")
	if err != nil || !info.IsDir() {
		return errors.New("Release inventory is not a real directory.")
	}
	releases, err := layout.Open("releases")
	if err != nil {
		return err
	}
	defer releases.Close()
	current, err := releases.Stat()
	if err != nil || !os.SameFile(current, info) {
		return errors.New("Release inventory changed during uninstall.")
	}
	for {
		names, readErr := releases.Readdirnames(32)
		for _, id := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !core.ValidUUID(id) {
				return fmt.Errorf("Unowned release directory: %s.", id)
			}
			directory, err := sys.OpenEntryNoFollow(releases, id, os.O_RDONLY, 0)
			if err != nil {
				return err
			}
			receipt, err := readNativeInstallReceipt(directory, prefix, id)
			if err == nil {
				_, err = receipt.state()
			}
			if err == nil {
				err = verifyNativeInstallInventory(directory, receipt)
			}
			directory.Close()
			if err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
