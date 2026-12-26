package serve

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// A share service has all it knows in one folder: its space, both keys, the key
// of whoever shares, and the files. See "Start and data folder" in
// share-service-v1.md.

const (
	pagesKeyName = "pages.key"
	shareKeyName = "share.key"
	filesFolder  = "files"
)

// FileStore keeps the sealed bytes of files. What Put stored is on the disk when
// it returns. Deleting what is not there is no error.
type FileStore interface {
	Put(id string, sealed []byte) error
	Get(id string) ([]byte, error)
	Delete(id string) error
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

// startShare opens the page store of a share service. Its key lies beside it.
func (s *Server) startShare(ctx context.Context, root string) error {
	folder := filepath.Join(root, "colab")
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(folder, pagestore.DatabaseName)); len(catalog.Pages) > 0 && err != nil {
		return fmt.Errorf("the addresses of the shared pages are missing, so the share service does not start: %w", err)
	}
	unwritten, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return err
	}
	store, _, err := openPages(ctx, root, s.Space(), opening{key: &pagestore.KeyFile{Path: filepath.Join(folder, pagesKeyName)}})
	if err != nil {
		return err
	}
	if err = store.AllowAddresses(ctx); err != nil {
		return errors.Join(err, store.Close())
	}
	report := func(err error) { log.Printf("colab share: %v", err) }
	s.owner.Pages = &page.Pages{Local: store, Set: pageowner.NewSet(store, s.owner, unwritten, report), Writer: s.local, Wrote: s.wrote, Shortened: s.shortened}
	s.owner.Pages.TakeGuestFiles()
	for _, id := range unwritten {
		err := s.owner.WriteBack(ctx, id)
		if errors.Is(err, colabpage.ErrNoPage) {
			return err
		}
		if err != nil {
			report(&pageowner.Problem{Page: id, Err: err}) // tried again, and readable meanwhile
		}
	}
	files := filepath.Join(folder, filesFolder)
	if err = os.Mkdir(files, 0o700); err == nil {
		err = syncFolder(folder)
	} else if errors.Is(err, os.ErrExist) {
		err = nil
	}
	s.files = fileFolder(files)
	return err
}

// newFile is a file that comes with a new page. Blocks name it by its ID.
type newFile struct {
	id, name string
	data     []byte
}

// sealFiles stores the files of a new page and returns what the page says of
// them. If it fails, or the page does, forget removes them again.
func (s *Server) sealFiles(files []newFile) (seal func(colabmodel.ObjectContext, [32]byte) ([]colabmodel.AttachmentDescriptor, error), forget func() error) {
	var stored []string
	seal = func(c colabmodel.ObjectContext, secret [32]byte) ([]colabmodel.AttachmentDescriptor, error) {
		w := objectchannel.Writer{Context: c, Secret: secret, SigningSeed: s.local.Seed, SourceDigest: sourceOfBlocks}
		var list []colabmodel.AttachmentDescriptor
		for _, f := range files {
			d, sealed, err := w.Seal(f.id, f.name, f.data)
			if err != nil {
				return nil, err
			}
			stored = append(stored, d.ObjectID)
			if err = s.files.Put(d.ObjectID, sealed); err != nil {
				return nil, err
			}
			list = append(list, d)
		}
		return list, nil
	}
	return seal, func() (err error) {
		for _, id := range stored {
			err = errors.Join(err, s.files.Delete(id))
		}
		return err
	}
}

// shareFile opens a file that belongs to a page itself.
func (s *Server) shareFile(v *page.View, id string) ([]byte, error) {
	for _, c := range v.AttachmentCandidates() {
		d := c.Descriptor
		if c.Source != "document" || d.AttachmentID != id {
			continue
		}
		sealed, err := s.files.Get(d.ObjectID)
		if err != nil {
			return nil, err
		}
		secret, public, err := v.AttachmentKey(d)
		if err != nil {
			return nil, err
		}
		defer clear(secret[:])
		return d.Open(sealed, d.Context(), secret, public)
	}
	return nil, ErrAttachmentNotFound
}

// tidyFiles removes the files that no page has. It touches nothing unless it
// could read every page.
func (s *Server) tidyFiles(ctx context.Context) error {
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, p := range catalog.Pages {
		v, err := s.owner.Read(ctx, p.ID)
		if err != nil {
			return err
		}
		for _, id := range pageObjects(v) {
			used[id] = true
		}
	}
	folder, ok := s.files.(fileFolder)
	if !ok {
		return nil
	}
	return folder.keepOnly(used)
}

func pageObjects(v *page.View) (ids []string) {
	for _, c := range v.AttachmentCandidates() {
		ids = append(ids, c.Descriptor.ObjectID)
	}
	return ids
}
