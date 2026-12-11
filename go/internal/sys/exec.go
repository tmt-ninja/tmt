//go:build darwin || linux

package sys

import (
	"errors"
	"syscall"
)

// Exec replaces the current process with path, using argv (including argv[0])
// and env as supplied. It returns only if replacement fails.
func Exec(path string, argv, env []string) error {
	return syscall.Exec(path, argv, env)
}

// ExecPermissionErrno keeps the raw permission causes distinct from the
// portable permission sentinel, which carries no OS error number.
func ExecPermissionErrno(err error) string {
	switch {
	case errors.Is(err, syscall.EACCES):
		return "EACCES"
	case errors.Is(err, syscall.EPERM):
		return "EPERM"
	default:
		return ""
	}
}
