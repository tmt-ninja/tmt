package userstate

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/privatedir"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	runFolders = "runs"
	recordTurn = 5 * time.Second
)

// RunFolder makes an empty private folder for one run, after it removed what
// ended runs left. done removes the folder.
//
// A run holds the lock of its folder while it lasts, so a folder that can be
// locked has no living run. One process at a time looks and makes.
func RunFolder(ctx context.Context, root home.Root) (path string, done func(), err error) {
	at, err := locate(root)
	if err != nil {
		return "", nil, err
	}
	own, err := at.create()
	if err != nil {
		return "", nil, err
	}
	defer own.Close()
	parent := filepath.Join(at.parent, at.name)
	checked, err := privatedir.Open(parent, runFolders, true)
	if err != nil {
		return "", nil, err
	}
	defer checked.Close()
	ctx, cancel := context.WithTimeout(ctx, recordTurn)
	defer cancel()
	release, err := process.WaitTurn(ctx, filepath.Join(parent, runFolders+".lock"), 10*time.Millisecond)
	if err != nil {
		return "", nil, err
	}
	defer release()
	runs, err := os.OpenRoot(filepath.Join(parent, runFolders))
	if err != nil {
		return "", nil, err
	}
	entries, err := fs.ReadDir(runs.FS(), ".")
	if err != nil {
		return "", nil, errors.Join(err, runs.Close())
	}
	for _, entry := range entries {
		if lock, err := lockFolder(runs, entry.Name()); err == nil {
			_ = runs.RemoveAll(entry.Name())
			lock.Close()
		}
	}
	name := rand.Text()
	if err := runs.Mkdir(name, 0700); err != nil {
		return "", nil, errors.Join(err, runs.Close())
	}
	lock, err := lockFolder(runs, name)
	if err != nil {
		return "", nil, errors.Join(err, runs.Close())
	}
	return filepath.Join(parent, runFolders, name), func() {
		_ = runs.RemoveAll(name)
		lock.Close()
		runs.Close()
	}, nil
}

func lockFolder(runs *os.Root, name string) (*os.File, error) {
	info, err := runs.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("it is not a folder")
	}
	folder, err := runs.Open(name)
	if err != nil {
		return nil, err
	}
	locked, err := sys.TryLockExclusive(folder)
	if err == nil && !locked {
		err = errors.New("another run uses the folder")
	}
	if err != nil {
		return nil, errors.Join(err, folder.Close())
	}
	return folder, nil
}
