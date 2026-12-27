package colabstore

import (
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DiskRefuses reports a write that failed because the disk is full or read-only.
// Nothing of it was stored.
func DiskRefuses(err error) bool {
	var failure *sqlite.Error
	if errors.As(err, &failure) {
		code := failure.Code() & 0xff
		return code == sqlite3.SQLITE_FULL || code == sqlite3.SQLITE_READONLY
	}
	return sys.DiskRefuses(err)
}
