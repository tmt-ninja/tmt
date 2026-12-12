//go:build linux

package sys

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// DataLimitSupported reports that LimitData is enforced on this platform.
const DataLimitSupported = true

// LimitData lowers both RLIMIT_DATA bounds to bytes for this process.
// Call it only in the worker that owns the limit.
func LimitData(bytes uint64) error {
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_DATA, &limit); err != nil {
		return fmt.Errorf("read RLIMIT_DATA: %w", err)
	}
	if bytes > limit.Cur || bytes > limit.Max {
		return fmt.Errorf("requested RLIMIT_DATA %d exceeds inherited bounds %d/%d", bytes, limit.Cur, limit.Max)
	}
	want := unix.Rlimit{Cur: bytes, Max: bytes}
	if err := unix.Setrlimit(unix.RLIMIT_DATA, &want); err != nil {
		return fmt.Errorf("set RLIMIT_DATA: %w", err)
	}
	if err := unix.Getrlimit(unix.RLIMIT_DATA, &limit); err != nil {
		return fmt.Errorf("verify RLIMIT_DATA: %w", err)
	}
	if limit != want {
		return fmt.Errorf("expected RLIMIT_DATA %d/%d, got %d/%d", want.Cur, want.Max, limit.Cur, limit.Max)
	}
	return nil
}
