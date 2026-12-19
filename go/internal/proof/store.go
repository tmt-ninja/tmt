package proof

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"

	_ "modernc.org/sqlite"
)

// Store keeps each page as it is now, one row per block, and its last changes.
type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS pages(page TEXT PRIMARY KEY, rev INTEGER NOT NULL, owner INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS blocks(page TEXT NOT NULL, id TEXT NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS changes(page TEXT NOT NULL, rev INTEGER NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,rev)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS devices(page TEXT NOT NULL, device TEXT NOT NULL, seq INTEGER NOT NULL, rev INTEGER NOT NULL, removed INTEGER NOT NULL, PRIMARY KEY(page,device)) STRICT, WITHOUT ROWID;`

func OpenStore(ctx context.Context, path string) (*Store, error) { return openStore(ctx, path, "FULL") }

func openStore(ctx context.Context, path, sync string) (*Store, error) {
	// As today's store: one connection, a rollback journal, full synchronous writes.
	query := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(DELETE)", "synchronous(" + sync + ")"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(ctx context.Context, do func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Create stores a page with its first blocks and who may change it.
func (s *Store) Create(ctx context.Context, page string, blocks object, devices ...string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO pages VALUES(?,1,0)", page); err != nil {
			return err
		}
		for id, block := range blocks {
			raw, err := json.Marshal(block)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO blocks VALUES(?,?,?)", page, id, raw); err != nil {
				return err
			}
		}
		for _, d := range devices {
			if _, err := tx.ExecContext(ctx, "INSERT INTO devices VALUES(?,?,0,0,0)", page, d); err != nil {
				return err
			}
		}
		return nil
	})
}

// load takes the page over: the number that only grows tells its owners apart.
func (s *Store) load(ctx context.Context, page string) (*Page, error) {
	p := &Page{blocks: object{}, sizes: map[string]int{}, seqs: map[string]uint64{}}
	return p, s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "UPDATE pages SET owner=owner+1 WHERE page=? RETURNING rev,owner", page).Scan(&p.rev, &p.token); err != nil {
			return err
		}
		if err := each(ctx, tx, "SELECT id,value FROM blocks WHERE page=?", page, func(id string, raw []byte) error {
			p.blocks[id], p.sizes[id] = decode(raw), len(raw)
			p.size += len(raw)
			return nil
		}); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT device,seq FROM devices WHERE page=?", page)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var device string
			var seq uint64
			if err = rows.Scan(&device, &seq); err != nil {
				return err
			}
			p.seqs[device] = seq
		}
		if err = rows.Err(); err != nil {
			return err
		}
		return each(ctx, tx, "SELECT CAST(rev AS TEXT),value FROM changes WHERE page=? ORDER BY changes.rev", page, func(_ string, raw []byte) error {
			var a Applied
			p.log = append(p.log, a)
			return decodeInto(raw, &p.log[len(p.log)-1])
		})
	})
}

func each(ctx context.Context, tx *sql.Tx, query, page string, do func(string, []byte) error) error {
	rows, err := tx.QueryContext(ctx, query, page)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw []byte
		if err = rows.Scan(&key, &raw); err != nil {
			return err
		}
		if err = do(key, raw); err != nil {
			return err
		}
	}
	return rows.Err()
}

func one(result sql.Result, err error, otherwise error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(otherwise, err)
	}
	return nil
}

// commit stores a change, what it made and its receipt together. It refuses a
// former owner and a removed device in the same transaction.
func (s *Store) commit(ctx context.Context, page string, owner uint64, a Applied, rows map[string][]byte, now int64) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE pages SET rev=? WHERE page=? AND rev=? AND owner=?", a.Rev, page, a.Rev-1, owner)
		if err = one(result, err, ErrNotOwner); err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, "UPDATE devices SET seq=?,rev=? WHERE page=? AND device=? AND seq=? AND removed=0", a.Seq, a.Rev, page, a.Device, a.Seq-1)
		if err = one(result, err, ErrDenied); err != nil {
			return err
		}
		for id, value := range rows {
			if _, err = tx.ExecContext(ctx, "INSERT INTO blocks VALUES(?,?,?) ON CONFLICT DO UPDATE SET value=excluded.value", page, id, value); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO changes VALUES(?,?,?,?)", page, a.Rev, now, raw); err != nil {
			return err
		}
		if a.Rev > Kept {
			_, err = tx.ExecContext(ctx, "DELETE FROM changes WHERE page=? AND rev<=?", page, a.Rev-Kept)
		}
		return err
	})
}

func (s *Store) result(ctx context.Context, page, device string, seq uint64) (rev uint64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT rev FROM devices WHERE page=? AND device=? AND seq=? AND removed=0", page, device, seq).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrDenied
	}
	return rev, err
}

func (s *Store) admitted(ctx context.Context, page, device string) (ok bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE page=? AND device=? AND removed=0)", page, device).Scan(&ok)
	return ok, err
}

func (s *Store) remove(ctx context.Context, page, device string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE devices SET removed=1 WHERE page=? AND device=?", page, device)
	return one(result, err, ErrDenied)
}

// Backup writes a whole copy while the store is in use.
func (s *Store) Backup(ctx context.Context, path string) error {
	_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// Size is the bytes the page's rows hold: what it is now, and what it keeps.
func (s *Store) Size(ctx context.Context, page string) (blocks, changes int, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT (SELECT coalesce(sum(length(value)),0) FROM blocks WHERE page=?1),(SELECT coalesce(sum(length(value)),0) FROM changes WHERE page=?1)", page).Scan(&blocks, &changes)
	return blocks, changes, err
}

func decodeInto(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(v)
}

func decode(raw []byte) any {
	var v any
	if decodeInto(raw, &v) != nil {
		return nil
	}
	return v
}
