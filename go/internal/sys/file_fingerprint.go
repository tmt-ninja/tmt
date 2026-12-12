//go:build darwin || linux

package sys

import (
	"os"

	"golang.org/x/sys/unix"
)

// FileFingerprint is the POSIX metadata recorded by native executable approval.
type FileFingerprint struct {
	Device     uint64 `json:"device"`
	Inode      uint64 `json:"inode"`
	Size       uint64 `json:"size"`
	ModifiedNS int64  `json:"modifiedNs"`
	ChangedNS  int64  `json:"changedNs"`
	UID        uint32 `json:"uid"`
	Mode       uint32 `json:"mode"`
}

// FingerprintPath observes the current file at path.
func FingerprintPath(path string) (FileFingerprint, error) {
	var info unix.Stat_t
	if err := unix.Stat(path, &info); err != nil {
		return FileFingerprint{}, err
	}
	return fingerprint(info), nil
}

// FingerprintFile observes the descriptor without reopening its path.
func FingerprintFile(file *os.File) (FileFingerprint, error) {
	info, err := statFile(file)
	return fingerprint(info), err
}

// FileAllocation reports hard link count and allocated 512-byte blocks.
func FileAllocation(file *os.File) (links uint64, blocks int64, err error) {
	info, err := statFile(file)
	return uint64(info.Nlink), info.Blocks, err
}

func statFile(file *os.File) (unix.Stat_t, error) {
	conn, err := file.SyscallConn()
	if err != nil {
		return unix.Stat_t{}, err
	}
	var info unix.Stat_t
	var statErr error
	if err := conn.Control(func(fd uintptr) { statErr = unix.Fstat(int(fd), &info) }); err != nil {
		return unix.Stat_t{}, err
	}
	return info, statErr
}

func fingerprint(info unix.Stat_t) FileFingerprint {
	return FileFingerprint{
		Device: uint64(info.Dev), Inode: info.Ino, Size: uint64(info.Size), UID: info.Uid, Mode: uint32(info.Mode),
		ModifiedNS: info.Mtim.Nano(), ChangedNS: info.Ctim.Nano(),
	}
}
