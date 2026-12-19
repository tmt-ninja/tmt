package remotestore

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// WithDeviceKey serializes login and rotation without opening a local door DB.
// Publication syncs the replacement before dropping the previous private key.
func WithDeviceKey(root string, run func([]byte, func([]byte) error) error) error {
	dir, path, err := openRemoteDirectory(root, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	lock, err := openPrivateFile(dir, "device.lock", os.O_RDWR|os.O_CREATE)
	if err != nil {
		return err
	}
	defer lock.Close()
	if held, err := sys.TryLockExclusive(lock); err != nil || !held {
		return remoteprotocol.NewError("REMOTE_KEY_BUSY", "Device login or rotation is in progress.")
	}
	const leaf = "device.json"
	var current []byte
	file, err := openPrivateFile(dir, leaf, os.O_RDONLY)
	if err == nil {
		defer file.Close()
		current, err = io.ReadAll(io.LimitReader(file, 8193))
		if err != nil || len(current) == 0 || len(current) > 8192 {
			return errFile
		}
		defer clear(current)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return run(current, func(raw []byte) error {
		name := ".device-" + remoteprotocol.NewID()
		f, err := openPrivateFile(dir, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
		_, err = f.Write(raw)
		if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
			err = os.Rename(filepath.Join(path, name), filepath.Join(path, leaf))
		}
		if err != nil {
			return errors.Join(err, sys.UnlinkEntry(dir, name, false))
		}
		return dir.Sync()
	})
}
