package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// searchPath is native env::split_paths over PATH: an unset PATH has no
// entry, and an empty one has a single empty entry, the working directory.
func searchPath() []string {
	value, set := invoke.LookupEnv("PATH")
	if !set {
		return nil
	}
	return strings.Split(value, string(os.PathListSeparator))
}

// findExecutable returns the first PATH entry holding an executable regular
// file of that name. An empty entry is the working directory.
func findExecutable(cwd string, path []string, name string) string {
	for _, directory := range path {
		if candidate := filepath.Join(absoluteFrom(cwd, directory), name); invoke.IsExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

// findSpawned is the search native's runner makes when it spawns a bare name:
// it tries <entry>/<name> for every PATH entry and skips what cannot run, so
// an empty entry names the root, not the working directory.
func findSpawned(cwd string, path []string, name string) string {
	for _, directory := range path {
		candidate := string(filepath.Separator) + name
		if directory != "" {
			candidate = filepath.Join(absoluteFrom(cwd, directory), name)
		}
		if invoke.IsExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

func validLauncher(path string) bool {
	return filepath.IsAbs(path) && utf8.ValidString(path) && !strings.ContainsFunc(path, unicode.IsControl)
}

// installLauncher is native drivers/pi/user_extension.rs detect_launcher in
// the merged build: the first executable regular file named tmt on PATH,
// unresolved and unchecked like native (Pi validates what it renders), else
// the running executable. The standalone flavor installs beside a native tmt,
// and the trial runs on the real root before the merge: neither may write
// another build into Pi's extension or Herdr's keys, so there the PATH entry
// also has to be the running executable.
func installLauncher(cwd string, path []string) (string, error) {
	if flavor.NativeCompatible && !flavor.Trial {
		if candidate := findExecutable(cwd, path, flavor.Binary); candidate != "" {
			return candidate, nil
		}
		return os.Executable()
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if !validLauncher(executable) {
		return "", errors.New("Invalid hook launcher path.")
	}
	running, err := os.Stat(executable)
	if err != nil {
		return "", err
	}
	for _, dir := range path {
		candidate := filepath.Join(absoluteFrom(cwd, dir), flavor.Binary)
		if selected, err := os.Stat(candidate); err == nil && selected.Mode().IsRegular() &&
			selected.Mode().Perm()&0111 != 0 && validLauncher(candidate) && os.SameFile(selected, running) {
			return candidate, nil
		}
	}
	return executable, nil
}
