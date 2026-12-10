package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrImportExists refuses to overwrite a Go store without replace.
var ErrImportExists = errors.New("the tmt-go root already has a store")

// ErrImportBusy reports a Go store another process holds open.
var ErrImportBusy = errors.New("another process holds the tmt-go store")

// ImportSchemaError reports a native store or hook queue at another schema.
type ImportSchemaError struct {
	File   string
	Native int
	Go     int
}

func (e *ImportSchemaError) Error() string {
	relation := "older"
	if e.Native > e.Go {
		relation = "newer"
	}
	return fmt.Sprintf("the native %s is at schema %d, %s than this tmt-go's %d; import-native needs the same schema, so wait for the tmt-go release that matches native", e.File, e.Native, relation, e.Go)
}

// ImportFile is one copied database.
type ImportFile struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Bytes       int64  `json:"bytes"`
	// Kept names the former Go file kept beside it by a replace.
	Kept string `json:"kept,omitempty"`
}

// ImportResult reports a completed import.
type ImportResult struct {
	Source        string     `json:"source"`
	Destination   string     `json:"destination"`
	SchemaVersion int        `json:"schemaVersion"`
	Store         ImportFile `json:"store"`
	HookQueue     ImportFile `json:"hookQueue"`
	Identities    int64      `json:"identities"`
	Requests      int64      `json:"requests"`
	Replaced      bool       `json:"replaced"`
}

type importSource struct {
	name     string
	info     fs.FileInfo
	validate func(context.Context, *sql.Tx) error
	finish   func(context.Context, driver.Conn) error
}

// ImportNativeStore copies a native root's store and hook queue into dest,
// the isolated tmt-go root, through SQLite's online backup API. It opens the
// source read-only and creates nothing there; nothing else is copied.
func ImportNativeStore(ctx context.Context, source string, dest home.Root, replace bool, now time.Time) (ImportResult, error) {
	if flavor.NativeCompatible {
		return ImportResult{}, errors.New("import-native is for the isolated tmt-go build; this build already reads the native root")
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(dest.Dir) || !home.IsDatabaseOf(dest.Dir, dest.Database) {
		return ImportResult{}, errors.New("invalid import paths")
	}
	src, err := os.OpenRoot(source)
	if err != nil {
		return ImportResult{}, fmt.Errorf("open the native root: %w", err)
	}
	defer src.Close()
	store, err := importSourceFile(src, home.FormerDatabaseName, "tmt.db")
	if err != nil {
		return ImportResult{}, err
	}
	queue, err := importSourceFile(src, "", hookQueueFilename)
	if err != nil {
		return ImportResult{}, err
	}
	result := ImportResult{Source: source, Destination: dest.Dir, SchemaVersion: SchemaVersion}
	store.validate = func(ctx context.Context, tx *sql.Tx) error {
		if err := requireImportStoreSchema(ctx, tx); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM identities").Scan(&result.Identities); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT count(*) FROM request_attempts").Scan(&result.Requests)
	}
	store.finish = walCopy
	queue.validate = requireImportHookSchema
	queue.finish = walCopy

	if err := os.MkdirAll(dest.Dir, 0o700); err != nil {
		return ImportResult{}, err
	}
	dst, err := os.OpenRoot(dest.Dir)
	if err != nil {
		return ImportResult{}, err
	}
	defer dst.Close()
	targets := []string{filepath.Base(dest.Database), hookQueueFilename}
	existing := false
	for _, name := range targets {
		info, err := dst.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return ImportResult{}, err
		case !info.Mode().IsRegular():
			return ImportResult{}, fmt.Errorf("%s in the tmt-go root is not a regular file", name)
		default:
			existing = true
		}
	}
	if existing && !replace {
		return ImportResult{}, ErrImportExists
	}

	staged := make([]string, len(targets))
	defer func() {
		for _, name := range staged {
			if name != "" {
				_ = dst.Remove(name)
			}
		}
	}()
	for i, file := range []*importSource{store, queue} {
		staged[i], err = stageSettledImport(ctx, src, dst, file)
		if err != nil {
			return ImportResult{}, err
		}
	}

	var fences []*sql.DB
	closeFences := func() error {
		var err error
		for _, fence := range fences {
			err = errors.Join(err, fence.Close())
		}
		fences = nil
		return err
	}
	defer closeFences()
	if existing {
		fences, err = fenceImportTargets(ctx, dst, targets)
		if err != nil {
			return ImportResult{}, err
		}
	}
	stamp := now.UTC().Format("20060102T150405Z")
	files := []*ImportFile{&result.Store, &result.HookQueue}
	for i, name := range targets {
		file := files[i]
		file.Source = filepath.Join(source, []*importSource{store, queue}[i].name)
		file.Destination = filepath.Join(dest.Dir, name)
		if _, err := dst.Lstat(name); err == nil {
			kept := name + ".before-import-" + stamp + ".sqlite"
			// Link refuses an existing name and keeps the old inode whole.
			if err := dst.Link(name, kept); err != nil {
				return ImportResult{}, err
			}
			file.Kept = filepath.Join(dest.Dir, kept)
			result.Replaced = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return ImportResult{}, err
		}
		if err := dst.Rename(staged[i], name); err != nil {
			return ImportResult{}, err
		}
		staged[i] = ""
		info, err := dst.Lstat(name)
		if err != nil {
			return ImportResult{}, err
		}
		file.Bytes = info.Size()
	}
	// The fences' rollback journals end with their connections; one left
	// beside a swapped-in file would belong to the kept one.
	if err := closeFences(); err != nil {
		return ImportResult{}, err
	}
	for _, name := range targets {
		if _, err := dst.Lstat(name + "-journal"); !errors.Is(err, fs.ErrNotExist) {
			return ImportResult{}, errors.Join(fmt.Errorf("%s has a leftover journal", name), err)
		}
	}
	return result, syncTrialBackupDirectory(dst)
}

