//go:build darwin || linux

package install

import (
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// DefaultInstallPrefix is native native_install::default_install_prefix
// (online.rs :55-59): the home's .local, the prefix every extension command
// uses without --prefix and the one extensions.uses reads. The home is
// invoke.HomeDir, so an empty HOME is the account's home as it is for
// native, never the working directory.
func DefaultInstallPrefix() (string, error) {
	home, err := invoke.HomeDir()
	if err != nil {
		return "", errors.New("Cannot determine the native installation home directory.")
	}
	return filepath.Abs(filepath.Join(home, ".local"))
}
