package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// A backup is a folder that can take the place of the data folder's colab
// folder, with Remote's list of the attachments beside it. Both databases are
// copied as they were at one moment, while people go on working. Text that only
// the page store had then is written back in the copy, as after a crash. That
// also shows that the copy opens with its key.

const (
	backupPath   = local + "backup"
	listDeadline = time.Minute
)

// ErrBackup says why there is no backup.
var ErrBackup = errors.New("no backup was made")

// BackupReport says what a backup holds.
type BackupReport struct {
	checked *PageCheck
	Folder  string `json:"folder"`
	Space   string `json:"spaceId"`
	Pages   int    `json:"pages"`
	// Attachments counts what Remote lists, also what is no longer in use.
	Attachments int   `json:"attachments"`
	Files       int   `json:"files"`
	Bytes       int64 `json:"bytes"`
	// KeyFile opens the page store and is not in the backup.
	KeyFile string `json:"keyFile,omitempty"`
}

// Backup copies the space kept under root into a new folder.
func Backup(ctx context.Context, root, exe, core, to string) (_ *BackupReport, err error) {
	defer func() {
		if err != nil && !errors.Is(err, context.Canceled) {
			err = fmt.Errorf("%w: %w", ErrBackup, err)
		}
	}()
	to, err = filepath.Abs(to)
	if err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(to))
	if err != nil {
		return nil, err
	}
	from, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	if parent == from || strings.HasPrefix(parent, from+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s lies in the data folder that it would copy", to)
	}
	to = filepath.Join(parent, filepath.Base(to))
	return writeBackup(ctx, from, exe, core, to, func(ctx context.Context, folder string) (*pagestore.KeyFile, error) {
		return copyStores(ctx, root, exe, folder)
	}, false, nil)
}

// At startup the owner already holds the serve lock and has no listening
// socket yet. Take its snapshot directly, with the same checks as a CLI backup.
func writeBackup(ctx context.Context, from, exe, core, to string, snapshot func(context.Context, string) (*pagestore.KeyFile, error), automatic bool, progress func(int)) (_ *BackupReport, err error) {
	if _, err = os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(fmt.Errorf("%s exists already; name a new folder", to), err)
	}
	work := to + ".partial"
	if err = os.Mkdir(work, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			err = fmt.Errorf("%s is left from a backup that did not finish; remove it and try again", work)
		}
		return nil, err
	}
	defer func() {
		if err != nil && automatic {
			err = errors.Join(err, clearBackup(work))
		} else if err != nil {
			err = errors.Join(err, os.RemoveAll(work))
		}
	}()
	if automatic {
		// Mark the private directory before copying anything sensitive.
		// The mark survives publication with the rest of the directory.
		if err = os.WriteFile(filepath.Join(work, backupMark), nil, 0600); err != nil {
			return nil, err
		}
		if err = syncFolder(work); err != nil {
			return nil, err
		}
	}
	source, folder := filepath.Join(from, "colab"), filepath.Join(work, "colab")
	if err = os.Mkdir(folder, 0o700); err != nil {
		return nil, err
	}
	// Attachments never change. What is removed after the moment is there from
	// the first round, and what came until then from the second.
	if err = copyAttachments(ctx, source, folder); err != nil {
		return nil, err
	}
	key, err := snapshot(ctx, folder)
	if err != nil {
		return nil, err
	}
	// The list is later than the pages that name attachments, and the files are
	// later than the list, so neither misses any.
	attachments, err := copyAttachmentList(ctx, core, folder, filepath.Join(work, "remote"))
	if err != nil {
		return nil, err
	}
	if err = copyAttachments(ctx, source, folder); err != nil {
		return nil, err
	}
	for name, needed := range map[string]bool{"owner.key": true, "settings.json": false} {
		if err = copyFile(filepath.Join(source, name), filepath.Join(folder, name)); err != nil && (needed || !errors.Is(err, os.ErrNotExist)) {
			return nil, err
		}
	}
	if progress != nil {
		progress(-3)
	}
	report, err := checkBackup(ctx, work, exe, key)
	if err != nil {
		return nil, err
	}
	report.Attachments = attachments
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
	return report, syncFolder(filepath.Dir(to))
}

type storeCopy struct {
	// Key is nil without a page store.
	Key *pagestore.KeyFile `json:"key"`
}

