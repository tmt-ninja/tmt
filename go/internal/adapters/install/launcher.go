package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func installLauncher(cwd string, path []string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	valid := func(path string) bool {
		return filepath.IsAbs(path) && utf8.ValidString(path) && !strings.ContainsFunc(path, unicode.IsControl)
	}
	if !valid(executable) {
		return "", errors.New("Invalid hook launcher path.")
	}
	running, err := os.Stat(executable)
	if err != nil {
		return "", err
	}
	for _, dir := range path {
		candidate := filepath.Join(absoluteFrom(cwd, dir), flavor.Binary)
		if selected, err := os.Stat(candidate); err == nil && selected.Mode().IsRegular() &&
			selected.Mode().Perm()&0111 != 0 && valid(candidate) && os.SameFile(selected, running) {
			return candidate, nil
		}
	}
	return executable, nil
}
