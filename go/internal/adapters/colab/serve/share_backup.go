package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// BackupShare copies the folder of a share service into a new one, which a
// service can start from. It may run meanwhile.
func BackupShare(ctx context.Context, dir, exe, to string) (_ *BackupReport, err error) {
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			err = fmt.Errorf("%w: %w", ErrBackup, err)
		}
	}()
	from, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if from, err = filepath.Abs(from); err != nil {
		return nil, err
	}
	source := filepath.Join(from, "colab")
	if _, err = os.Lstat(filepath.Join(source, shareKeyName)); err != nil {
		return nil, fmt.Errorf("%s holds no share service: %w", dir, err)
	}
	if to, err = filepath.Abs(to); err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return nil, err
	}
	if parent == from || strings.HasPrefix(parent, from+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s lies in the folder that it would copy", to)
	}
	to = filepath.Join(parent, filepath.Base(to))
	if _, err = os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(fmt.Errorf("%s exists already; name a new folder", to), err)
	}
	work := to + ".partial"
	if err = os.Mkdir(work, 0o700); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(work))
		}
	}()
	folder := filepath.Join(work, "colab")
	if err = errors.Join(os.Mkdir(folder, 0o700), os.Mkdir(filepath.Join(folder, filesFolder), 0o700)); err != nil {
		return nil, err
	}
	// A file never changes. What goes after the databases' moment is there from
	// the first round, and what came before it from the second.
	if err = copyShareFiles(ctx, source, folder); err != nil {
		return nil, err
	}
	if err = holdShare(ctx, from, exe, folder); err != nil {
		return nil, err
	}
	if err = copyShareFiles(ctx, source, folder); err != nil {
		return nil, err
	}
	for _, name := range []string{"owner.key", pagesKeyName, shareKeyName} {
		if err = copyFile(filepath.Join(source, name), filepath.Join(folder, name)); err != nil {
			return nil, err
		}
	}
	report, err := checkShareBackup(ctx, work, exe)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"serve.lock", "keyring.lock"} {
		if err = os.Remove(filepath.Join(folder, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if report.Files, report.Bytes, err = settleFolder(work); err != nil {
		return nil, err
	}
	if err = os.Rename(work, to); err != nil {
		return nil, err
	}
	report.Folder = to
	return report, syncFolder(parent)
}

// holdShare copies both databases as they were at one moment. A service that
// runs goes on writing.
func holdShare(ctx context.Context, from, exe, folder string) error {
	s, err := openOwner(ctx, from, exe, false, opening{share: true})
	if err == nil {
		_, err = s.copyStores(ctx, folder)
		return errors.Join(err, s.release())
	}
	if !errors.Is(err, colabstore.ErrAlreadyServing) {
		return err
	}
	// space.db first: what it says is only in the page store has to be there.
	for _, name := range []string{"space.db", pagestore.DatabaseName} {
		m, err := colabstore.HoldFile(ctx, filepath.Join(from, "colab", name))
		if err != nil {
			return err
		}
		defer m.Close()
		path := filepath.Join(folder, name)
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if err = errors.Join(file.Close(), m.Copy(ctx, path)); err != nil {
			return err
		}
	}
	return nil
}

func copyShareFiles(ctx context.Context, from, to string) error {
	entries, err := os.ReadDir(filepath.Join(from, filesFolder))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		if strings.HasSuffix(e.Name(), unfinished) {
			continue
		}
		err = copyFile(filepath.Join(from, filesFolder, e.Name()), filepath.Join(to, filesFolder, e.Name()))
		if err != nil && !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// checkShareBackup opens the copy as a service does, and reads every page and
// every file.
func checkShareBackup(ctx context.Context, work, exe string) (_ *BackupReport, err error) {
	s, err := openOwner(ctx, work, exe, false, opening{share: true})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, s.release()) }()
	checked, err := inspectPages(ctx, s.owner, nil, nil)
	if err != nil {
		return nil, err
	}
	if !checked.Ready {
		return nil, &PageCheckError{checked}
	}
	report := &BackupReport{Space: s.Space(), Pages: checked.Pages}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range catalog.Pages {
		v, err := s.owner.Read(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range v.AttachmentCandidates() {
			data, err := s.shareFile(v, c.Descriptor.AttachmentID)
			if err != nil {
				return nil, fmt.Errorf("a file of page %s: %w", p.ID, err)
			}
			clear(data)
			report.Attachments++
		}
	}
	return report, s.tidyFiles(ctx)
}
