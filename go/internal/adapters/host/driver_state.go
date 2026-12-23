package host

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// DriverStateDir is where a driver that asked for a state directory keeps its
// own files.
func DriverStateDir(root home.Root, name string) string {
	return filepath.Join(root.Dir, "driver-state", name)
}

// admitDriverState returns the directory only while it is private to this
// user, "" when it does not exist yet, and creates it before a publish.
func admitDriverState(root home.Root, name string, create bool) (string, error) {
	dir := DriverStateDir(root, name)
	for _, path := range []string{filepath.Dir(dir), dir} {
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
				return "", fmt.Errorf("create the driver state directory: %w", err)
			}
		}
		seen, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("check the driver state directory: %w", err)
		}
		if !seen.IsDir() || !sys.FileOwnedByEffectiveUser(seen) || seen.Mode().Perm()&077 != 0 {
			return "", fmt.Errorf("the driver state directory %s is not a private directory of yours", path)
		}
	}
	return dir, nil
}
