package digest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const legacyNoticeDirectory = "hook-notices"
const legacyNoticeRetention = 30 * 24 * time.Hour

// Match native HarnessId::new and the 32 lowercase hexadecimal digest bytes.
var legacyNoticeMarkerName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}-[a-f0-9]{32}$`)

// ClaimLegacyNotice implements the exclusive claim in native runtime/hook_notices.rs.
func ClaimLegacyNotice(ctx context.Context, root home.Root, driver core.DriverName, session string) (bool, error) {
	if _, bounded := ctx.Deadline(); !bounded || session == "" || (driver != core.DriverClaude && driver != core.DriverCodex && driver != core.DriverAgy) {
		return false, errors.New("invalid legacy Digest notice")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return false, err
	}
	defer base.Close()
	if err := base.Mkdir(legacyNoticeDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return false, err
	}
	parent, err := base.Open(".")
	if err != nil {
		return false, err
	}
	defer parent.Close()
	dir, err := sys.OpenEntryNoFollow(parent, legacyNoticeDirectory, os.O_RDONLY, 0)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return false, err
	}
	if !info.IsDir() || !privateLegacyNoticeEntry(info) {
		return false, errors.New("unavailable private hook notice directory")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	hash := sha256.Sum256([]byte(session))
	marker, err := sys.OpenEntryNoFollow(dir, fmt.Sprintf("%s-%x", driver, hash[:16]), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = marker.Close()
	removeOldLegacyNoticeMarkers(ctx, base, dir, time.Now())
	return true, nil
}

func removeOldLegacyNoticeMarkers(ctx context.Context, base *os.Root, dir *os.File, now time.Time) {
	if ctx.Err() != nil {
		return
	}
	// Use an anchored Lstat and unlink only in the directory opened without
	// following its final component. A substituted directory fails this fence.
	root, err := base.OpenRoot(legacyNoticeDirectory)
	if err != nil {
		return
	}
	defer root.Close()
	opened, err := dir.Stat()
	if err != nil {
		return
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(opened, info) || !privateLegacyNoticeEntry(info) {
		return
	}
	entry, err := base.Lstat(legacyNoticeDirectory)
	if err != nil || !os.SameFile(info, entry) {
		return
	}
	for ctx.Err() == nil {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			if legacyNoticeMarkerName.MatchString(entry.Name()) {
				removeOldLegacyNoticeMarker(ctx, root, dir, entry.Name(), now)
			}
		}
		if err != nil || len(entries) == 0 {
			return
		}
	}
}

func removeOldLegacyNoticeMarker(ctx context.Context, root *os.Root, dir *os.File, name string, now time.Time) {
	before, err := root.Lstat(name)
	if err != nil || !expiredLegacyNotice(before, now) {
		return
	}
	current, err := root.Lstat(name)
	deadline, bounded := ctx.Deadline()
	if err != nil || !os.SameFile(before, current) || !expiredLegacyNotice(current, now) ||
		ctx.Err() != nil || !bounded || !time.Now().Before(deadline) {
		return
	}
	_ = sys.UnlinkEntry(dir, name, false)
}

func expiredLegacyNotice(info fs.FileInfo, now time.Time) bool {
	return info.Mode().IsRegular() && privateLegacyNoticeEntry(info) && info.Size() == 0 &&
		now.Sub(info.ModTime()) > legacyNoticeRetention
}

func privateLegacyNoticeEntry(info fs.FileInfo) bool {
	return sys.FileOwnedByEffectiveUser(info) && info.Mode().Perm()&0077 == 0
}
