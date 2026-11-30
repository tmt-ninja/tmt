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
	size := stat.Frsize
	if size == 0 {
		size = stat.Bsize
	}
	high, bytes := bits.Mul64(uint64(stat.Bavail), uint64(size))
	if high != 0 {
		return math.MaxUint64, nil
	}
	return bytes, nil
}
