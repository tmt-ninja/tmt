package process

import (
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ReplaceWithExecutable replaces this process and preserves the terminal,
// standard streams and exit status of the invoked executable.
func ReplaceWithExecutable(path string, args, env []string) error {
	if !filepath.IsAbs(path) {
		return ErrChildNotStarted
	}
	return sys.Exec(path, append([]string{path}, args...), env)
}

// NativeFileErrorText displays a Unix I/O error as Rust's std::io::Error does.
func NativeFileErrorText(err error) string { return sys.NativeFileErrorText(err) }
