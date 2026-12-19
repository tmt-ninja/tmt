package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type serving struct {
	mu        sync.RWMutex
	directory string
	lease     *os.File
	objects   *ObjectLedger
}

// ObjectLedger pins the separate objects.db to one live serving generation.
// The store drains its borrowers before releasing the OS lock.
type ObjectLedger struct {
	owner *serving
	db    *sql.DB
}

var ErrUnsafeObjects = errors.New("REMOTE_STATE_UNSAFE")

func (s *Store) OpenObjectLedger(ctx context.Context) (*ObjectLedger, error) {
	if s == nil || s.serving == nil {
		return nil, errNoLease
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.lease == nil {
		return nil, errNoLease
	}
	if s.objects != nil {
		return nil, errors.New("object ledger already open")
	}
	dir, err := sys.OpenReadOnlyNoFollow(s.directory)
	if err != nil {
		return nil, errors.Join(ErrUnsafeObjects, err)
	}
	defer dir.Close()
	if err := checkPrivateMode(dir, 040700); err != nil {
		return nil, errors.Join(ErrUnsafeObjects, err)
	}
	// An owned replacement directory is not covered by the held lock.
	lock, err := openPrivateFile(dir, serveLeaseLeaf, os.O_RDONLY)
	if err != nil {
		return nil, errors.Join(ErrUnsafeObjects, err)
	}
	held, heldErr := s.lease.Stat()
	current, statErr := lock.Stat()
	if err := errors.Join(heldErr, statErr, lock.Close()); err != nil || !os.SameFile(held, current) {
		return nil, errors.Join(ErrUnsafeObjects, err)
	}
	if err := checkObjectFiles(dir); err != nil {
		return nil, err
	}
	db, err := openPrivateDatabase(ctx, dir, s.directory, "objects.db")
	if err != nil {
		return nil, err
	}
	s.objects = &ObjectLedger{owner: s.serving, db: db}
	return s.objects, nil
}

func checkObjectFiles(dir *os.File) error {
	// Reject WAL state before SQLite can inspect it. Only a private, unaliased
	// rollback journal is eligible for recovery.
	for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
		file, err := openPrivateFile(dir, "objects.db"+suffix, os.O_RDONLY)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return errors.Join(ErrUnsafeObjects, err)
		}
		links, _, err := sys.FileAllocation(file)
		if err = errors.Join(err, file.Close()); err != nil || links != 1 || suffix == "-wal" || suffix == "-shm" {
			return errors.Join(ErrUnsafeObjects, err)
		}
	}
	return nil
}

// Use lends the database and its own data root only for the operation.
func (l *ObjectLedger) Use(f func(*sql.DB, string) error) error {
	if l == nil || l.owner == nil {
		return errNoLease
	}
	l.owner.mu.RLock()
	defer l.owner.mu.RUnlock()
	if l.owner.objects != l {
		return errNoLease
	}
	return f(l.db, filepath.Dir(l.owner.directory))
}

func (l *ObjectLedger) Close() error {
	l.owner.mu.Lock()
	defer l.owner.mu.Unlock()
	return l.closeLocked()
}

func (l *ObjectLedger) closeLocked() error {
	if l.owner.objects != l {
		return nil
	}
	l.owner.objects = nil
	return l.db.Close()
}
