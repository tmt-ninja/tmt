package digest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ClaimLegacyNotice implements the exclusive claim in native
// runtime/hook_notices.rs. Age-based marker cleanup is a separate slice.
func ClaimLegacyNotice(ctx context.Context, root home.Root, driver core.DriverName, session string) (bool, error) {
	if _, bounded := ctx.Deadline(); !bounded || session == "" || (driver != core.DriverClaude && driver != core.DriverCodex) {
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
	const directory = "hook-notices"
	if err := base.Mkdir(directory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return false, err
	}
	parent, err := base.Open(".")
	if err != nil {
		return false, err
	}
	defer parent.Close()
	dir, err := sys.OpenEntryNoFollow(parent, directory, os.O_RDONLY, 0)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil {
		return false, err
	}
	if !info.IsDir() || !sys.FileOwnedByEffectiveUser(info) || info.Mode().Perm()&0077 != 0 {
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
	return true, nil
}
