package workspace

import (
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrRestoreRunning says that another restore of this data directory has not
// ended. Two at once would both complete the same session.
var ErrRestoreRunning = errors.New("Another restore is still running")

// LockRestore keeps a second restore out until release is called or this
// process ends.
func LockRestore(root home.Root) (release func(), err error) {
	directory, err := openWorkspaceDirectory(root)
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	file, err := sys.OpenEntryNoFollow(directory, "restore.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	locked, err := sys.TryLockExclusive(file)
	if err == nil && !locked {
		err = ErrRestoreRunning
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	done := openStartRefusals(root)
	return func() { done(); _ = file.Close() }, nil
}
