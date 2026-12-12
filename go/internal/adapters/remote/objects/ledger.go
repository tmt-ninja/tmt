package objects

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// SQLite stores the exact DDL. Version 1 is shared with Rust LocalFs,
// including the spelling of the immutable-original triggers.
var schemaV1 = []string{
	`CREATE TABLE namespaces(extension TEXT NOT NULL, namespace BLOB NOT NULL CHECK(length(namespace)=32),` +
		`state TEXT NOT NULL CHECK(state IN ('open','removing','removed')),` +
		`PRIMARY KEY(extension,namespace)) WITHOUT ROWID`,
	`CREATE TABLE intents(extension TEXT NOT NULL, intent BLOB NOT NULL CHECK(length(intent)=32),` +
		`namespace BLOB NOT NULL CHECK(length(namespace)=32),` +
		`object BLOB NOT NULL CHECK(length(object)=32),payload_sha256 BLOB NOT NULL CHECK(length(payload_sha256)=32),` +
		`payload_bytes INTEGER NOT NULL CHECK(payload_bytes BETWEEN 0 AND 12582912),` +
		`binding BLOB NOT NULL CHECK(length(binding)<=2048),` +
		`adopted_ms INTEGER NOT NULL CHECK(adopted_ms>=0),` +
		`expires_ms INTEGER NOT NULL CHECK(expires_ms>=adopted_ms),` +
		`phase TEXT NOT NULL CHECK(phase IN ('staging','committing','committed','discarding','expiring','removing','unknown','discarded','expired','deleted')),` +
		`next_index INTEGER NOT NULL CHECK(next_index>=0),` +
		`received INTEGER NOT NULL CHECK(received BETWEEN 0 AND payload_bytes),` +
		`payload_charged INTEGER NOT NULL CHECK(payload_charged>=0),` +
		`entry_held INTEGER NOT NULL CHECK(entry_held IN (0,1)),` +
		`staged INTEGER NOT NULL CHECK(staged IN (0,1)),` +
		`PRIMARY KEY(extension,intent)) WITHOUT ROWID`,
	`CREATE UNIQUE INDEX intents_live_key ON intents(extension,namespace,object) WHERE phase IN ('staging','committing','committed','discarding','expiring','removing','unknown')`,
	`CREATE INDEX intents_namespace ON intents(extension,namespace)`,
	`CREATE TRIGGER intents_immutable BEFORE UPDATE OF extension,intent,namespace,object,payload_sha256,payload_bytes,binding,adopted_ms,expires_ms ON intents BEGIN SELECT RAISE(ABORT,'immutable original intent'); END`,
	`CREATE TRIGGER intents_retained BEFORE DELETE ON intents BEGIN SELECT RAISE(ABORT,'retained original intent'); END`,
	`CREATE TRIGGER namespaces_retained BEFORE DELETE ON namespaces BEGIN SELECT RAISE(ABORT,'retained namespace fence'); END`,
}

const terminal = "'discarded','expired','deleted'"

func (o operation) write(change func(*sql.Tx) error) error {
	tx, err := o.db.BeginTx(o.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (o operation) schema() error {
	return o.write(func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(o.ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version > 1 {
			return ErrUnsupported
		}
		rows, err := tx.QueryContext(o.ctx, "SELECT sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'")
		if err != nil {
			return err
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			var ddl string
			if err := rows.Scan(&ddl); err != nil {
				return err
			}
			if !slices.Contains(schemaV1, ddl) {
				return ErrUnavailable
			}
			count++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if version == 0 && count == 0 {
			for _, ddl := range schemaV1 {
				if _, err := tx.ExecContext(o.ctx, ddl); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(o.ctx, "PRAGMA user_version=1")
			return err
		}
		if count != len(schemaV1) || version != 1 {
			return ErrUnavailable
		}
		var bad bool
		err = tx.QueryRowContext(o.ctx, `SELECT EXISTS(
SELECT 1 FROM intents i LEFT JOIN namespaces n USING(extension,namespace)
WHERE n.state IS NULL OR (n.state='removed' AND phase NOT IN (`+terminal+`))
OR NOT (next_index=(received+?1-1)/?1 AND (received=payload_bytes OR received%?1=0)
AND (phase NOT IN ('committing','committed') OR received=payload_bytes)
AND CASE WHEN phase IN (`+terminal+`) THEN payload_charged=0 AND entry_held=0 AND staged=0
WHEN phase='unknown' THEN entry_held=1 AND payload_charged>=((payload_bytes+?2-1)/?2)*?2
ELSE entry_held=1 AND payload_charged=((payload_bytes+?2-1)/?2)*?2 END))`, ChunkBytes, block).Scan(&bad)
		if err != nil {
			return err
		}
		if bad {
			return ErrUnavailable
		}
		return nil
	})
}

type row struct {
	Spec
	ext, phase       string
	adopted, expires int64
	next             uint32
	received         int64
	staged           bool
}

const columns = "extension,intent,namespace,object,payload_sha256,payload_bytes,binding,adopted_ms,expires_ms,phase,next_index,received,staged"

func scan(s interface{ Scan(...any) error }) (row, error) {
	var r row
	var i, n, k, d []byte
	err := s.Scan(&r.ext, &i, &n, &k, &d, &r.Length, &r.Binding, &r.adopted, &r.expires, &r.phase, &r.next, &r.received, &r.staged)
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, ErrMissing
	}
	if err != nil {
		return row{}, err
	}
	if !ValidExtension(r.ext) || len(i) != 32 || len(n) != 32 || len(k) != 32 || len(d) != 32 {
		return row{}, ErrUnavailable
	}
	r.Intent, r.Key, r.Digest = ID(i), Key{ID(n), ID(k)}, [32]byte(d)
	return r, nil
}

func collect(rows *sql.Rows, err error) ([]row, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []row
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (o operation) fetch(q queryer, id ID) (row, error) {
	return scan(q.QueryRowContext(o.ctx, "SELECT "+columns+" FROM intents WHERE extension=? AND intent=?", o.ext, id[:]))
}

func (o operation) live(q queryer, key Key) (row, error) {
	return scan(q.QueryRowContext(o.ctx, `SELECT `+columns+` FROM intents WHERE extension=? AND namespace=? AND object=? AND phase NOT IN (`+terminal+`)`, o.ext, key.Namespace[:], key.Object[:]))
}

func (o operation) namespace(q queryer, ns ID) (string, error) {
	var state string
	err := q.QueryRowContext(o.ctx, "SELECT state FROM namespaces WHERE extension=? AND namespace=?", o.ext, ns[:]).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return state, err
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (o operation) transition(r row, to string) error {
	return changed(o.db.ExecContext(o.ctx, "UPDATE intents SET phase=? WHERE extension=? AND intent=? AND phase=?", to, o.ext, r.Intent[:], r.phase))
}

func (o operation) release(r row, to string) error {
	return changed(o.db.ExecContext(o.ctx, `UPDATE intents SET phase=?,payload_charged=0,entry_held=0,staged=0
WHERE extension=? AND intent=? AND phase=?`, to, o.ext, r.Intent[:], r.phase))
}
