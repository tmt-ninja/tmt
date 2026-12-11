package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// uninstallExtensionProducts are native Product::ALL without the CLI, in
// its order; native removes them before the CLI itself.
var uninstallExtensionProducts = []string{"ops", "remote", "colab", "digest"}

// extensionProductRemoval is native plan_current_product_removal for one
// official extension in the selected prefix.
type extensionProductRemoval struct {
	binary    string
	namespace string
	links     []string
	kept      []string
	root      bool
}

// planExtensionProductRemoval removes the command link only when it is
// exactly the product's managed target, keeps any other entry at that
// name, and removes the product's namespace only when it is a real
// directory in this exact prefix.
func planExtensionProductRemoval(prefix, product string) (extensionProductRemoval, error) {
	binary := "tmt-" + product
	plan := extensionProductRemoval{binary: binary, namespace: filepath.Join(prefix, "lib", binary)}
	link := filepath.Join(prefix, "bin", binary)
	info, err := os.Lstat(link)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return plan, err
	default:
		target, _ := os.Readlink(link)
		if info.Mode()&fs.ModeSymlink != 0 && target == localExtensionCommandTarget(binary) {
			plan.links = append(plan.links, link)
		} else {
			plan.kept = append(plan.kept, link)
		}
	}
	info, err = os.Lstat(plan.namespace)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return plan, err
	case info.IsDir():
		plan.root = true
	default:
		return plan, fmt.Errorf("%s is not a TMT directory.", plan.namespace)
	}
	return plan, nil
}

// planExtensionProductsUninstall is every official extension's removal in
// native order. Only the merged build owns the shared prefix's extensions.
func planExtensionProductsUninstall(prefix string) ([]extensionProductRemoval, error) {
	if !flavor.NativeCompatible {
		return nil, nil
	}
	var plans []extensionProductRemoval
	for _, product := range uninstallExtensionProducts {
		plan, err := planExtensionProductRemoval(prefix, product)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// removeExtensionProduct is native remove_product for an extension: under
// the product's install lock, its exact command link, then its namespace.
// The plan is rechecked first, so a changed layout removes nothing new.
func removeExtensionProduct(prefix string, planned extensionProductRemoval) ([]string, error) {
	current, err := planExtensionProductRemoval(prefix, planned.binary[len("tmt-"):])
	if err != nil {
		return nil, err
	}
	var removed []string
	if !current.root {
		for _, link := range current.links {
			if err := os.Remove(link); err != nil {
				return removed, err
			}
			removed = append(removed, link)
		}
		return removed, nil
	}
	if info, err := os.Lstat(current.namespace); err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return removed, fmt.Errorf("%s is not a TMT directory.", current.namespace)
	}
	directory, err := os.Open(current.namespace)
	if err != nil {
		return removed, err
	}
	defer directory.Close()
	lock, err := lockNativeInstallation(directory, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return removed, err
	}
	defer lock.Close()
	for _, link := range current.links {
		if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, link)
	}
	if err := os.RemoveAll(current.namespace); err != nil {
		return removed, err
	}
	return append(removed, current.namespace), nil
}
