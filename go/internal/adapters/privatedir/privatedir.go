// Package privatedir reads and replaces small files in a folder that belongs
// to the user alone. It follows no link inside that folder.
package privatedir

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ErrNotPrivate is a folder or file that others can use, or that is not plain.
var ErrNotPrivate = errors.New("it is not a private file or folder of yours")

type Dir struct {
	root *os.Root
	file *os.File
}

// Open opens the folder name in parent. With create it makes the last folder.
func Open(parent, name string, create bool) (*Dir, error) {
	base, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	if create {
		if err := base.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := base.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || !private(info) {
		return nil, ErrNotPrivate
	}
	dir, err := base.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	file, err := dir.Open(".")
	if err != nil {
		dir.Close()
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		file.Close()
		dir.Close()
		return nil, errors.Join(ErrNotPrivate, err)
	}
	return &Dir{root: dir, file: file}, nil
}

func private(info fs.FileInfo) bool {
	return sys.FileOwnedByEffectiveUser(info) && info.Mode().Perm()&0077 == 0
}

func (d *Dir) Close() error { return errors.Join(d.file.Close(), d.root.Close()) }

func (d *Dir) Open(name string, flags int) (*os.File, error) {
	file, err := sys.OpenEntryNoFollow(d.file, name, flags, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !private(info) {
		file.Close()
		return nil, errors.Join(ErrNotPrivate, err)
	}
	return file, nil
}

// Replace publishes content under name through a private stage file.
func (d *Dir) Replace(name string, content []byte) error {
	stage := "." + filepath.Base(name) + "-" + rand.Text()
	file, err := d.Open(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer d.root.Remove(stage)
	_, writeErr := file.Write(content)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := d.root.Rename(stage, name); err != nil {
		return err
	}
	return d.file.Sync()
}

func (d *Dir) Lstat(name string) (fs.FileInfo, error) { return d.root.Lstat(name) }

func (d *Dir) Remove(name string) error {
	if err := d.root.Remove(name); err != nil {
		return err
	}
	return d.file.Sync()
}