// importSourceFile picks current, else former when only it exists (native
// config/paths.rs database_in), and admits a user-owned regular file and
// sidecars without following a link.
func importSourceFile(src *os.Root, former, current string) (*importSource, error) {
	name := current
	info, err := src.Lstat(current)
	if errors.Is(err, fs.ErrNotExist) && former != "" {
		if formerInfo, formerErr := src.Lstat(former); formerErr == nil {
			name, info, err = former, formerInfo, nil
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the native root has no %s", current)
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return nil, fmt.Errorf("the native %s must be a regular file you own", name)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar, err := src.Lstat(name + suffix)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !sidecar.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(sidecar) {
			return nil, fmt.Errorf("the native %s must be a regular file you own", name+suffix)
		}
	}
	return &importSource{name: name, info: info}, nil
}

func requireImportStoreSchema(ctx context.Context, tx *sql.Tx) error {
	if err := validateHistoryTable(ctx, tx); err != nil {
		return err
	}
	version, err := validateHistory(ctx, tx)
	var newer newerSchemaError
	if errors.As(err, &newer) {
		return &ImportSchemaError{File: "store", Native: newer.version, Go: SchemaVersion}
	}
	if err != nil {
		return err
	}
	if version != SchemaVersion {
		return &ImportSchemaError{File: "store", Native: version, Go: SchemaVersion}
	}
	return nil
}

func requireImportHookSchema(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version != hookQueueVersion {
		return &ImportSchemaError{File: "hook queue", Native: version, Go: hookQueueVersion}
	}
	return validateHookCatalog(ctx, tx, false)
}

// importReadAttempts bounds the reads of a source that failed for a
// passing reason: files that moved while no native had them open (native
// starting or exiting), a lock, or a WAL only native may recover.
const importReadAttempts = 5

// stageSettledImport repeats the whole snapshot and copy after such a
// failure, after a short growing pause, and removes each abandoned copy
// before the next read. A live native's commits are no such failure: its
// WAL is read through SQLite's read locks (withExistingSQLiteSnapshot).
func stageSettledImport(ctx context.Context, src, dst *os.Root, file *importSource) (string, error) {
	for attempt := 1; ; attempt++ {
		tmp, err := stageImport(ctx, src, dst, file)
		if err == nil {
			return tmp, nil
		}
		if tmp != "" {
			err = errors.Join(err, removeAbandonedImport(dst, tmp))
		}
		recovery := importNeedsWALRecovery(err)
		// A short read is the read-only VFS meeting a WAL that a native,
		// starting or exiting, truncated under it: the files moved.
		changed := errors.Is(err, errInspectionWALChanged) || importSQLiteCode(err) == sqlite3.SQLITE_IOERR_SHORT_READ
		if !changed && !isBusy(err) && !recovery {
			if importSQLiteCode(err)&0xff == sqlite3.SQLITE_IOERR {
				return "", fmt.Errorf("copying the native %s failed with a disk I/O error (SQLite %d); check the disk and retry", file.name, importSQLiteCode(err))
			}
			return "", err
		}
		if attempt == importReadAttempts {
			switch {
			case recovery:
				return "", fmt.Errorf("the native %s WAL needs a recovery only native may run; run any native tmt command, then retry", file.name)
			case isBusy(err):
				return "", fmt.Errorf("the native %s stayed locked during %d reads; retry in a moment", file.name, attempt)
			}
			return "", fmt.Errorf("the native %s kept changing during %d reads; retry when native tmt is idle", file.name, attempt)
		}
		pause := time.NewTimer(time.Duration(attempt) * 100 * time.Millisecond)
		select {
		case <-ctx.Done():
			pause.Stop()
			return "", ctx.Err()
		case <-pause.C:
		}
	}
}

// importNeedsWALRecovery reports a live WAL index a read-only index cannot
// use: SQLite leaves its recovery to a writer.
func importNeedsWALRecovery(err error) bool {
	code := importSQLiteCode(err)
	return code == sqlite3.SQLITE_READONLY_RECOVERY || code == sqlite3.SQLITE_READONLY_CANTINIT
}

// importSQLiteCode is err's extended SQLite result code, or 0.
func importSQLiteCode(err error) int {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return 0
	}
	return failure.Code()
}

