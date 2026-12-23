//go:build darwin || linux

package install

import (
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// BesideBuiltExecutable reports that path lies in the folder of executable,
// a TMT that no installation manages. A damaged installation is not one, and
// a folder inside the data folder never counts.
func BesideBuiltExecutable(root home.Root, executable, path string) bool {
	if _, err := readNativeInstallation(executable, nativeCompanionReceipt); !errors.Is(err, errNativeUpgradeUnmanaged) {
		return false
	}
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil || !filepath.IsAbs(executable) || filepath.Dir(path) != filepath.Dir(executable) {
		return false
	}
	inside, err := home.Contains(root.Dir, path)
	return err == nil && !inside
}

// OfficialExtension reports that this executable of an official extension
// comes with this TMT: the active release in the same prefix holds exactly
// this file, or it lies beside a TMT that is run from its build folder.
func OfficialExtension(root home.Root, executable, product, path, digest string) bool {
	if !officialExtension(product) {
		return false
	}
	if BesideBuiltExecutable(root, executable, path) {
		return true
	}
	installation, err := readNativeInstallation(executable, nativeCompanionReceipt)
	if err != nil {
		return false
	}
	receipt, err := inspectExtensionReceipt(installation.Prefix(), product)
	return err == nil && digest != "" && receipt.activeExecutable == path && receipt.fileDigests["tmt-"+product] == digest
}
