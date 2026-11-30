package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type CompactionStatus string

const (
	CompactionAbsent    CompactionStatus = "absent"
	CompactionCurrent   CompactionStatus = "current"
	CompactionCompacted CompactionStatus = "compacted"
	CompactionInUse     CompactionStatus = "in-use"
	CompactionRefused   CompactionStatus = "refused"
)

type Compaction struct {
	Status      CompactionStatus
	Reason      string
	BytesBefore uint64
	BytesAfter  uint64
}

// CompactDatabase switches an existing Core database to incremental
// auto-vacuum. It mirrors native storage/compaction.rs and never migrates.
func CompactDatabase(ctx context.Context, root home.Root) (Compaction, error) {
	return compactDatabase(ctx, root, sys.AvailableFilesystemBytes)
}

func compactDatabase(ctx context.Context, root home.Root, available func(string) (uint64, error)) (result Compaction, err error) {
	if !filepath.IsAbs(root.Dir) || filepath.Clean(root.Database) != filepath.Join(root.Dir, home.DatabaseName) {
		return Compaction{}, errors.New("invalid tmt-go database path")
	}
	if err := ctx.Err(); err != nil {
		return Compaction{}, err
	}
	info, err := os.Stat(root.Database)
	if errors.Is(err, fs.ErrNotExist) {
		return Compaction{Status: CompactionAbsent}, nil
	}
	if err != nil {
		return Compaction{}, err
	}
	if !info.Mode().IsRegular() {
		return Compaction{Status: CompactionRefused, Reason: "the database path is not a regular file"}, nil
	}

	var gate *trialBackupGate
	if root.TrialNative {
		gate, err = newTrialBackupGate(root.Database, requireCaptureSchema)
		if err != nil {
			return Compaction{}, err
		}
	}
	dsn, err := compactionDSN(root)
	if err != nil {
		return Compaction{}, err
	}
	db, err := openSQLitePool(dsn)
	if err != nil {
		return Compaction{}, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return Compaction{}, err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	return compactOpenDatabase(ctx, root, conn, gate, available)
}

func compactionDSN(root home.Root) (string, error) {
	dsn := url.URL{Scheme: "file", Path: root.Database, RawQuery: "mode=rw&_pragma=busy_timeout(0)"}
	if root.TrialNative {
		return trialCompactionDSN(dsn)
	}
	return sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoCheckpointOnClose: true})
}

func trialCompactionDSN(dsn url.URL) (string, error) {
	return sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true, NoCheckpointOnClose: true})
}

func compactOpenDatabase(ctx context.Context, root home.Root, conn *sql.Conn, gate *trialBackupGate, available func(string) (uint64, error)) (Compaction, error) {
	before, err := readDatabasePages(conn.QueryRowContext(ctx, databasePagesQuery))
	if err != nil {
		return compactionFailure(err)
	}
	if before.AutoVacuum == AutoVacuumIncremental {
		return Compaction{Status: CompactionCurrent}, nil
	}
	occupiedBefore, err := compactionOccupiedBytes(root.Database)
	if err != nil {
		return Compaction{}, err
	}
	free, err := available(root.Dir)
	if err != nil {
		return Compaction{}, err
	}
	needed := occupiedBefore + min(occupiedBefore, math.MaxUint64-occupiedBefore)
	if free < needed {
		reason := fmt.Sprintf("compaction needs %d free bytes on the filesystem of %s and %d are available", needed, root.Dir, free)
		return Compaction{Status: CompactionRefused, Reason: reason}, nil
	}
	if gate != nil {
		if err := authorizeTrialCompaction(ctx, conn, gate); err != nil {
			return Compaction{}, err
		}
	}

	// VACUUM takes its own write lock. The immediate probe ends first
	// because SQLite will not vacuum inside an open transaction.
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE; COMMIT;"); err != nil {
		return compactionFailure(err)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
		return Compaction{}, err
	}
	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		return compactionFailure(err)
	}
	// A remaining reader can defer truncation. The busy column is an
	// observation of that snapshot, rather than a command error.
	var busy, inLog, checkpointed int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &inLog, &checkpointed); err != nil {
		return Compaction{}, err
	}
	after, err := readDatabasePages(conn.QueryRowContext(ctx, databasePagesQuery))
	if err != nil {
		return Compaction{}, err
	}
	if after.AutoVacuum != AutoVacuumIncremental {
		return Compaction{Status: CompactionRefused, Reason: fmt.Sprintf("SQLite kept auto_vacuum at %s", after.AutoVacuum)}, nil
	}
	occupiedAfter, err := compactionOccupiedBytes(root.Database)
	if err != nil {
		return Compaction{}, err
	}
	return Compaction{Status: CompactionCompacted, BytesBefore: occupiedBefore, BytesAfter: occupiedAfter}, nil
}

func authorizeTrialCompaction(ctx context.Context, conn *sql.Conn, gate *trialBackupGate) error {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := gate.validate(ctx, tx); err != nil {
		return err
	}
	if err := requireTrialWAL(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := gate.ensure(ctx, conn); err != nil {
		return fmt.Errorf("trial compaction requires a daily SQLite backup: %w", err)
	}
	return gate.checkSource()
}

func compactionOccupiedBytes(path string) (uint64, error) {
	main, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	wal, err := os.Stat(path + "-wal")
	if errors.Is(err, fs.ErrNotExist) {
		return uint64(main.Size()), nil
	}
	if err != nil {
		return 0, err
	}
	return uint64(main.Size()) + uint64(wal.Size()), nil
}

func compactionFailure(err error) (Compaction, error) {
	if isBusy(err) {
		return Compaction{Status: CompactionInUse}, nil
	}
	var failure *sqlite.Error
	if errors.As(err, &failure) && failure.Code()&0xff == sqlite3.SQLITE_NOTADB {
		return Compaction{Status: CompactionRefused, Reason: "the file is not a SQLite database"}, nil
	}
	return Compaction{}, err
}
