package pagestore

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// A whiteboard that somebody kept as a page stays where it is stored, with a
// mark that names the page. The table is made with the first mark and the
// store's version stays the same: a Colab from before it opens the boards, and
// does not know which of them a page keeps.

const keptSchema = `CREATE TABLE IF NOT EXISTS kept(page TEXT PRIMARY KEY, by BLOB NOT NULL) STRICT, WITHOUT ROWID;`

// Mark says which page keeps a board.
type Mark struct {
	Page string `json:"page"` // empty while no page does
	// Made says that the page was there. Before that, one that is not there was
	// never made; after it, it was deleted.
	Made bool `json:"made,omitempty"`
	// Unreadable says that there is a mark, and not what it says.
	Unreadable bool `json:"-"`
}

func (s *Store) findKept(ctx context.Context) error {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='kept')").Scan(&found)
	s.kept.Store(found)
	return err
}

// Kept is the mark of a loaded board.
func (s *Store) Kept(p *pagerecord.Page) Mark {
	if h, ok := p.Handle.(*handle); ok {
		return h.kept
	}
	return Mark{}
}

// Keep marks a board, in the place of an earlier mark.
func (s *Store) Keep(ctx context.Context, p *pagerecord.Page, m Mark) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var h *handle
	err = s.alone(ctx, func(tx *sql.Tx) error {
		if h, err = s.owned(ctx, tx, p); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, keptSchema); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO kept VALUES(?,?) ON CONFLICT DO UPDATE SET by=excluded.by", h.ID, h.keys.seal(raw, "kept", h.ID))
		return err
	})
	if err == nil {
		s.kept.Store(true)
		h.kept = m
	}
	return err
}

func (s *Store) readMark(ctx context.Context, tx *sql.Tx, k *keys, page string) (m Mark, err error) {
	if !s.kept.Load() {
		return m, nil
	}
	return m, each(ctx, tx, func(rows *sql.Rows) error {
		var raw []byte
		err := rows.Scan(&raw)
		m = markOf(k, page, raw)
		return err
	}, "SELECT by FROM kept WHERE page=?", page)
}

func markOf(k *keys, page string, raw []byte) (m Mark) {
	if raw, err := k.open(raw, "kept", page); err != nil || json.Unmarshal(raw, &m) != nil || m.Page == "" {
		return Mark{Unreadable: true}
	}
	return m
}

// Marks has the mark of every board that has one. A board whose key does not
// open has one that cannot be read, and the others are as they are.
func (s *Store) Marks(ctx context.Context) (map[string]Mark, error) {
	marks := map[string]Mark{}
	if !s.kept.Load() {
		return marks, nil
	}
	return marks, s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var page string
			var sealed, raw []byte
			if err := rows.Scan(&page, &sealed, &raw); err != nil {
				return err
			}
			marks[page] = Mark{Unreadable: true}
			key, err := s.keys.open(sealed, "key", page)
			if err != nil || len(key) != 32 {
				return nil
			}
			k, err := newKeys([32]byte(key))
			if err == nil {
				marks[page] = markOf(k, page, raw)
			}
			return err
		}, "SELECT page,key,by FROM kept JOIN pages USING(page)")
	})
}
