package proof

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// moved is what one change takes off the page or brings back to it.
type moved struct {
	gone     map[string]string // each block that leaves, with the deleted one it goes with
	values   map[string][]byte
	back     []string
	replaced map[string][]byte // blocks as they were before their text was replaced
}

// UseTrash makes deleted blocks and replaced text leave the page.
func (p *Page) UseTrash() { p.trash = true }

// before brings a deleted block back for a restore, and keeps the text that an
// edit takes away.
func (p *Page) before(ctx context.Context, blocks object, op Op, m *moved) error {
	if op.Block["op"] == "restore" {
		rows, err := p.store.trashed(ctx, p.id, op.ID)
		for id, value := range rows {
			blocks[id] = value
			m.back = append(m.back, id)
		}
		return err
	}
	for _, s := range op.Text {
		if s.Delete > 0 {
			raw, err := json.Marshal(blocks[op.ID])
			if m.replaced == nil {
				m.replaced = map[string][]byte{}
			}
			m.replaced[op.ID] = raw
			return err
		}
	}
	return nil
}

// after takes every deleted block off the page, with all that is under it.
func (p *Page) after(blocks object, touched map[string]bool, m *moved) {
	if !p.trash {
		return
	}
	for id := range touched {
		if b := blocks[id].(object); b["deleted"] == nil {
			continue
		}
		if m.gone == nil {
			m.gone, m.values = map[string]string{}, map[string][]byte{}
		}
		for todo := []string{id}; len(todo) > 0; todo = todo[1:] {
			for k, v := range blocks {
				if v.(object)["parent"] == todo[0] {
					todo = append(todo, k)
				}
			}
			m.gone[todo[0]] = id
			m.values[todo[0]], _ = json.Marshal(blocks[todo[0]])
			delete(blocks, todo[0])
			delete(touched, todo[0])
		}
	}
	for _, id := range m.back {
		touched[id] = true
	}
}

func (s *Store) move(ctx context.Context, tx *sql.Tx, page string, rev uint64, m moved, now int64) error {
	for _, id := range m.back {
		if _, err := tx.ExecContext(ctx, "DELETE FROM trash WHERE page=? AND id=?", page, id); err != nil {
			return err
		}
	}
	for id, root := range m.gone {
		if _, err := tx.ExecContext(ctx, "DELETE FROM blocks WHERE page=? AND id=?", page, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO trash VALUES(?,?,?,?,?)", page, id, root, now, s.close(page+"/trash/"+id, m.values[id])); err != nil {
			return err
		}
	}
	for id, value := range m.replaced {
		if _, err := tx.ExecContext(ctx, "INSERT INTO versions VALUES(?,?,?,?,?)", page, id, rev, now, s.close(fmt.Sprint(page, "/version/", id, "/", rev), value)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) trashed(ctx context.Context, page, root string) (object, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,value FROM trash WHERE page=? AND root=?", page, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := object{}
	for rows.Next() {
		var id string
		var raw []byte
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if raw, err = s.open(page+"/trash/"+id, raw); err != nil {
			return nil, err
		}
		out[id] = decode(raw)
	}
	return out, rows.Err()
}

// Fill puts blocks straight into the trash, as a page that is moved over.
func (s *Store) Fill(ctx context.Context, page string, blocks object, now int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		m := moved{gone: map[string]string{}, values: map[string][]byte{}}
		for id, b := range blocks {
			m.gone[id] = id
			m.values[id], _ = json.Marshal(b)
		}
		return s.move(ctx, tx, page, 0, m, now)
	})
}

// Purge drops everything that left a page before then, without opening it.
func (s *Store) Purge(ctx context.Context, then int64) (n int64, err error) {
	return n, s.tx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"trash", "versions"} {
			result, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE at<?", then)
			if err != nil {
				return err
			}
			gone, _ := result.RowsAffected()
			n += gone
		}
		return nil
	})
}

// Sizes is the bytes of the rows a page shows, and of those that left it.
func (s *Store) Sizes(ctx context.Context, page string) (live, trash, versions int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT (SELECT coalesce(sum(length(value)),0) FROM blocks WHERE page=?1),
 (SELECT coalesce(sum(length(value)),0) FROM trash WHERE page=?1),(SELECT coalesce(sum(length(value)),0) FROM versions WHERE page=?1)`, page).Scan(&live, &trash, &versions)
	return live, trash, versions, err
}
