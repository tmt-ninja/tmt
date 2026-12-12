package objects

import (
	"encoding/hex"
	"errors"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func name(id ID) string { return hex.EncodeToString(id[:]) }

// Resolve only the extension root via Layout. Each subsequent open,
// creation, link and unlink is relative to its admitted parent descriptor.
func (o operation) directory(create bool, path ...string) (*os.File, error) {
	layout := extstate.ExistingLayout
	if create {
		layout = extstate.OpenLayout
	}
	l, err := layout(o.root, o.ext, nil)
	if err != nil || l == nil {
		return nil, err
	}
	dir, err := sys.OpenReadOnlyNoFollow(l.Directory)
	if err != nil {
		return nil, err
	}
	for _, part := range append([]string{"objects"}, path...) {
		next, err := child(dir, part, create)
		dir.Close()
		if err != nil || next == nil {
			return nil, err
		}
		dir = next
	}
	if err := private(dir, 040700); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func private(f *os.File, mode uint32) error {
	info, err := sys.FingerprintFile(f)
	if err != nil {
		return err
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&0170777 != mode {
		return ErrUnavailable
	}
	return nil
}

func child(dir *os.File, part string, create bool) (*os.File, error) {
	if err := private(dir, 040700); err != nil {
		return nil, err
	}
	next, err := sys.OpenEntryNoFollow(dir, part, os.O_RDONLY, 0)
	if !errors.Is(err, os.ErrNotExist) {
		return next, err
	}
	if !create {
		return nil, nil
	}
	if err := sys.MakeDirectoryEntry(dir, part, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := dir.Sync(); err != nil {
		return nil, err
	}
	return sys.OpenEntryNoFollow(dir, part, os.O_RDONLY, 0)
}

func payload(dir *os.File, id ID, create bool, maxLinks uint64) (*os.File, error) {
	if dir == nil {
		return nil, nil
	}
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := sys.OpenEntryNoFollow(dir, name(id), flags, 0600)
	if create && errors.Is(err, os.ErrExist) {
		return payload(dir, id, false, maxLinks)
	}
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := private(f, 0100600); err != nil {
		f.Close()
		return nil, err
	}
	links, _, err := sys.FileAllocation(f)
	if err != nil || links == 0 || links > maxLinks {
		f.Close()
		return nil, errors.Join(ErrUnavailable, err)
	}
	if create {
		if err := dir.Sync(); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

func (o operation) staging(id ID, create bool) (*os.File, error) {
	dir, err := o.directory(create, "staging")
	if err != nil || dir == nil {
		return nil, err
	}
	defer dir.Close()
	return payload(dir, id, create, 1)
}

func unlink(dir *os.File, id ID, directory bool) error {
	if dir == nil {
		return nil
	}
	if err := sys.UnlinkEntry(dir, name(id), directory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return dir.Sync()
}

func (o operation) unstage(id ID) error {
	dir, err := o.directory(false, "staging")
	if err != nil || dir == nil {
		return err
	}
	defer dir.Close()
	return unlink(dir, id, false)
}
