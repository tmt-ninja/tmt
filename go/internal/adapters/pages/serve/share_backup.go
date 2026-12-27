package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// BackupShare copies the folder of a share service into a new one, which a
// service can start from. It may run meanwhile.
func BackupShare(ctx context.Context, dir, to string) (_ *BackupReport, err error) {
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
	// A file never changes. What goes after the page store's moment is there from
	// the first round, and what came before it from the second.
	if err = copyShareFiles(ctx, source, folder); err != nil {
		return nil, err
	}
	if err = holdShare(ctx, from, folder); err != nil {
		return nil, err
	}
	if err = copyShareFiles(ctx, source, folder); err != nil {
		return nil, err
	}
	for _, name := range []string{pagesKeyName, shareKeyName} {
		if err = copyFile(filepath.Join(source, name), filepath.Join(folder, name)); err != nil {
			return nil, err
		}
	}
	report, err := checkShareBackup(ctx, work)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"serve.lock"} {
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

// holdShare copies the page store as it was at one moment. A service that runs
// goes on writing.
func holdShare(ctx context.Context, from, folder string) error {
	if err := refuseSpace(from); err != nil {
		return err
	}
	m, err := colabstore.HoldFile(ctx, filepath.Join(from, "colab", pagestore.DatabaseName))
	if err != nil {
		return err
	}
	defer m.Close()
	path := filepath.Join(folder, pagestore.DatabaseName)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(file.Close(), m.Copy(ctx, path))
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

// checkShareBackup opens the copy as a service does, and reads every page with
// its comments and every file.
func checkShareBackup(ctx context.Context, work string) (_ *BackupReport, err error) {
	h := &ShareService{}
	if err = h.open(ctx, work); err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, h.release()) }()
	ids, err := h.store.Pages(ctx)
	if err != nil {
		return nil, err
	}
	report := &BackupReport{Space: shareSpace, Pages: len(ids)}
	for _, id := range ids {
		p, err := h.pages.Page(ctx, id)
		if err != nil {
			return nil, err
		}
		if _, err = p.Threads(ctx); err != nil {
			return nil, fmt.Errorf("the comments of page %s: %w", id, err)
		}
		listed, err := sharepage.FilesOf(p)
		if err != nil {
			return nil, err
		}
		for _, d := range listed {
			data, err := h.pages.File(ctx, id, d.AttachmentID, false)
			if err != nil {
				return nil, fmt.Errorf("a file of page %s: %w", id, err)
			}
			clear(data)
			report.Attachments++
		}
	}
	return report, h.tidyFiles(ctx)
}
