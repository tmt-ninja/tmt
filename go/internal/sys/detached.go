//go:build darwin || linux

package sys

import "golang.org/x/sys/unix"

// NewDetachedSession makes the calling child a new session and process group
// leader and detaches it from its inherited controlling terminal.
func NewDetachedSession() error {
	_, err := unix.Setsid()
	return err
}
