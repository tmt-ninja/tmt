//go:build !nativecompat || trial

package remotestore

import "os"

// The exclusive rename primitive is only built for native installations.
// Publish the synced inode without replacing a racing destination.
func publishObjectFile(part, path string) error {
	if err := os.Link(part, path); err != nil {
		return err
	}
	return os.Remove(part)
}
