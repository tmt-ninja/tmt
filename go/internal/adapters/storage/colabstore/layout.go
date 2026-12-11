package colabstore

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// colabDirectory implements the native layout admission while the shared Go
// extstate Layout is pending in #7474. Its only admitted subtree is colab.
func colabDirectory(root string, create bool) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("Data root must be absolute.")
	}
	if create {
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", err
		}
	}
	parent, err := filepath.EvalSymlinks(root)
	if !create && errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(parent, "colab")
	if create {
		if err := os.Mkdir(path, 0700); err == nil {
			if err := syncDirectory(parent); err != nil {
				return "", err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(path)
	if !create && errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || !sys.FileOwnedByEffectiveUser(info) {
		return "", errors.New("Colab directory must be an owned 0700 directory, not a symlink.")
	}
	return path, nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
