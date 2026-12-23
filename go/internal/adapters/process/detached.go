//go:build darwin || linux

package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const detachedLogRetention = 14 * 24 * time.Hour
const detachedLogPruneLimit = 64

// EnterDetachedSession is the worker's child-only entry before opening state.
// A worker spawned by StartInNewSession is already detached.
func EnterDetachedSession() error {
	if sys.LeadsSession() {
		return nil
	}
	return sys.NewDetachedSession()
}

// DetachedStartupErrorKind returns the native worker log's error-kind token.
func DetachedStartupErrorKind(err error) string { return sys.IOErrorKind(err) }

// PruneDetachedLogs mirrors tmt-adapters process/detached.rs::prune_failed_logs.
// The caller supplies the native worker's generated-name rule. It removes
// at most 64 regular owned logs strictly older than 14 days, visiting them
// in directory order inside the exact root and never following log links.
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
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return
			}
			if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) || !info.ModTime().Before(cutoff) {
				continue
			}
			err = exact.Remove(name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return
			}
			removed++
			if removed == detachedLogPruneLimit {
				return
			}
		}
		if readErr != nil {
			return
		}
	}
}

// StartDetached starts one absolute executable with null streams and its own
// process group. The command owns its lifetime after successful startup.
func StartDetached(path string, args, env []string) error {
	return startDetached(path, "", args, env, sys.OwnProcessGroup)
}

// StartResident is StartDetached in a new session and in the root folder: the
// command outlives its caller's terminal and holds no folder of the caller.
func StartResident(path string, args, env []string) error {
	return startDetached(path, "/", args, env, sys.StartInNewSession)
}

func startDetached(path, dir string, args, env []string, separate func(*exec.Cmd)) error {
	if !filepath.IsAbs(path) {
		return ErrChildNotStarted
	}
	cmd := exec.Command(path, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{}, env...)
	separate(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// StartInNewSession spawns a worker already detached from the caller's group.
func StartInNewSession(cmd *exec.Cmd) { sys.StartInNewSession(cmd) }

// SurviveClosedOutput lets a worker go on after its caller stopped reading.
func SurviveClosedOutput() { sys.SurviveClosedOutput() }
