package proof

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

// Store keeps each page as it is now, one row per block, and its last changes.
type Store struct {
	db   *sql.DB
	seal cipher.AEAD // nil: rows are stored as they are
}

const schema = `
CREATE TABLE IF NOT EXISTS pages(page TEXT PRIMARY KEY, rev INTEGER NOT NULL, owner INTEGER NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS blocks(page TEXT NOT NULL, id TEXT NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,id)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS changes(page TEXT NOT NULL, rev INTEGER NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,rev)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS trash(page TEXT NOT NULL, id TEXT NOT NULL, root TEXT NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,id)) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS trash_root ON trash(page,root);
CREATE INDEX IF NOT EXISTS trash_at ON trash(at);
CREATE TABLE IF NOT EXISTS versions(page TEXT NOT NULL, id TEXT NOT NULL, rev INTEGER NOT NULL, at INTEGER NOT NULL, value BLOB NOT NULL, PRIMARY KEY(page,id,rev)) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS versions_at ON versions(at);
CREATE TABLE IF NOT EXISTS devices(page TEXT NOT NULL, device TEXT NOT NULL, removed INTEGER NOT NULL, PRIMARY KEY(page,device)) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS writers(page TEXT NOT NULL, writer TEXT NOT NULL, device TEXT NOT NULL, seq INTEGER NOT NULL, hash TEXT NOT NULL, rev INTEGER NOT NULL, PRIMARY KEY(page,writer)) STRICT, WITHOUT ROWID;`

func OpenStore(ctx context.Context, path string) (*Store, error) { return openStore(ctx, path, "FULL") }

func openStore(ctx context.Context, path, sync string) (*Store, error) {
	return openJournal(ctx, path, sync, "journal_mode(DELETE)")
}

func openJournal(ctx context.Context, path, sync, journal string) (*Store, error) {
	// As today's store: one connection, a rollback journal, full synchronous writes.
	query := url.Values{"_pragma": {"busy_timeout(5000)", journal, "synchronous(" + sync + ")"}, "_txlock": {"immediate"}}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// OpenSafe is the store as the design has it: every row sealed, and a change
// confirmed only once the disk has it, also on a Mac.
func OpenSafe(ctx context.Context, path string, key [32]byte) (*Store, error) {
	s, err := openJournal(ctx, path, "FULL", "journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	if _, err = s.db.ExecContext(ctx, "PRAGMA fullfsync=ON; PRAGMA checkpoint_fullfsync=ON"); err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	block, err := aes.NewCipher(key[:])
	if err == nil {
		s.seal, err = cipher.NewGCMWithRandomNonce(block)
	}
	return s, err
}

// close seals a row for its place, and open refuses it anywhere else.
func (s *Store) close(place string, plain []byte) []byte {
	if s.seal == nil {
		return plain
	}
	return s.seal.Seal(nil, nil, plain, []byte(place))
}

func (s *Store) open(place string, raw []byte) ([]byte, error) {
	if s.seal == nil {
		return raw, nil
	}
	return s.seal.Open(nil, nil, raw, []byte(place))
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
			if _, err = tx.ExecContext(ctx, "INSERT INTO blocks VALUES(?,?,?)", page, id, s.close(page+"/block/"+id, raw)); err != nil {
				return err
			}
		}
		for _, d := range devices {
			if _, err := tx.ExecContext(ctx, "INSERT INTO devices VALUES(?,?,0)", page, d); err != nil {
				return err
			}
		}
		return nil
	})
}

// load takes the page over: the number that only grows tells its owners apart.
func (s *Store) load(ctx context.Context, page string) (*Page, error) {
	p := &Page{blocks: object{}, sizes: map[string]int{}, seqs: map[string]Writer{}}
	return p, s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "UPDATE pages SET owner=owner+1 WHERE page=? RETURNING rev,owner", page).Scan(&p.rev, &p.token); err != nil {
			return err
		}
		if err := each(ctx, tx, "SELECT id,value FROM blocks WHERE page=?", page, func(id string, raw []byte) error {
			raw, err := s.open(page+"/block/"+id, raw)
			if err != nil {
				return err
			}
			p.blocks[id], p.sizes[id] = decode(raw), len(raw)
			p.size += len(raw)
			return nil
		}); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT writer,device,seq,hash,rev FROM writers WHERE page=?", page)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var w Writer
			if err = rows.Scan(&name, &w.Device, &w.Seq, &w.Hash, &w.Rev); err != nil {
				return err
			}
			p.seqs[name] = w
		}
		if err = rows.Err(); err != nil {
			return err
		}
		return each(ctx, tx, "SELECT CAST(rev AS TEXT),value FROM changes WHERE page=? ORDER BY changes.rev", page, func(rev string, raw []byte) error {
			raw, err := s.open(page+"/change/"+rev, raw)
			if err != nil {
				return err
			}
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
func (s *Store) commit(ctx context.Context, page string, owner uint64, device, hash string, a Applied, rows map[string][]byte, m moved, now int64) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE pages SET rev=? WHERE page=? AND rev=? AND owner=?", a.Rev, page, a.Rev-1, owner)
		if err = one(result, err, ErrNotOwner); err != nil {
			return err
		}
		result, err = tx.ExecContext(ctx, `UPDATE writers SET seq=?1,hash=?2,rev=?3 WHERE page=?4 AND writer=?5 AND device=?6 AND seq=?1-1
 AND EXISTS(SELECT 1 FROM devices d WHERE d.page=?4 AND d.device=?6 AND d.removed=0)`, a.Seq, hash, a.Rev, page, a.Writer, device)
		if err = one(result, err, ErrDenied); err != nil {
			return err
		}
		for id, value := range rows {
			if _, err = tx.ExecContext(ctx, "INSERT INTO blocks VALUES(?,?,?) ON CONFLICT DO UPDATE SET value=excluded.value", page, id, s.close(page+"/block/"+id, value)); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO changes VALUES(?,?,?,?)", page, a.Rev, now, s.close(fmt.Sprint(page, "/change/", a.Rev), raw)); err != nil {
			return err
		}
		if err = s.move(ctx, tx, page, a.Rev, m, now); err != nil {
			return err
		}
		if a.Rev > Kept {
			_, err = tx.ExecContext(ctx, "DELETE FROM changes WHERE page=? AND rev<=?", page, a.Rev-Kept)
		}
		return err
	})
}

func (s *Store) admitted(ctx context.Context, page, device string) (ok bool, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE page=? AND device=? AND removed=0)", page, device).Scan(&ok)
	return ok, err
}

func (s *Store) remove(ctx context.Context, page, device string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE devices SET removed=1 WHERE page=? AND device=?", page, device)
	return one(result, err, ErrDenied)
}

func (s *Store) know(ctx context.Context, page, writer, device string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO writers VALUES(?,?,?,0,'',0)", page, writer, device)
	return err
}

// forget drops what is known of a writer, as after a month without it.
func (s *Store) forget(ctx context.Context, page, writer string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM writers WHERE page=? AND writer=?", page, writer)
	return err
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
