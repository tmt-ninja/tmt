package sys

import (
	"math"
	"math/bits"

	"golang.org/x/sys/unix"
)

// AvailableFilesystemBytes reports the space available to an ordinary writer.
func AvailableFilesystemBytes(path string) (uint64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, err
	}
	high, bytes := bits.Mul64(stat.Bavail, uint64(stat.Bsize))
	if high != 0 {
		return math.MaxUint64, nil
	}
	return bytes, nil
}
