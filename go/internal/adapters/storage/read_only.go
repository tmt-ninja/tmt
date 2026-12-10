package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite/vfs"
)

var errInspectionWALChanged = errors.New("database or WAL changed during read-only inspection")

// The caller has already checked the configured database path. Without a
// WAL, immutable prevents SQLite from initializing logging sidecars.
func withExistingSQLiteReadOnly(ctx context.Context, root *os.Root, path string, waitMs uint64, read func(*sql.Tx) error) error {
	return withExistingSQLiteSnapshot(ctx, root, path, waitMs, false, func(_ *sql.Conn, tx *sql.Tx) error { return read(tx) })
}

// withExistingSQLiteSnapshot is withExistingSQLiteReadOnly with the pinned
// connection, for an online backup of the snapshot the transaction holds.
// untouched is for another program's files: SQLite opens no linked leaf, and
// a WAL no other process has open is read through the read-only VFS, since a
// stock read-only connection still writes an existing WAL and shared-memory
// index. A WAL another process has open is read with a read-only index.
func withExistingSQLiteSnapshot(ctx context.Context, root *os.Root, path string, waitMs uint64, untouched bool,
	use func(*sql.Conn, *sql.Tx) error) error {
	parameters := url.Values{"mode": {"ro"}, "_pragma": {fmt.Sprintf("busy_timeout(%d)", waitMs)}}
	name := filepath.Base(path)
	wal, err := root.Lstat(name + "-wal")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		parameters.Set("immutable", "1")
	case err != nil:
		return err
	case !wal.Mode().IsRegular():
		return errors.New("invalid database WAL file")
	default:
		shm, err := root.Lstat(name + "-shm")
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return observeWALWithoutIndex(ctx, root, name, wal, nil, parameters, use)
		case err != nil:
			return err
		case !shm.Mode().IsRegular():
			return errors.New("invalid database shared-memory index")
		case untouched:
			live, err := walConnectionOpen(root, name+"-shm")
			if err != nil {
				return err
			}
			if !live {
				return observeWALWithoutIndex(ctx, root, name, wal, shm, parameters, use)
			}
			// A live writer keeps committing, so no read would find its
			// files still. Read through SQLite's WAL protocol instead: the
			// read transaction's read lock keeps its snapshot whole while
			// the writer appends and checkpoints. readonly_shm leaves the
			// index unwritten, so this connection never recovers the WAL
			// (SQLite reports READONLY_RECOVERY), and mode=ro with
			// NO_CKPT_ON_CLOSE never checkpoints.
			parameters.Set("readonly_shm", "1")
		}
	}
	location := url.URL{Scheme: "file", Path: path, RawQuery: parameters.Encode()}
	dsn := location.String()
	if untouched {
		var err error
		if dsn, err = sqliteopen.ConfigureDSN(location, sqliteopen.Options{NoFollow: true, NoCheckpointOnClose: true}); err != nil {
			return err
		}
	}
	return readOnlySQLiteConn(ctx, dsn, use)
}

// sqliteShmLiveByte is the shared-memory index byte every open WAL
// connection holds a shared record lock on (os_unix.c UNIX_SHM_DMS: the
// 120-byte index header, then eight lock bytes).
const sqliteShmLiveByte = 128

// walConnectionOpen reports whether another process has the WAL open, so its
// index is current and its writer may commit during a read.
func walConnectionOpen(root *os.Root, shm string) (bool, error) {
	file, err := root.Open(shm)
	if err != nil {
		return false, err
	}
	// No connection of this process has the file open, so closing it
	// drops no SQLite lock.
	live, err := sys.RecordLockedElsewhere(file, sqliteShmLiveByte, 1)
	return live, errors.Join(err, file.Close())
}

// Native storage/compaction.rs::observe_pages and storage/discovery.rs read
// the WAL in a read-only connection. For an unindexed WAL use the read-only
// VFS heap index (modernc TestVFSWALReadOnlyClose) to avoid creating SHM.
// The VFS does not lock the live files, so refuse to publish a drifting read.
// shm is the existing index an untouched read leaves as it found it, or nil.
func observeWALWithoutIndex(ctx context.Context, root *os.Root, name string, wal, shm fs.FileInfo, parameters url.Values,
	use func(*sql.Conn, *sql.Tx) error) (err error) {
	main, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !main.Mode().IsRegular() {
		return errors.New("invalid inspection database file")
	}
	vfsName, handle, err := vfs.New(root.FS())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, handle.Close()) }()

	parameters.Set("vfs", vfsName)
	parameters.Add("_pragma", "locking_mode(EXCLUSIVE)")
	dsn := url.URL{Scheme: "file", Opaque: url.PathEscape(name), RawQuery: parameters.Encode()}
	if err := readOnlySQLiteConn(ctx, dsn.String(), use); err != nil {
		return err
	}
	files := []struct {
		name   string
		before fs.FileInfo
	}{{name, main}, {name + "-wal", wal}}
	if shm != nil {
		files = append(files, struct {
			name   string
			before fs.FileInfo
		}{name + "-shm", shm})
	}
	for _, file := range files {
		current, err := root.Lstat(file.name)
		if errors.Is(err, fs.ErrNotExist) {
			return errInspectionWALChanged
		}
		if err != nil {
			return err
		}
		if !os.SameFile(file.before, current) || file.before.Size() != current.Size() ||
			!file.before.ModTime().Equal(current.ModTime()) {
			return errInspectionWALChanged
		}
	}
	if shm != nil {
		return nil
	}
	if _, err := root.Lstat(name + "-shm"); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			return errInspectionWALChanged
		}
		return err
	}
	return nil
}

func readOnlySQLiteSnapshot(ctx context.Context, dsn string, read func(*sql.Tx) error) error {
	return readOnlySQLiteConn(ctx, dsn, func(_ *sql.Conn, tx *sql.Tx) error { return read(tx) })
}

func readOnlySQLiteConn(ctx context.Context, dsn string, use func(*sql.Conn, *sql.Tx) error) (err error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := use(conn, tx); err != nil {
		return err
	}
	return tx.Commit()
}
