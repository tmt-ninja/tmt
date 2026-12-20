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
	if info, e := os.Lstat(dir); e != nil || !info.IsDir() {
		return "", time.Time{}
	}
	mark, err := os.Lstat(filepath.Join(dir, backupMark))
	if err != nil || !mark.Mode().IsRegular() || mark.Size() != 0 {
		return "", time.Time{}
	}
	return dir, mark.ModTime().Add(keptAfterOff).UTC()
}

// Only private snapshots made by the switch are eligible. A manual backup
// cannot be created inside the data root. Never follow a link out of it.
func expireMoveBackups(root string, now time.Time) error {
	dir := filepath.Join(root, "colab")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, item := range entries {
		if !item.IsDir() || !strings.HasPrefix(item.Name(), beforeMove) {
			continue
		}
		suffix := strings.TrimPrefix(item.Name(), beforeMove)
		at, err := strconv.ParseUint(suffix, 10, 63)
		if err != nil || at == 0 || strconv.FormatUint(at, 10) != suffix {
			continue
		}
		if folder, expires := (&PageMove{BackupMS: at}).Backup(root); folder == "" || expires.After(now) {
			continue
		}
		if err = removeMoveBackup(root, at); err != nil {
			return err
		}
	}
	return nil
}

func removeMoveBackup(root string, at uint64) error {
	folder := backupFolder(root, at)
	info, err := os.Lstat(folder)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return os.ErrPermission
	}
	mark, err := os.Lstat(filepath.Join(folder, backupMark))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !mark.Mode().IsRegular() || mark.Size() != 0 {
		return os.ErrPermission
	}
	if err = os.RemoveAll(folder); err != nil {
		return err
	}
	return syncFolder(filepath.Dir(folder))
}

// SwitchPages is an offline operation. Until the final settings publication,
// the previous route stays authoritative even if the process dies.
func SwitchPages(ctx context.Context, root, exe, core, action string) error {
	return switchPages(ctx, root, exe, core, action, nil)
}

func switchPages(ctx context.Context, root, exe, core, action string, progress func(int)) (err error) {
	if _, err = os.Lstat(filepath.Join(root, "colab", "owner.key")); errors.Is(err, os.ErrNotExist) {
		return errors.New("there are no Colab pages here yet; run tmt colab serve once, then turn it on")
	} else if err != nil {
		return err
	}
	s, err := openOwner(ctx, root, exe, false, opening{move: true})
	if errors.Is(err, colabstore.ErrAlreadyServing) {
		return fmt.Errorf("stop Colab with tmt colab stop before changing the page store: %w", err)
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.lock.Close()) }()
	move, err := s.prepareMove(ctx, root, exe, core, action, progress)
	// No pending writes or fallible store close may straddle the marker.
	if err = errors.Join(err, s.cleanup()); err != nil || move == nil {
		return err
	}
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
		return nil, removeMoveBackup(root, move.BackupMS)
	}
	if action != "off" && !move.On {
		return nil, errors.New("unknown page-store action")
	}
	if !move.On && prev.PageStore == 0 {
		return nil, nil
	}

	// Open an existing page store before copying, including any acknowledged
	// typing left there by a crash. Never create a replacement during rollback.
	_, err = os.Lstat(filepath.Join(root, "colab", pagestore.DatabaseName))
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	pending, err := s.owner.Store.Unwritten(ctx)
	if err != nil {
		return nil, err
	}
	if !exists && (!move.On || len(pending) > 0 || prev.PageStore != 0 && prev.Move != nil && prev.Move.On) {
		return nil, errors.New("pages.db is missing, cannot verify the move")
	}
	if exists {
		if err = s.openForMove(ctx, root, pending); err != nil {
			return nil, err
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
		if backup, err = writeBackup(ctx, root, exe, core, folder, s.copyStores); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBackup, err)
		}
		if err = os.WriteFile(filepath.Join(folder, backupMark), nil, 0600); err != nil {
			return nil, err
		}
		if err = syncFolder(folder); err != nil {
			return nil, err
		}
	}
	for _, id := range pending {
		if err = s.owner.WriteBack(ctx, id); err != nil {
			return nil, err
		}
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
	if backup != nil && (backup.Space != s.Space() || !before.sameContent(backup.checked)) {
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

func (s *Server) openForMove(ctx context.Context, root string, pending []string) error {
	store, _, err := openPages(ctx, root, s.Space())
	if err != nil {
		return err
	}
	set := pageowner.NewSet(store, s.owner, pending, s.pageProblem)
	s.owner.Pages = &page.Pages{Set: set, Writer: s.local}
	return nil
}
