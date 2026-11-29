//go:build darwin || linux

package process

import (
	"os"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const detachedLogRetention = 14 * 24 * time.Hour
const detachedLogPruneLimit = 64

// EnterDetachedSession is the worker's child-only entry before opening state.
func EnterDetachedSession() error { return sys.NewDetachedSession() }

// PruneDetachedLogs best-effort removes at most 64 generated logs older than
// 14 days. All reads and removals stay in the same selected directory.
func PruneDetachedLogs(root *os.Root, directory string, isLogName func(string) bool) {
	if root == nil || isLogName == nil {
		return
	}
	info, err := root.Lstat(directory)
	if err != nil || !info.IsDir() {
		return
	}
	exact, err := root.OpenRoot(directory)
	if err != nil {
		return
	}
	defer exact.Close()
	current, err := exact.Stat(".")
	if err != nil || !os.SameFile(current, info) {
		return
	}
	listing, err := exact.Open(".")
	if err != nil {
		return
	}
	defer listing.Close()

	cutoff := time.Now().Add(-detachedLogRetention)
	removed := 0
	for {
		entries, readErr := listing.ReadDir(detachedLogPruneLimit)
		for _, entry := range entries {
			name := entry.Name()
			if !utf8.ValidString(name) || !isLogName(name) {
				continue
			}
			info, err := exact.Lstat(name)
			if err == nil && info.Mode().IsRegular() && sys.FileOwnedByEffectiveUser(info) &&
				info.ModTime().Before(cutoff) && exact.Remove(name) == nil {
				removed++
				if removed == detachedLogPruneLimit {
					return
				}
			}
		}
		if readErr != nil {
			return
		}
	}
}
