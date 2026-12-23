package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// PageMove is the verification receipt published with the setting. The
// backup's name is derived locally, never taken from a caller or a report.
type PageMove struct {
	rollback *RollbackReport
	On       bool       `json:"on"`
	AtMS     uint64     `json:"atMs"`
	BackupMS uint64     `json:"backupMs,omitempty"`
	Check    *PageCheck `json:"check"`
}

const (
	beforeMove = "before-page-store-"
	backupMark = ".page-store-backup"
)

func backupFolder(root string, at uint64) string {
	return filepath.Join(root, "colab", beforeMove+strconv.FormatUint(at, 10))
}

// Backup reports only an existing recovery copy, even after explicit removal.
func (m *PageMove) Backup(root string) (string, time.Time) {
	if m.BackupMS == 0 {
		return "", time.Time{}
	}
	dir := backupFolder(root, m.BackupMS)
	expires, err := backupExpiry(dir)
	if err != nil || expires.IsZero() {
		return "", time.Time{}
	}
	return dir, expires
}

// Only private snapshots made by the switch are eligible. A manual backup
// cannot be created inside the data root. Never follow a link out of it.
func expireMoveBackups(root string, now time.Time) error {
	dir := filepath.Join(root, "colab")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var failures error
	for _, item := range entries {
		if !item.IsDir() || !strings.HasPrefix(item.Name(), beforeMove) {
			continue
		}
		suffix, partial := strings.CutSuffix(strings.TrimPrefix(item.Name(), beforeMove), ".partial")
		at, err := strconv.ParseUint(suffix, 10, 63)
		if err != nil || at == 0 || strconv.FormatUint(at, 10) != suffix {
			continue
		}
		folder := filepath.Join(dir, item.Name())
		expires, err := backupExpiry(folder)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if expires.IsZero() || !partial && expires.After(now) {
			continue
		}
		failures = errors.Join(failures, removeMoveBackup(folder))
	}
	return failures
}

// An unmarked directory is never ours, even if it has the expected name.
func backupExpiry(folder string) (time.Time, error) {
	info, err := os.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if !info.IsDir() {
		return time.Time{}, nil
	}
	mark, err := os.Lstat(filepath.Join(folder, backupMark))
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if info.Mode().Perm() != 0700 || !mark.Mode().IsRegular() || mark.Size() != 0 {
		return time.Time{}, nil
	}
	return mark.ModTime().Add(keptAfterOff).UTC(), nil
}

func removeMoveBackup(folder string) error {
	if expires, err := backupExpiry(folder); err != nil || expires.IsZero() {
		return err
	}
	// Withdraw the published copy before touching its contents. This also
	// makes an interrupted early removal eligible on the very next start.
	if !strings.HasSuffix(folder, ".partial") {
		if err := os.Rename(folder, folder+".partial"); err != nil {
			return err
		}
		folder += ".partial"
		if err := syncFolder(filepath.Dir(folder)); err != nil {
			return err
		}
	}
	return clearBackup(folder)
}

// The marker is our permission to finish on a later pass. Keep it until
// every other entry (including colab/owner.key) is durably gone.
func clearBackup(folder string) error {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != backupMark {
			if err := os.RemoveAll(filepath.Join(folder, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err := syncFolder(folder); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(folder, backupMark)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(folder); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(folder))
}

// RollbackReport names failed signed reads only for the local owner. A page
// absent from the block store has no recovery copy to verify there.
type RollbackReport struct {
	RecoveryPages   []string
	UnreadablePages []string
}

// SwitchPages is an offline operation. Until the final settings publication,
// the previous route stays authoritative even if the process dies.
func SwitchPages(ctx context.Context, root, exe, core, action string) (*RollbackReport, error) {
	return switchPages(ctx, root, exe, core, action, nil)
}

func switchPages(ctx context.Context, root, exe, core, action string, progress func(int)) (_ *RollbackReport, err error) {
	if _, err = os.Lstat(filepath.Join(root, "colab", "owner.key")); errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("there are no Colab pages here yet; run tmt colab serve once, then turn it on")
	} else if err != nil {
		return nil, err
	}
	s, err := openOwner(ctx, root, exe, false, opening{move: true})
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		return nil, fmt.Errorf("stop Colab with tmt colab stop before changing the page store: %w", err)
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, s.lock.Close()) }()
	move, err := s.prepareMove(ctx, root, exe, core, action, progress)
	// No pending writes or fallible store close may straddle the marker.
	if err = errors.Join(err, s.cleanup()); err != nil || move == nil {
		return nil, err
	}
	if err = move.publish(ctx, root, progress); err != nil {
		return nil, err
	}
	return move.rollback, nil
}