// copyStores has whoever owns the space copy its databases.
func copyStores(ctx context.Context, root, exe, folder string) (*pagestore.KeyFile, error) {
	s, err := openOwner(ctx, root, exe, false)
	if err == nil {
		key, err := s.copyStores(ctx, folder)
		return key, errors.Join(err, s.release())
	}
	if !errors.Is(err, colabstore.ErrAlreadyServing) {
		return nil, err
	}
	raw, err := json.Marshal(object{"version": 1, "folder": folder})
	if err != nil {
		return nil, err
	}
	code, raw, err := Post(ctx, root, backupPath, raw)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		var refused struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &refused)
		if refused.Message == "" {
			return nil, errors.New("the running Colab does not know backups; restart it with tmt colab stop and tmt colab serve")
		}
		return nil, errors.New(refused.Message)
	}
	var out storeCopy
	return out.Key, json.Unmarshal(raw, &out)
}

func (s *Server) copyStores(ctx context.Context, folder string) (_ *pagestore.KeyFile, err error) {
	if info, err := os.Lstat(folder); err != nil || !filepath.IsAbs(folder) || !info.IsDir() || info.Mode().Perm() != 0o700 || !sys.FileOwnedByEffectiveUser(info) {
		return nil, errors.Join(os.ErrPermission, err)
	}
	moments := map[string]*colabstore.Moment{}
	defer func() {
		for _, m := range moments {
			err = errors.Join(err, m.Close())
		}
	}()
	// space.db first: what it says is only in the page store has to be there.
	if moments["space.db"], err = s.owner.Store.Hold(ctx); err != nil {
		delete(moments, "space.db")
		return nil, err
	}
	var key *pagestore.KeyFile
	if s.owner.Pages != nil {
		m, file, err := s.owner.Pages.Local.Hold(ctx)
		if err != nil {
			return nil, err
		}
		moments[pagestore.DatabaseName], key = m, &file
	}
	for name, m := range moments {
		path := filepath.Join(folder, name)
		file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		if err = errors.Join(file.Close(), m.Copy(ctx, path)); err != nil {
			return nil, err
		}
	}
	return key, nil
}

// checkBackup opens the copy as a serve does, and reads every page.
func checkBackup(ctx context.Context, work, exe string, key *pagestore.KeyFile) (_ *BackupReport, err error) {
	s, err := openOwner(ctx, work, exe, false, opening{key: key})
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
	report := &BackupReport{Space: s.Space(), Pages: checked.Pages, checked: checked}
	if key != nil {
		report.KeyFile = key.Path
	}
	return report, nil
}

const attachmentFolder = "objects"

// copyAttachmentList has Remote copy its list, which says what each file is.
// Without it no attachment in the backup could be opened.
func copyAttachmentList(ctx context.Context, core, folder, to string) (int, error) {
	if _, err := os.Lstat(filepath.Join(folder, attachmentFolder)); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		return 0, err
	}
	file := filepath.Join(to, "objects.db")
	out, err := invoke.Run(invoke.Request{Program: core, Args: []string{"remote", "backup", "objects", "--output", file, "--json"}, Deadline: time.Now().Add(listDeadline), MaxStreamBytes: 64 << 10}, func() bool { return ctx.Err() != nil })
	if err != nil {
		return 0, fmt.Errorf("the list of attachments could not be copied: %w", err)
	}
	var copied struct {
		Path    string `json:"path"`
		Objects *int   `json:"objects"`
	}
	if !out.Status.Success() || json.Unmarshal(out.Stdout, &copied) != nil || copied.Objects == nil {
		return 0, errors.New("the list of attachments could not be copied by tmt remote backup objects; update Remote with tmt upgrade, or run that command to see why")
	}
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() == 0 {
		return 0, errors.Join(errors.New("tmt remote backup objects left no private file"), err)
	}
	return *copied.Objects, nil
}

// copyAttachments copies the files that are not there yet.
func copyAttachments(ctx context.Context, from, to string) error {
	blobs := filepath.Join(attachmentFolder, "blobs")
	err := filepath.WalkDir(filepath.Join(from, blobs), func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return nil // removed just now, or there are none
		}
		if err = errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		name, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, name)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if err = copyFile(path, target); errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
	return err
}

// copyFile copies a private file to a new one.
func copyFile(from, to string) error {
	in, err := sys.OpenReadOnlyNoFollow(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil || !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return errors.Join(fmt.Errorf("%s is not a file of yours", from), err)
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// settleFolder has the disk keep everything, and counts it.
func settleFolder(root string) (files int, bytes int64, err error) {
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return syncFolder(path)
		}
		file, err := sys.OpenReadOnlyNoFollow(path)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		files, bytes = files+1, bytes+info.Size()
		return file.Sync()
	})
	return files, bytes, err
}

func syncFolder(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
