package pagestore

import (
	"context"
	"database/sql"
	"encoding/json"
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

// Keep marks a board, in the place of an earlier mark.
func (s *Store) Keep(ctx context.Context, p *Page, m Mark) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, keptSchema); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO kept SELECT ?1,?2 WHERE EXISTS(SELECT 1 FROM pages WHERE page=?1 AND owner=?3) ON CONFLICT DO UPDATE SET by=excluded.by",
			p.ID, p.keys.seal(raw, "kept", p.ID), p.owner)
		return one(result, err, ErrNotOwner)
	})
	if err == nil {
		s.kept.Store(true)
		p.Kept = m
	}
	return err
}

func (s *Store) readMark(ctx context.Context, tx *sql.Tx, k *keys, page string) (m Mark, err error) {
	if !s.kept.Load() {
		return m, nil
	}
	return m, each(ctx, tx, func(rows *sql.Rows) error {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if raw, err := k.open(raw, "kept", page); err != nil || json.Unmarshal(raw, &m) != nil || m.Page == "" {
			m = Mark{Unreadable: true}
		}
		return nil
	}, "SELECT by FROM kept WHERE page=?", page)
}

// Marks has the mark of every board that has one.
func (s *Store) Marks(ctx context.Context) (map[string]Mark, error) {
	marks := map[string]Mark{}
	if !s.kept.Load() {
		return marks, nil
	}
	return marks, s.alone(ctx, func(tx *sql.Tx) error {
		var boards []string
		err := each(ctx, tx, func(rows *sql.Rows) error {
			boards = append(boards, "")
			return rows.Scan(&boards[len(boards)-1])
		}, "SELECT page FROM kept JOIN pages USING(page)")
		for _, board := range boards {
			if err != nil {
				break
			}
			var k *keys
			if k, err = s.pageKeys(ctx, tx, board); err == nil {
				marks[board], err = s.readMark(ctx, tx, k, board)
			}
		}
		return err
	})
}
