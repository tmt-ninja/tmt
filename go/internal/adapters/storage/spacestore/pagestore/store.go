// Package pagestore keeps Colab's pages of blocks as they are now, beside
// space.db: one sealed row for each part of a page, its last changes, and for
// seven days what left it. The key lies outside the data folder.
package pagestore

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// DatabaseName is the store's file in the space's folder.
const DatabaseName = "pages.db"

// BoardsName is the file of the whiteboards. It is a store of the same kind,
// where a board is a page and each thing on it a part. It has its own file, as
// boards stay when the owner turns the page store off.
const BoardsName = "boards.db"

const schemaVersion = 2

// migrations bring a store from a version, counted from 1, to the next. The
// tables come out as schema.sql makes them.
var migrations = []string{
	// 2: who deleted a block or replaced a text.
	"ALTER TABLE trash ADD COLUMN who BLOB;ALTER TABLE versions ADD COLUMN who BLOB;",
}

// FastForTests leaves out waiting for the disk. Only tests set it.
var FastForTests bool

//go:embed schema.sql
var schema string

// Store is the open page store of one space. Its process holds the space's
// serve lock.
type Store struct {
	db    *sql.DB
	path  string
	space string
	file  KeyFile
	keys  *keys
	saves pagerecord.Together[save]
	// shared says that the other store is there, whose key is never replaced.
	shared bool
	// boards says that this is boards.db, which also has files.
	boards bool
	// guests says that the store has the tables of guests.go.
	guests atomic.Bool
	// addresses says that the store is a share service's.
	addresses atomic.Bool
	// kept says that the store has the marks of kept.go.
	kept atomic.Bool
	// expired counts the times that versions may have gone but for their limit.
	expired atomic.Uint64
}

// Open opens the space's page store, or makes it with a new key. While there
// are pages, a key that is missing or wrong is refused and never replaced.
func Open(ctx context.Context, root, space string, file KeyFile) (*Store, error) {
	return open(ctx, root, space, file, DatabaseName, BoardsName)
}

// OpenBoards opens the space's whiteboards, or makes their file.
func OpenBoards(ctx context.Context, root, space string, file KeyFile) (*Store, error) {
	return open(ctx, root, space, file, BoardsName, DatabaseName)
}

// AnyStore says whether the space has one of the two stores. Then its key is
// never replaced.
func AnyStore(root string) (bool, error) {
	pages, err := there(filepath.Join(root, "colab", DatabaseName))
	boards, other := there(filepath.Join(root, "colab", BoardsName))
	return pages || boards, errors.Join(err, other)
}

func there(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// open opens one of the two stores. The other one has the same key.
func open(ctx context.Context, root, space string, file KeyFile, name, other string) (_ *Store, err error) {
	files := []string{name, name + "-wal", name + "-shm"}
	layout, err := extstate.OpenLayout(root, "colab", files)
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	for i, name := range files {
		info, err := os.Lstat(filepath.Join(layout.Directory, name))
		if errors.Is(err, os.ErrNotExist) {
			if i > 0 {
				continue
			}
			made, err := sys.OpenEntryNoFollow(dir, name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return nil, err
			}
			if err = errors.Join(made.Sync(), made.Close(), dir.Sync()); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if !privateFile(info) {
			return nil, fmt.Errorf("%s must be a regular file of yours with mode 0600", name)
		}
	}
	s := &Store{path: filepath.Join(layout.Directory, files[0]), space: space, file: file, boards: name == BoardsName}
	if s.shared, err = there(filepath.Join(layout.Directory, other)); err != nil {
		return nil, err
	}
	if s.db, err = openPageStore(s.path, s.boards); err != nil {
		return nil, err
	}
	if err = s.migrate(ctx); err == nil {
		err = errors.Join(s.unlock(ctx), s.findGuests(ctx), s.findAddresses(ctx), s.findKept(ctx))
	}
	if err != nil {
		return nil, errors.Join(err, s.db.Close())
	}
	return s, nil
}

// openPageStore keeps one connection. A commit returns once the disk has it,
// also on a Mac, where that takes fullfsync. Deleted rows are overwritten.
// With steps, a new file can give room back in small steps, see shrink.
func openPageStore(path string, steps bool) (*sql.DB, error) {
	pragmas := []string{"busy_timeout(5000)", "journal_mode(WAL)", "secure_delete(ON)", "synchronous(FULL)", "fullfsync(ON)", "checkpoint_fullfsync(ON)"}
	if steps {
		pragmas = append([]string{"auto_vacuum(INCREMENTAL)"}, pragmas...) // only before anything is in the file
	}
	if FastForTests {
		pragmas = append(pragmas, "synchronous(OFF)")
	}
	query := url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": pragmas}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err == nil {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	}
	return db, err
}

func (s *Store) migrate(ctx context.Context) error {
	return s.alone(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version == schemaVersion {
			return err
		}
		change := schema
		if s.boards {
			change += filesSchema
		}
		switch {
		case version < 0 || version > schemaVersion:
			return errors.New("the Colab page store was saved by a newer Colab; run tmt upgrade to open it")
		case version > 0:
			change = strings.Join(migrations[version-1:], "")
		}
		_, err := tx.ExecContext(ctx, change+"PRAGMA user_version="+strconv.Itoa(schemaVersion))
		return err
	})
}

// Close waits for work that was cut off to give its connection back. The last
// one to close moves the log into the store, so one file is left.
func (s *Store) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if last, err := s.db.Conn(ctx); err == nil {
		_ = last.Close()
	}
	return s.db.Close()
}

