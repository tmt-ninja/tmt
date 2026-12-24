package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/schemacopy"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// The change itself needs some room beside the copy.
	migrationRoom = 64 << 20
	migrationTurn = time.Minute
)

// migrateStore brings the store at path to schema version last. It first keeps
// a copy of an existing one: without the copy nothing is changed. One program
// does all steps, so nobody copies a store that is between two versions.
func migrateStore(ctx context.Context, conn *sql.Conn, path string, last int, available func(string) (uint64, error)) error {
	current, err := recordedThrough(ctx, conn)
	if err != nil || current >= last {
		return err
	}
	if current == 0 {
		return migrateThrough(ctx, conn, last)
	}
	turn, err := waitForMigrationTurn(ctx, path)
	if err != nil {
		return err
	}
	defer turn.Close()
	taken := -1
	err = migrateCopied(ctx, conn, last, func(version int) error {
		if err := checkCopyRoom(path, available); err != nil {
			return err
		}
		if err := schemacopy.Take(ctx, path, uint32(version)); err != nil {
			return &CopyError{cause: err}
		}
		taken = version
		return nil
	})
	if err == nil && taken >= 0 {
		schemacopy.Tidy(path, uint32(taken))
	}
	return err
}

func waitForMigrationTurn(ctx context.Context, path string) (*os.File, error) {
	lock, err := openHookLock(path + ".migrate.lock")
	if err != nil {
		return nil, fmt.Errorf("open the migration lock: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, migrationTurn)
	defer cancel()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		acquired, err := sys.TryLockExclusive(lock)
		if err != nil {
			return nil, errors.Join(err, lock.Close())
		}
		if acquired {
			return lock, nil
		}
		select {
		case <-poll.C:
		case <-ctx.Done():
			return nil, &BusyError{cause: errors.Join(ctx.Err(), lock.Close())}
		}
	}
}

func checkCopyRoom(path string, available func(string) (uint64, error)) error {
	var needed uint64 = migrationRoom
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return &CopyError{cause: err}
		}
		needed += uint64(info.Size())
	}
	free, err := available(filepath.Dir(path))
	if err != nil {
		return &CopyError{cause: err}
	}
	if free < needed {
		return &CopyError{cause: fmt.Errorf("the disk has %d MB free and %d MB are needed", free>>20, (needed+1<<20-1)>>20),
			next: "Free some space on this disk"}
	}
	return nil
}

// CopyError stops a schema change before it starts.
type CopyError struct {
	cause error
	next  string
}

func (e *CopyError) Error() string {
	next := e.next
	if next == "" {
		next = "Remove the cause"
	}
	return fmt.Sprintf("%s could not save a copy of %s before updating it: %v. Nothing was changed, and the version used before still opens it. %s, then run the command again.",
		flavor.Binary, flavor.DatabaseName, e.cause, next)
}

func (e *CopyError) Unwrap() error { return e.cause }

// NewerStoreError is a store that a newer version has updated.
type NewerStoreError struct {
	Version int
	Copy    string // The newest copy that this version opens, if there is one.
	path    string
	cause   error
}

func (e *NewerStoreError) Error() string {
	name := filepath.Base(e.path)
	message := fmt.Sprintf("A newer %s has updated %s to store version %d; this one reads up to %d. Run %s upgrade to use it.",
		flavor.Binary, name, e.Version, SchemaVersion, flavor.Binary)
	if e.Copy == "" {
		return message
	}
	// Agents read this too, so it names no step that replaces the store.
	return message + fmt.Sprintf(" A copy from before that update is kept (%s). Going back to it loses everything since, so only the user decides that: see %s storage --help.",
		filepath.Base(e.Copy), flavor.Binary)
}

func (e *NewerStoreError) Unwrap() error { return e.cause }

// withWayBack names in a newer store's error the copy that this version opens.
func withWayBack(err error, path string) error {
	var newer newerSchemaError
	if !errors.As(err, &newer) {
		return err
	}
	fault := &NewerStoreError{Version: newer.version, path: path, cause: err}
	for _, kept := range schemacopy.List(path) {
		if int(kept.Version) <= SchemaVersion {
			fault.Copy = filepath.Join(filepath.Dir(path), kept.Name)
			break
		}
	}
	return fault
}

// UpdateProblem is what a person has to know when a store could not be opened
// because of its version: what did not happen, why, and the next step.
func UpdateProblem(err error) (string, bool) {
	var newer *NewerStoreError
	if errors.As(err, &newer) {
		return newer.Error(), true
	}
	var copied *CopyError
	if errors.As(err, &copied) {
		return copied.Error(), true
	}
	return "", false
}
