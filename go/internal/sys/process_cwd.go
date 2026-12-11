//go:build darwin || linux

package sys

import (
	"path/filepath"
	"unicode/utf8"
)

// ProcessCwd reads one process's advisory absolute working directory from
// the kernel. The caller must verify the process incarnation around the read.
func ProcessCwd(pid int) (string, bool) {
	if pid <= 0 || pid > 1<<31-1 {
		return "", false
	}
	return readProcessCwd(pid)
}

func admitProcessCwd(path string) (string, bool) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return "", false
	}
	return path, true
}