func removeAbandonedImport(dst *os.Root, tmp string) error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := dst.Remove(tmp + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// importDuringRead lets a test change the source while a snapshot is open.
var importDuringRead func(name string)

// stageImport copies one source into a private temporary file in dst and
// validates the copy before the caller renames it into place.
func stageImport(ctx context.Context, src, dst *os.Root, file *importSource) (string, error) {
	tmp := fmt.Sprintf(".%s.import-%s.tmp", file.name, rand.Text())
	created, err := dst.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	if err := created.Close(); err != nil {
		return tmp, err
	}
	path := filepath.Join(src.Name(), file.name)
	err = withExistingSQLiteSnapshot(ctx, src, path, 1000, true, func(conn *sql.Conn, tx *sql.Tx) error {
		if err := file.validate(ctx, tx); err != nil {
			return err
		}
		if err := onlineBackup(ctx, conn, filepath.Join(dst.Name(), tmp), file.finish); err != nil {
			return err
		}
		if importDuringRead != nil {
			importDuringRead(file.name)
		}
		return nil
	})
	if err != nil {
		return tmp, err
	}
	if after, err := src.Lstat(file.name); err != nil || !os.SameFile(file.info, after) {
		return tmp, errors.Join(fmt.Errorf("the native %s changed during the copy", file.name), err)
	}
	return tmp, validateImport(ctx, dst, tmp, file.validate)
}

// walCopy leaves the copy in WAL mode, as Go opens its store and hook queue.
// Closing the backup connection checkpoints and removes the sidecars.
func walCopy(ctx context.Context, target driver.Conn) error {
	query, ok := target.(driver.QueryerContext)
	if !ok {
		return errors.New("SQLite backup connection has no query API")
	}
	rows, err := query.QueryContext(ctx, "PRAGMA journal_mode=WAL", nil)
	if err != nil {
		return err
	}
	var values [1]driver.Value
	err = rows.Next(values[:])
	if err == nil && values[0] != "wal" {
		err = errors.New("the SQLite copy could not enter WAL mode")
	}
	return errors.Join(err, rows.Close())
}

func validateImport(ctx context.Context, dst *os.Root, name string, validate func(context.Context, *sql.Tx) error) error {
	info, err := dst.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || !sys.FileOwnedByEffectiveUser(info) {
		return errors.New("the copy must be a private regular file")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := dst.Lstat(name + suffix); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(errors.New("the copy must be a standalone SQLite file"), err)
		}
	}
	dsn := url.URL{Scheme: "file", Path: filepath.Join(dst.Name(), name), RawQuery: "mode=ro&immutable=1"}
	path, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return err
	}
	return readOnlySQLiteSnapshot(ctx, path, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "PRAGMA integrity_check")
		if err != nil {
			return err
		}
		var problems []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				return errors.Join(err, rows.Close())
			}
			problems = append(problems, line)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if len(problems) != 1 || problems[0] != "ok" {
			return fmt.Errorf("the copy failed SQLite integrity_check: %s", strings.Join(problems, "; "))
		}
		return validate(ctx, tx)
	})
}

