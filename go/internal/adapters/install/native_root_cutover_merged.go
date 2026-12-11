//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// PrepareManagedNativeRootCutover moves an admitted former default root as a
// single directory. Only this invocation's successful rename returns moved,
// with the two directories for the caller's report.
func PrepareManagedNativeRootCutover(env home.Env, cwd, userHome, executable string) (former, current string, moved bool, err error) {
	former, current, source, err := home.PlanNativeRootCutover(env, cwd, userHome)
	if err != nil || former == "" {
		return "", "", false, err
	}
	moved, err = moveNativeRoot(former, current, source, func() error {
		_, err := InspectNativeInstallation(executable)
		return err
	}, sys.RenameNoReplace)
	return former, current, moved, err
}

func moveNativeRoot(former, current string, source fs.FileInfo, admit func() error, rename func(string, string) error) (bool, error) {
	if err := admit(); err != nil {
		return false, fmt.Errorf("Refusing to move Core data directory %s to %s from an unmanaged executable: %w. Run the managed release or set TMT_HOME to an isolated directory.", former, current, err)
	}
	failure := func(err error) (bool, error) {
		return false, fmt.Errorf("Cannot move Core data directory %s to %s: %w. Refusing to initialize separate state.", former, current, err)
	}
	if err := os.MkdirAll(filepath.Dir(current), 0755); err != nil {
		return failure(err)
	}
	actual, err := os.Lstat(former)
	if err == nil {
		if !actual.IsDir() || !os.SameFile(source, actual) {
			return failure(errors.New("former directory changed before the move"))
		}
		err = rename(former, current)
		if err == nil {
			return true, nil
		}
	}
	if errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist) {
		if _, formerErr := os.Lstat(former); errors.Is(formerErr, fs.ErrNotExist) {
			if target, currentErr := os.Lstat(current); currentErr == nil && target.IsDir() {
				return false, nil
			}
		}
	}
	return failure(err)
}