// KeyPath names the key's file, for people. Nothing else of it is ever shown.
func (s *Store) KeyPath() string { return s.file.Path }

const proofText = "this key opens the store"

// unlock finds the store's key and checks it against the store.
func (s *Store) unlock(ctx context.Context) error {
	var sealed []byte
	var pages bool
	if err := s.db.QueryRowContext(ctx, "SELECT (SELECT sealed FROM store),EXISTS(SELECT 1 FROM pages)").Scan(&sealed, &pages); err != nil {
		return err
	}
	key, err := s.file.read("")
	if errors.Is(err, os.ErrNotExist) && !s.file.Given && !pages && !s.shared {
		key, sealed = newKey(), nil
		err = s.file.write("", key)
	}
	if errors.Is(err, os.ErrNotExist) {
		return &KeyError{Path: s.file.Path, Reason: "is missing", Err: err}
	}
	if err != nil {
		return err
	}
	if s.keys, err = newKeys(key); err != nil {
		return err
	}
	if sealed == nil || s.opens(s.keys, sealed) {
		if sealed == nil {
			_, err = s.db.ExecContext(ctx, "INSERT INTO store VALUES(1,?,0,0) ON CONFLICT DO UPDATE SET sealed=excluded.sealed", s.proof(s.keys))
		}
		return errors.Join(err, s.dropNext())
	}
	// A change of the key that stopped before its last step.
	if next, err := s.file.read(nextKey); err == nil {
		if s.keys, err = newKeys(next); err == nil && s.opens(s.keys, sealed) {
			return s.file.adopt()
		}
	}
	if !pages && !s.file.Given {
		s.keys, _ = newKeys(key)
		_, err = s.db.ExecContext(ctx, "UPDATE store SET sealed=?", s.proof(s.keys))
		return err
	}
	return &KeyError{Path: s.file.Path, Reason: "belongs to another store", Err: ErrSealed}
}

func (s *Store) proof(k *keys) []byte { return k.seal([]byte(proofText), "store", s.space) }
func (s *Store) opens(k *keys, sealed []byte) bool {
	_, err := k.open(sealed, "store", s.space)
	return err == nil
}