// fenceImportTargets holds each existing Go file as database_rename's fence
// does: exclusive locking, a truncating checkpoint and rollback journaling,
// so no connection or WAL outlives the swap. A holder refuses the import.
func fenceImportTargets(ctx context.Context, dst *os.Root, names []string) ([]*sql.DB, error) {
	var fences []*sql.DB
	for _, name := range names {
		if _, err := dst.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return fences, err
		}
		dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: filepath.Join(dst.Name(), name),
			RawQuery: "mode=rw&_pragma=busy_timeout(0)"}, sqliteopen.Options{NoFollow: true})
		if err != nil {
			return fences, err
		}
		db, err := openSQLitePool(dsn)
		if err != nil {
			return fences, err
		}
		fences = append(fences, db)
		db.SetMaxOpenConns(1)
		conn, err := db.Conn(ctx)
		if err != nil {
			return fences, err
		}
		mode, err := fenceDatabaseRename(ctx, conn)
		// The pool keeps this one connection, and with it the lock, open.
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
		if isBusy(err) || err == nil && !strings.EqualFold(mode, "delete") {
			return fences, ErrImportBusy
		}
		if err != nil {
			return fences, err
		}
		// The checkpointed WAL and its index no longer belong to any
		// connection; database_rename removes them the same way.
		for _, suffix := range []string{"-wal", "-shm"} {
			if err := dst.Remove(name + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fences, err
			}
		}
	}
	return fences, nil
}

// RekeyImportedTmuxServer moves the bindings recorded on one tmux server
// incarnation to the server ID tmt-go keeps on that server. import-native
// copies native's ID, and the server may already carry another tmt-go ID.
func (s *Storage) RekeyImportedTmuxServer(ctx context.Context, recorded core.ServerEvidence, id string) error {
	if recorded.Host != "tmux" || !core.ValidUUID(id) || recorded.PID > math.MaxInt64 {
		return errors.New("invalid imported tmux server")
	}
	return s.transact(ctx, false, func(r records) error {
		_, err := r.exec(`UPDATE bindings SET server_id=? WHERE transport='tmux' AND server_id=? AND socket_path=?
			AND server_pid=? AND server_start_time=?`, id, recorded.ID, recorded.Socket, int64(recorded.PID), recorded.StartTime)
		return err
	})
}
