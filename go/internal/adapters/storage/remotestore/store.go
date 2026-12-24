package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	_ "modernc.org/sqlite"
)

const (
	storeLeaf      = "remote.db"
	serveLeaseLeaf = "serve.lock"
	AuthorityWait  = 5 * time.Second
	portSchema     = 5
)

var (
	errRoot       = errors.New("Data root must be absolute.")
	errDirectory  = errors.New("Remote state must be an owned 0700 directory, not a symlink.")
	errFile       = errors.New("Remote state files must be owned regular 0600 files.")
	errAlreadyRun = errors.New("Remote is already serving.")
	errNoLease    = errors.New("Remote database has no lifecycle lock.")
	errPort       = errors.New("invalid remembered door port")
)

// Store owns both the SQLite connection and its Remote serving lease. Closing
// the database first prevents a successor taking the lease while it is in use.
type Store struct {
	db *sql.DB
	*serving
}

// OpenServing acquires the exclusive serve lease before opening or migrating
// remote.db. Pairing and management share this store under that same lease.
func OpenServing(ctx context.Context, dataRoot string) (*Store, error) {
	dir, path, err := openRemoteDirectory(dataRoot, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	lease, err := takeServeLease(dir, true)
	if err != nil {
		return nil, err
	}
	db, err := openServingDatabase(ctx, dir, path)
	if err != nil {
		lease.Close()
		return nil, err
	}
	return &Store{db: db, serving: &serving{lease: lease, directory: path}}, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lease == nil {
		return nil
	}
	err := errors.Join(s.closeDatabase(), s.lease.Close())
	s.lease = nil
	return err
}

func (s *Store) closeDatabase() error {
	var err error
	if s.objects != nil {
		err = s.objects.closeLocked()
	}
	return errors.Join(err, s.db.Close())
}

func openServingDatabase(ctx context.Context, dir *os.File, directory string) (*sql.DB, error) {
	db, err := openPrivateDatabase(ctx, dir, directory, storeLeaf)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func openPrivateDatabase(ctx context.Context, dir *os.File, directory, leaf string) (*sql.DB, error) {
	file, err := openPrivateFile(dir, leaf, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return nil, err
	}
	db, err := openRemoteSQLite(ctx, directory, leaf, false)
	if err != nil {
		return nil, err
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = DELETE").Scan(&mode); err != nil {
		db.Close()
		return nil, err
	}
	if mode != "delete" {
		db.Close()
		return nil, fmt.Errorf("SQLite did not enable DELETE journaling: %s", mode)
	}
	return db, nil
}

// StoppedPort reads only an existing store while holding its existing lease.
// An absent root, database, old schema or empty door_port reports no port.
func StoppedPort(ctx context.Context, dataRoot string) (port uint16, known bool, err error) {
	err = withStopped(ctx, dataRoot, true, func(db *sql.DB) (err error) {
		count, err := migrationCount(ctx, db)
		if err != nil || count < portSchema {
			return err
		}
		port, known, err = rememberedPort(ctx, db)
		return err
	})
	return port, known, err
}

// TakeEntry returns what RememberEntry kept and forgets it, while no Remote
// serves; empty is none. It creates and migrates nothing.
func TakeEntry(ctx context.Context, dataRoot string) (binding string, err error) {
	err = withStopped(ctx, dataRoot, false, func(db *sql.DB) error {
		err := db.QueryRowContext(ctx, "DELETE FROM network_entry RETURNING binding").Scan(&binding)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return binding, err
}

// withStopped opens an existing store under its existing lease. run is not
// called when there is no store.
func withStopped(ctx context.Context, dataRoot string, readOnly bool, run func(*sql.DB) error) error {
	dir, directory, err := openRemoteDirectory(dataRoot, false)
	if err != nil || dir == nil {
		return err
	}
	defer dir.Close()
	lease, err := takeServeLease(dir, false)
	if errors.Is(err, fs.ErrNotExist) {
		file, err := openPrivateFile(dir, storeLeaf, os.O_RDONLY)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		file.Close()
		return errNoLease
	}
	if err != nil {
		return err
	}
	defer lease.Close()
	file, err := openPrivateFile(dir, storeLeaf, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	db, err := openRemoteSQLite(ctx, directory, storeLeaf, readOnly)
	if err != nil {
		return err
	}
	defer db.Close()
	return run(db)
}

func (s *Store) RememberedPort(ctx context.Context) (uint16, bool, error) {
	return rememberedPort(ctx, s.db)
}

func (s *Store) RememberPort(ctx context.Context, port uint16) error {
	if port == 0 {
		return errPort
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO door_port VALUES (1, ?1)
		ON CONFLICT(singleton) DO UPDATE SET port=excluded.port`, port)
	return err
}

func rememberedPort(ctx context.Context, db *sql.DB) (uint16, bool, error) {
	var port int64
	err := db.QueryRowContext(ctx, "SELECT port FROM door_port WHERE singleton = 1").Scan(&port)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if port <= 0 || port > 65535 {
		return 0, false, errPort
	}
	return uint16(port), true, nil
}

func (s *Store) Machine(ctx context.Context) (Machine, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Machine{}, err
	}
	defer tx.Rollback()
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return Machine{}, err
	}
	return machine, tx.Commit()
}

func openRemoteSQLite(ctx context.Context, directory, leaf string, readOnly bool) (*sql.DB, error) {
	// Keep the complete admission on every replacement database/sql connection.
	query := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(" + strconv.FormatInt(AuthorityWait.Milliseconds(), 10) + ")"}}
	if !readOnly {
		query.Set("mode", "rw")
		query.Set("_txlock", "immediate")
		query.Add("_pragma", "foreign_keys(ON)")
		query.Add("_pragma", "synchronous(FULL)")
	}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: filepath.Join(directory, leaf),
		RawQuery: query.Encode()}, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func openRemoteDirectory(dataRoot string, create bool) (*os.File, string, error) {
	if !filepath.IsAbs(dataRoot) {
		return nil, "", errRoot
	}
	if create {
		if err := os.MkdirAll(dataRoot, 0700); err != nil {
			return nil, "", err
		}
	}
	root, err := filepath.EvalSymlinks(dataRoot)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	parent, err := os.Open(root)
	if err != nil {
		return nil, "", err
	}
	defer parent.Close()
	directory := filepath.Join(root, "remote")
	if create {
		switch err := os.Mkdir(directory, 0700); {
		case err == nil:
			if err := parent.Sync(); err != nil {
				return nil, "", err
			}
		case !errors.Is(err, fs.ErrExist):
			return nil, "", err
		}
	}
	dir, err := sys.OpenEntryNoFollow(parent, "remote", os.O_RDONLY, 0)
	if !create && errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", errors.Join(errDirectory, err)
	}
	if err := checkPrivateMode(dir, 0o040700); err != nil {
		dir.Close()
		return nil, "", errors.Join(errDirectory, err)
	}
	return dir, directory, nil
}

func openPrivateFile(dir *os.File, leaf string, flags int) (*os.File, error) {
	file, err := sys.OpenEntryNoFollow(dir, leaf, flags, 0600)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, errors.Join(errFile, err)
	}
	if err := checkPrivateMode(file, 0o100600); err != nil {
		file.Close()
		return nil, errors.Join(errFile, err)
	}
	return file, nil
}

var errPrivateMode = errors.New("unexpected owner, type or mode")

func checkPrivateMode(file *os.File, expected uint32) error {
	info, err := sys.FingerprintFile(file)
	if err != nil {
		return err
	}
	if info.UID != uint32(os.Geteuid()) || info.Mode&0o170777 != expected {
		return errPrivateMode
	}
	return nil
}

func takeServeLease(dir *os.File, create bool) (*os.File, error) {
	flags := os.O_RDONLY
	if create {
		flags = os.O_RDWR | os.O_CREATE
	}
	file, err := openPrivateFile(dir, serveLeaseLeaf, flags)
	if err != nil {
		return nil, err
	}
	locked, err := sys.TryLockExclusive(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if !locked {
		file.Close()
		return nil, errAlreadyRun
	}
	return file, nil
}

// WithServingDirectory protects owner socket binding against lease release.
func (s *Store) WithServingDirectory(bind func(string) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lease == nil {
		return errNoLease
	}
	return bind(s.directory)
}

// ServingDispatch returns only the committed input of an active Remote send.
// The Core child inherits the door's lease as the first ExtraFile. A separately
// opened descriptor for the same inode does not share the door's lock.
func ServingDispatch(ctx context.Context, root, id string) []byte {
	lease, err := sys.DuplicateLease(3)
	if err != nil {
		return nil
	}
	defer lease.Close()
	return servingDispatch(ctx, root, id, lease)
}

func servingDispatch(ctx context.Context, root, id string, lease *os.File) []byte {
	dir, path, err := openRemoteDirectory(root, false)
	if err != nil || dir == nil {
		return nil
	}
	defer dir.Close()
	probe, err := openPrivateFile(dir, serveLeaseLeaf, os.O_RDONLY)
	if err != nil {
		return nil
	}
	defer probe.Close()
	original, err := lease.Stat()
	if err != nil {
		return nil
	}
	expected, err := probe.Stat()
	if err != nil || !os.SameFile(original, expected) {
		return nil
	}
	// Require an existing exclusive holder before checking that it is us.
	if acquired, err := sys.TryLockShared(probe); err != nil || acquired {
		return nil
	}
	if owned, err := sys.TryLockExclusive(lease); err != nil || !owned {
		return nil
	}
	db, err := openRemoteSQLite(ctx, path, storeLeaf, true)
	if err != nil {
		return nil
	}
	defer db.Close()
	var frozen []byte
	if err := db.QueryRowContext(ctx, `SELECT frozen FROM operations
		WHERE id=?1 AND operation='dispatch.create' AND phase IN ('dispatching','uncertain')`, id).Scan(&frozen); err != nil {
		return nil
	}
	return frozen
}