// dropNext removes a prepared key that was never used.
func (s *Store) dropNext() error {
	if s.file.Given {
		return nil
	}
	dir, err := s.file.folder()
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = sys.UnlinkEntry(dir, filepath.Base(s.file.Path)+nextKey, false); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// ChangeKey seals the page keys with a new key. The old file goes only after
// the store has changed, so a crash leaves one key that works. It seals only
// this store, so it refuses while the other one is there, with the same key.
func (s *Store) ChangeKey(ctx context.Context) error {
	if s.file.Given {
		return &KeyError{Path: s.file.Path, Reason: "is handed in, so it is changed where it comes from"}
	}
	other := BoardsName
	if s.boards {
		other = DatabaseName
	}
	if shared, err := there(filepath.Join(filepath.Dir(s.path), other)); err != nil {
		return err
	} else if shared {
		return &KeyError{Path: s.file.Path, Reason: "also opens " + other + ", so it is not changed for one of them"}
	}
	key := newKey()
	next, err := newKeys(key)
	if err != nil {
		return err
	}
	if err = errors.Join(s.dropNext(), s.file.write(nextKey, key)); err != nil {
		return err
	}
	if err = s.alone(ctx, func(tx *sql.Tx) error { return s.reseal(ctx, tx, next) }); err != nil {
		return err
	}
	s.keys = next
	return s.file.adopt()
}

func (s *Store) reseal(ctx context.Context, tx *sql.Tx, next *keys) error {
	sealed := map[string][]byte{}
	err := each(ctx, tx, func(rows *sql.Rows) error {
		var page string
		var key []byte
		err := rows.Scan(&page, &key)
		if err == nil {
			key, err = s.keys.open(key, "key", page)
		}
		if err == nil {
			sealed[page] = next.seal(key, "key", page)
		}
		return err
	}, "SELECT page,key FROM pages")
	if err != nil {
		return err
	}
	for page, key := range sealed {
		if _, err = tx.ExecContext(ctx, "UPDATE pages SET key=? WHERE page=?", key, page); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE store SET sealed=?", s.proof(next))
	return err
}

// Hold keeps the store as it is now, to copy it while people go on typing, and
// names the key file that opens it. Without that key a copy is worth nothing,
// so none is made.
func (s *Store) Hold(ctx context.Context) (*sqliteopen.Moment, KeyFile, error) {
	held, err := s.file.read("")
	if err != nil {
		return nil, s.file, &KeyError{Path: s.file.Path, Reason: "cannot be read, so a backup would not be complete", Err: err}
	}
	k, err := newKeys(held)
	if err != nil {
		return nil, s.file, err
	}
	var sealed []byte
	if err = s.db.QueryRowContext(ctx, "SELECT sealed FROM store").Scan(&sealed); err != nil {
		return nil, s.file, err
	}
	if !s.opens(k, sealed) {
		return nil, s.file, &KeyError{Path: s.file.Path, Reason: "does not open this store, so a backup would not be complete", Err: ErrSealed}
	}
	m, err := sqliteopen.Hold(ctx, s.path)
	return m, s.file, err
}

// save is one piece of work that waits for the disk.
type save struct {
	do  func(*sql.Tx) error
	err error
}

// alone runs work in its own transaction.
func (s *Store) alone(ctx context.Context, do func(*sql.Tx) error) error {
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

// write runs work in a transaction and returns once the disk has it. Pages
// that save at the same time share one transaction, and one wait.
func (s *Store) write(ctx context.Context, do func(context.Context, *sql.Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // others may share it, and half a save is none
	work := &save{do: func(tx *sql.Tx) error { return do(ctx, tx) }}
	s.saves.Do(work, func(all []*save) {
		if len(all) == 1 {
			work.err = s.alone(ctx, work.do)
			return
		}
		err := s.alone(ctx, func(tx *sql.Tx) error {
			for _, w := range all {
				if _, err := tx.ExecContext(ctx, "SAVEPOINT one"); err != nil {
					return err
				}
				end := "RELEASE one"
				if w.err = w.do(tx); w.err != nil {
					end = "ROLLBACK TO one; RELEASE one"
				}
				if _, err := tx.ExecContext(ctx, end); err != nil {
					return err
				}
			}
			return nil
		})
		for _, w := range all {
			if err != nil && w.err == nil {
				w.err = err
			}
		}
	})
	return work.err
}

func each(ctx context.Context, tx *sql.Tx, row func(*sql.Rows) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = row(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func one(result sql.Result, err, otherwise error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(otherwise, err)
	}
	return nil
}