func (move *PageMove) publish(ctx context.Context, root string, progress func(int)) error {
	doc, err := extstate.New(root, filepath.Join(root, "colab", "settings.json"), 4096, pageStateHint)
	if err != nil {
		return err
	}
	if progress != nil {
		progress(-1)
	}
	move.AtMS = uint64(time.Now().UnixMilli())
	if move.On {
		// An interrupted attempt can age out too. Give the verified backup
		// its full seven days starting at publication, not at the first page.
		at := time.UnixMilli(int64(move.AtMS))
		mark := filepath.Join(backupFolder(root, move.BackupMS), backupMark)
		if err := os.Chtimes(mark, at, at); err != nil {
			return err
		}
	}
	err = doc.Update(ctx, func(raw []byte) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fields := map[string]json.RawMessage{}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
				return nil, errors.New("invalid Colab settings")
			}
		}
		delete(fields, "pageStore")
		if move.On {
			fields["pageStore"] = json.RawMessage(strconv.FormatUint(move.AtMS, 10))
		}
		b, err := json.Marshal(move)
		if err != nil {
			return nil, err
		}
		fields["pageMove"] = b
		return json.Marshal(fields)
	})
	if err == nil && progress != nil {
		progress(-2)
	}
	return err
}

func (s *Server) prepareMove(ctx context.Context, root, exe, core, action string, progress func(int)) (*PageMove, error) {
	prev, err := readSwitch(root)
	if err != nil {
		return nil, err
	}
	move := &PageMove{On: action == "on"}
	if prev.Move != nil {
		move.BackupMS = prev.Move.BackupMS
	}
	if action == "remove-backup" {
		if move.BackupMS == 0 {
			return nil, errors.New("no page-store backup to remove")
		}
		folder := backupFolder(root, move.BackupMS)
		// An explicit retry must report a still-blocked partial removal,
		// even though automatic cleanup only logged that failure.
		if err := removeMoveBackup(folder + ".partial"); err != nil {
			return nil, err
		}
		return nil, removeMoveBackup(folder)
	}
	if action != "off" && !move.On {
		return nil, errors.New("unknown page-store action")
	}
	if hub, err := s.owner.Store.Hub(ctx); err != nil {
		return nil, err
	} else if hub && action == "off" {
		return nil, errors.New("this space is a hub; the page store holds who may open its page, and stays on")
	}
	pending, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return nil, err
	}
	if !move.On && len(pending) == 0 && prev.PageStore == 0 {
		return nil, nil
	}

	retainedError := func(err error) error {
		var keyErr *pagestore.KeyError
		if prev.PageStore != 0 || len(pending) > 0 || prev.needsRecoveryCopy() || errors.As(err, &keyErr) {
			return err
		}
		return fmt.Errorf("%w. If pages.db is damaged, with Colab stopped and the page store off, move pages.db and its -wal and -shm files together to a private folder, then retry page-store on", err)
	}
	// Never create a replacement to satisfy a write-back. When no text is
	// pending, off checks the signed pages before opening any recovery copy.
	exists := false
	if move.On || len(pending) > 0 {
		_, err = os.Lstat(filepath.Join(root, "colab", pagestore.DatabaseName))
		exists = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if !exists && (len(pending) > 0 || prev.PageStore != 0 && prev.Move != nil && prev.Move.On) {
			return nil, errors.New("pages.db is missing, cannot verify the move")
		}
		if exists {
			if err = s.openForMove(ctx, root, pending); err != nil {
				return nil, retainedError(err)
			}
		}
	}
	var backup *BackupReport
	if move.On {
		stopped := ReadPageStoreState(root).Stopped
		if exists && prev.Move != nil && prev.Move.On && prev.PageStore == prev.Move.AtMS && (stopped == nil || uint64(stopped.AtMS) < prev.PageStore) {
			return nil, nil
		}
		move.BackupMS = uint64(time.Now().UnixMilli())
		folder := backupFolder(root, move.BackupMS)
		if backup, err = writeBackup(ctx, root, exe, core, folder, s.copyStores, true, progress); err != nil {
			if exists && (errors.Is(err, pagestore.ErrSealed) || errors.Is(err, pageowner.ErrDiffers)) {
				err = retainedError(err)
			}
			return nil, fmt.Errorf("%w: %w", ErrBackup, err)
		}
	}
	for _, id := range pending {
		if err = s.owner.WriteBack(ctx, id); err != nil {
			return nil, err
		}
	}
	if !move.On {
		// WriteBack verifies the content before clearing each pending mark.
		// Reread the signed source without relying on the store being left.
		move.Check, err = inspectPages(ctx, s.owner, nil, progress)
		if err != nil {
			return nil, err
		}
		if !move.Check.Ready {
			if move.rollback, err = s.checkRecoveryCopies(ctx, root, move.Check); err != nil {
				return nil, err
			}
		}
		return move, nil
	}
	before, err := inspectPages(ctx, s.owner, nil, nil)
	if err != nil {
		return nil, err
	}
	if !before.Ready {
		return nil, &PageCheckError{before}
	}
	// A recovered edit is signed independently inside the backup and can
	// have a different revision. Both copies still have to agree on content.
	if backup.Space != s.Space() || !before.sameContent(backup.checked) {
		return nil, errors.New("the checked backup differs from the space")
	}
	if !exists {
		if _, err = PreparePageStore(root); err != nil {
			return nil, err
		}
		if err = s.openForMove(ctx, root, nil); err != nil {
			return nil, err
		}
	}
	move.Check, err = inspectPages(ctx, s.owner, s.owner.Pages.Set, progress)
	if err != nil {
		return nil, err
	}
	after := move.Check
	if !before.sameContent(after) || before.revisions != after.revisions {
		return nil, errors.New("the space changed during verification")
	}
	return move, nil
}

