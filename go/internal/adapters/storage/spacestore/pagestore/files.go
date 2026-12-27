package pagestore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// The pictures on a whiteboard lie beside it in boards.db, sealed with its key.
// A page's own files are attachments and never come here.

const filesSchema = `CREATE TABLE files(page TEXT NOT NULL, id TEXT NOT NULL, type TEXT NOT NULL, size INTEGER NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL) STRICT;
CREATE UNIQUE INDEX files_id ON files(page,id,size,at);
`

// ErrNoFile reports a file that the board does not have.
var ErrNoFile = errors.New("the board does not have this file")

// FileFacts is what is known of a file without reading it.
type FileFacts struct {
	Size int
	At   uint64
}

// PutFile stores a file that the board does not have yet.
func (s *Store) PutFile(ctx context.Context, p *pagerecord.Page, id, kind string, value []byte, at uint64) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		h, err := s.owned(ctx, tx, p)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO files SELECT ?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM pages WHERE page=?1 AND owner=?)",
			p.ID, id, kind, len(value), int64(at), h.keys.seal(value, "file", p.ID, id, kind), h.owner)
		return one(result, err, pagerecord.ErrNotOwner)
	})
}

// File reads one file.
func (s *Store) File(ctx context.Context, p *pagerecord.Page, id string) (kind string, value []byte, err error) {
	h, ok := p.Handle.(*handle)
	if !ok || h.store != s {
		return "", nil, pagerecord.ErrNotOwner
	}
	err = s.db.QueryRowContext(ctx, "SELECT type,value FROM files WHERE page=? AND id=?", p.ID, id).Scan(&kind, &value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNoFile
	}
	if err == nil {
		value, err = h.keys.open(value, "file", p.ID, id, kind)
	}
	return kind, value, err
}

// Files lists a board's files, from the index alone.
func (s *Store) Files(ctx context.Context, p *pagerecord.Page) (map[string]FileFacts, error) {
	files := map[string]FileFacts{}
	return files, s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var id string
			var f FileFacts
			err := rows.Scan(&id, &f.Size, &f.At)
			files[id] = f
			return err
		}, "SELECT id,size,at FROM files INDEXED BY files_id WHERE page=?", p.ID)
	})
}

// WithFiles names the boards that have files.
func (s *Store) WithFiles(ctx context.Context) (boards []string, err error) {
	return boards, s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			boards = append(boards, "")
			return rows.Scan(&boards[len(boards)-1])
		}, "SELECT DISTINCT page FROM files INDEXED BY files_id")
	})
}

// DropFiles removes files of a board. The next Expire clears what is left of
// them in the file, so that nobody who draws waits for that.
func (s *Store) DropFiles(ctx context.Context, p *pagerecord.Page, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	var all []removal
	for _, id := range ids {
		all = append(all, removal{"DELETE FROM files WHERE page=? AND id=?", []any{p.ID, id}})
	}
	return s.drop(ctx, all)
}

// shrink gives the room of deleted rows back a mebibyte at a time. Writing the
// file anew, as VACUUM does, kept a stroke waiting for more than six seconds
// with 400 MB of pictures; with these steps the longest wait was 0.19 s. SQLite
// has overwritten what was deleted. A short sealed rest of a moved row can stay
// in a page of the file until that is used again.
func (s *Store) shrink(ctx context.Context) error {
	for {
		var left int
		if err := s.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&left); err != nil || left == 0 {
			return err
		}
		rows, err := s.db.QueryContext(ctx, "PRAGMA incremental_vacuum(256)")
		if err != nil {
			return err
		}
		for rows.Next() {
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		var now int
		if err = s.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&now); err != nil || now >= left {
			return err // a file that cannot shrink keeps the room for what comes
		}
	}
}
