package serve

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// A share service has all it knows in one folder: the page store with its key,
// the key of whoever shares, and the files. See "Start and data folder" in
// share-service-v1.md.

const (
	pagesKeyName = "pages.key"
	shareKeyName = "share.key"
	filesFolder  = "files"
	// shareSpace names the page store's space: a share service has no other.
	shareSpace = "share-service"
)

var (
	errIsShared  = errors.New("this folder belongs to a Colab share service")
	errNotShared = errors.New("this folder holds a Colab that is not a share service; name another one")
)

// refuseShared keeps Colab out of the folder of a share service.
func refuseShared(root string) error {
	_, err := os.Lstat(filepath.Join(root, "colab", shareKeyName))
	if err == nil {
		return errIsShared
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// refuseSpace keeps a share service out of a Colab's folder, and out of its own
// from a build that kept comments and files in space.db.
func refuseSpace(root string) error {
	_, err := os.Lstat(filepath.Join(root, "colab", "space.db"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(root, "colab", shareKeyName)); errors.Is(err, os.ErrNotExist) {
		return errNotShared
	}
	if err != nil {
		return err
	}
	return fmt.Errorf(`the share service did not start, and nothing in %[1]s was changed: an earlier build made its pages, and this one cannot read them.
To bring them home, run the earlier build with: tmt page share-service '%[1]s'
Then, in the Colab that shared each page: tmt page share stop PAGE
To begin without them, name a new folder: tmt page share-service '%[1]s-new'`, root)
}

// refuseLost keeps a service from a new page store where it had one. The store is
// the first that a service makes, so anything else is there because of it.
func refuseLost(root string) error {
	folder, left := filepath.Join(root, "colab"), ""
	for _, name := range []string{pagesKeyName, shareKeyName} {
		if _, err := os.Lstat(filepath.Join(folder, name)); err == nil {
			left = name
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	files, err := os.ReadDir(filepath.Join(folder, filesFolder))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(files) > 0 {
		left = filesFolder
	}
	if left == "" {
		return nil
	}
	if _, err = os.Lstat(filepath.Join(folder, pagestore.DatabaseName)); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	log := ""
	if _, err = os.Lstat(filepath.Join(folder, pagestore.DatabaseName+"-wal")); err == nil {
		log = fmt.Sprintf(`
colab/%[1]s-wal is there too. It has the last changes of the %[1]s that is missing, and belongs to no other. Before you put an older copy back, move %[1]s-wal and %[1]s-shm away, or the copy loses its pages.`, pagestore.DatabaseName)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fmt.Errorf(`the share service did not start, and nothing in %[1]s was changed: colab/%[2]s with its pages is missing, while colab/%[3]s is still there.
Put %[2]s back, or start from a backup: tmt page share-service BACKUP%[4]s
To begin without those pages, name a new folder: tmt page share-service '%[1]s-new'`, root, pagestore.DatabaseName, left, log)
}

// fileFolder is a folder with one file for each.
type fileFolder string

func (f fileFolder) Put(id string, sealed []byte) error {
	if !colabmodel.ValidObjectID(id) {
		return colabstore.ErrInvalid
	}
	return writePrivate(string(f), id, sealed)
}

func (f fileFolder) Get(id string) ([]byte, error) {
	if !colabmodel.ValidObjectID(id) {
		return nil, colabstore.ErrInvalid
	}
	return readPrivate(string(f), id, colabmodel.AttachmentPayloadBytes)
}

func (f fileFolder) Delete(id string) error {
	if !colabmodel.ValidObjectID(id) {
		return colabstore.ErrInvalid
	}
	if err := os.Remove(filepath.Join(string(f), id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncFolder(string(f))
}

// keepOnly removes what no page has, which a kill leaves behind.
func (f fileFolder) keepOnly(used map[string]bool) error {
	entries, err := os.ReadDir(string(f))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if used[e.Name()] {
			continue
		}
		if err = os.Remove(filepath.Join(string(f), e.Name())); err != nil {
			return err
		}
	}
	return syncFolder(string(f))
}

const unfinished = ".part"

// writePrivate stores a file for this user alone, whole or not at all.
func writePrivate(folder, name string, data []byte) (err error) {
	part := filepath.Join(folder, name+unfinished)
	file, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(part))
		}
	}()
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync() // on a Mac this is fullfsync
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err = os.Rename(part, filepath.Join(folder, name)); err != nil {
		return err
	}
	return syncFolder(folder)
}

func readPrivate(folder, name string, most int) ([]byte, error) {
	path := filepath.Join(folder, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !sys.FileOwnedByEffectiveUser(info) || info.Size() > int64(most) {
		return nil, fmt.Errorf("%s must be a regular file of yours with mode 0600", path)
	}
	return os.ReadFile(path)
}

// shareFolder makes the data folder, or checks that nobody else can read it and
// that it can be written.
func shareFolder(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("the share service cannot make its folder: %w", err)
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 || !sys.FileOwnedByEffectiveUser(info) {
		return "", fmt.Errorf("%s must be a folder of yours that nobody else can open (mode 0700)", dir)
	}
	probe := filepath.Join(dir, ".write"+unfinished)
	if err = errors.Join(os.WriteFile(probe, []byte("x"), 0o600), os.Remove(probe)); err != nil {
		return "", fmt.Errorf("the share service cannot write in %s, so it does not start: %w", dir, err)
	}
	return dir, nil
}

// shareKey reads the key of whoever shares, or makes it at the first start.
func shareKey(folder string) (string, error) {
	raw, err := readPrivate(folder, shareKeyName, 256)
	if errors.Is(err, os.ErrNotExist) {
		var key [32]byte
		rand.Read(key[:])
		text := encode(key[:])
		return text, writePrivate(folder, shareKeyName, []byte(text))
	}
	if err != nil {
		return "", err
	}
	if key, ok := colabmodel.Binary(string(raw), 32); !ok || len(key) != 32 {
		return "", fmt.Errorf("%s does not hold a key", filepath.Join(folder, shareKeyName))
	}
	return string(raw), nil
}

// open takes the folder of a share service, and opens what is in it.
func (h *ShareService) open(ctx context.Context, root string) (err error) {
	if err = refuseSpace(root); err == nil {
		err = refuseLost(root)
	}
	if err != nil {
		return err
	}
	lock, err := colabstore.AcquireServeLock(root)
	if err != nil {
		return err
	}
	h.Server = &Server{lock: lock, owner: &page.Owner{}, peers: map[*peer]bool{}, guests: map[*guestPeer]bool{}, pending: map[string]pendingSave{}, closed: make(chan struct{})}
	defer func() {
		if err != nil {
			err = errors.Join(err, h.Server.release())
		}
	}()
	folder := filepath.Join(root, "colab")
	h.store, _, err = openPages(ctx, root, shareSpace, opening{key: &pagestore.KeyFile{Path: filepath.Join(folder, pagesKeyName)}})
	if err != nil {
		return err
	}
	if err = h.store.AllowAddresses(ctx); err != nil {
		return errors.Join(err, h.store.Close())
	}
	files := filepath.Join(folder, filesFolder)
	h.pages = sharepage.New(h.store, fileFolder(files), h)
	h.owner.Pages = &page.Pages{Local: h.store, Set: h.pages.Pages} // closed with the server
	h.local.ID, _ = h.pages.Attribution(time.Now())["writerId"].(string)
	if err = os.Mkdir(files, 0o700); err == nil {
		err = syncFolder(folder)
	} else if errors.Is(err, os.ErrExist) {
		err = nil
	}
	return err
}

// tidyFiles removes the files that no page has. It touches nothing unless it
// could read every page, nor beside a store that never had one: those files can
// belong to a store that was lost.
func (h *ShareService) tidyFiles(ctx context.Context) error {
	if had, err := h.store.HadPages(ctx); err != nil || !had {
		return err
	}
	used, err := h.pages.Objects(ctx)
	if err != nil {
		return err
	}
	folder, ok := h.pages.Files.(fileFolder)
	if !ok {
		return nil
	}
	return folder.keepOnly(used)
}