// Only a page held by pages.db needs a readable copy there to roll back.
// Absence is distinct from a damaged row or a database we cannot open.
func (s *Server) checkRecoveryCopies(ctx context.Context, root string, check *PageCheck) (*RollbackReport, error) {
	left, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return nil, err
	}
	if len(left) != 0 || len(check.failed) == 0 {
		return nil, &PageCheckError{check}
	}
	if s.owner.Pages == nil {
		_, err = os.Lstat(filepath.Join(root, "colab", pagestore.DatabaseName))
		if errors.Is(err, os.ErrNotExist) {
			return &RollbackReport{UnreadablePages: check.failed}, nil
		}
		if err == nil {
			err = s.openForMove(ctx, root, nil)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot check pages.db for page %s: %w", check.failed[0], err)
		}
	}
	report := &RollbackReport{}
	for _, id := range check.failed {
		err := s.owner.Pages.CheckCopy(ctx, id)
		switch {
		case errors.Is(err, pagestore.ErrNoPage):
			report.UnreadablePages = append(report.UnreadablePages, id)
		case err != nil:
			return nil, fmt.Errorf("page %s cannot be read from either store: %w", id, err)
		default:
			report.RecoveryPages = append(report.RecoveryPages, id)
		}
	}
	return report, nil
}

func (s *Server) openForMove(ctx context.Context, root string, pending []string) error {
	store, _, err := openPages(ctx, root, s.Space())
	if err != nil {
		return err
	}
	set := pageowner.NewSet(store, s.owner, pending, s.pageProblem)
	s.owner.Pages = &page.Pages{Set: set, Writer: s.local}
	return nil
}
