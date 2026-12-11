//go:build nativecompat && !trial

package sys

import "golang.org/x/sys/unix"

// RenameNoReplace atomically renames a path without replacing its destination.
func RenameNoReplace(former, current string) error {
	return unix.Renameat2(unix.AT_FDCWD, former, unix.AT_FDCWD, current, unix.RENAME_NOREPLACE)
}
