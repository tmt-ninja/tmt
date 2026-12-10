package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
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
// the isolated tmt-go root. Each comes from a copy taken at its own quiet
// instant (see stageImport), so the store and the queue may be seconds
// apart. It only reads the source and creates nothing there; nothing else is
// copied.
func ImportNativeStore(ctx context.Context, source string, dest home.Root, replace bool, now time.Time) (ImportResult, error) {
	if flavor.NativeCompatible {
		return ImportResult{}, errors.New("import-native is for the isolated tmt-go build; this build already reads the native root")
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(dest.Dir) || !home.IsDatabaseOf(dest.Dir, dest.Database) {
		return ImportResult{}, errors.New("invalid import paths")
	}
	// Before any write: the tmt-go root must not hold or be held by the
	// native root, whose files it would otherwise copy into themselves.
	if home.Overlaps(source, dest.Dir) {
		return ImportResult{}, errors.New("the native root and the tmt-go root must not contain each other")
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
	if existing {
		if err := refuseLinkedImportTargets(src, dst, targets, []string{store.name, queue.name}); err != nil {
			return ImportResult{}, err
		}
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
		staged[i], err = stageImport(ctx, src, dst, file)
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

// refuseLinkedImportTargets refuses a replace whose Go file, WAL or index is
// a native file under another name (a hard link): fencing and checkpointing
// it would write native's store.
func refuseLinkedImportTargets(src, dst *os.Root, targets, sources []string) error {
	var natives []fs.FileInfo
	for _, name := range sources {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			info, err := src.Lstat(name + suffix)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			natives = append(natives, info)
		}
	}
	for _, name := range targets {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			info, err := dst.Lstat(name + suffix)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for _, native := range natives {
				if os.SameFile(info, native) {
					return fmt.Errorf("%s in the tmt-go root is the native %s under another name; refusing to replace it", name+suffix, native.Name())
				}
			}
		}
	}
	return nil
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

// importReadAttempts bounds the copies of a source that native keeps
// writing: its hooks commit every second or two.
const importReadAttempts = 5

// importMoved reports a native file that changed during its copy, or a
// rollback journal beside it.
type importMoved struct {
	reason  string
	journal bool
}

func (m importMoved) Error() string { return m.reason }

// importHook lets a test act during one copy attempt of name, at phase
// "observed" (the files observed), "opened" (each file open and verified:
// the source-copy boundary), "staged" (a copy made, before its leaf is
// checked) or "copied" (all copied, before the second observation).
var importHook func(phase, name string)

// importSameStamps compares two observations of one file. A test narrows it
// to model a file system whose coarse timestamps miss a rewrite.
var importSameStamps = func(a, b sys.FileFingerprint) bool { return a == b }

// stageImport copies one source into a private temporary file in dst and
// validates the copy before the caller renames it into place. No native file
// is ever opened with SQLite: a read-only SQLite connection still opens the
// WAL for writing, and one without locks can read a torn snapshot. The
// source and its WAL are copied at one quiet instant into a private staging
// directory, and SQLite opens only that copy, recovering its WAL there.
func stageImport(ctx context.Context, src, dst *os.Root, file *importSource) (tmp string, err error) {
	stage := fmt.Sprintf(".%s.import-%s.d", file.name, rand.Text())
	if err := dst.Mkdir(stage, 0o700); err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, dst.RemoveAll(stage)) }()
	if err := snapshotNativeFile(ctx, src, dst, stage, file.name); err != nil {
		return "", err
	}
	tmp = fmt.Sprintf(".%s.import-%s.tmp", file.name, rand.Text())
	created, err := dst.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	if err := created.Close(); err != nil {
		return tmp, err
	}
	location := url.URL{Scheme: "file", Path: filepath.Join(dst.Name(), stage, file.name), RawQuery: "mode=rw&_pragma=busy_timeout(0)"}
	staged, err := sqliteopen.ConfigureDSN(location, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return tmp, err
	}
	err = readOnlySQLiteConn(ctx, staged, func(conn *sql.Conn, tx *sql.Tx) error {
		if err := file.validate(ctx, tx); err != nil {
			return err
		}
		return onlineBackup(ctx, conn, filepath.Join(dst.Name(), tmp), file.finish)
	})
	if err == nil {
		err = validateImport(ctx, dst, tmp, file.validate)
	}
	if code := importSQLiteCode(err); code&0xff == sqlite3.SQLITE_IOERR {
		return tmp, fmt.Errorf("reading the copy of the native %s failed with a disk I/O error (SQLite %d): %w", file.name, code, err)
	}
	return tmp, err
}

// importSQLiteCode is err's extended SQLite result code, or 0.
func importSQLiteCode(err error) int {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return 0
	}
	return failure.Code()
}

// snapshotNativeFile copies name and its WAL into stage at one quiet
// instant (copyQuietNativeFile), repeating a copy that saw a change after a
// short growing pause.
func snapshotNativeFile(ctx context.Context, src, dst *os.Root, stage, name string) error {
	srcDir, err := src.Open(".")
	if err != nil {
		return err
	}
	defer srcDir.Close()
	stageDir, err := dst.Open(stage)
	if err != nil {
		return err
	}
	defer stageDir.Close()
	for attempt := 1; ; attempt++ {
		err := copyQuietNativeFile(srcDir, dst, stageDir, stage, name)
		var moved importMoved
		if !errors.As(err, &moved) {
			if err != nil {
				return fmt.Errorf("could not copy the native %s: %w", name, err)
			}
			return nil
		}
		for _, leaf := range []string{name, name + "-wal"} {
			if err := dst.Remove(filepath.Join(stage, leaf)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if attempt == importReadAttempts {
			if moved.journal {
				return fmt.Errorf("the native %s had a rollback journal (%s-journal) beside it during each of %d copies; native keeps its stores in WAL mode, so native is mid-transaction outside it or the journal is not native's; retry when native tmt is idle", name, name, attempt)
			}
			return fmt.Errorf("the native %s changed during each of %d copies, as native commits; retry when native is quieter (a volume that cannot clone files copies them slowly)", name, attempt)
		}
		pause := time.NewTimer(time.Duration(attempt) * 100 * time.Millisecond)
		select {
		case <-ctx.Done():
			pause.Stop()
			return ctx.Err()
		case <-pause.C:
		}
	}
}

// importWALHeader is the WAL header's magic, format, page size, checkpoint
// sequence, salts and checksum.
const importWALHeader = 32

// nativeFile is one observed source file: absent, or open on the inode the
// first observation saw.
type nativeFile struct {
	name   string
	before *sys.FileFingerprint
	file   *os.File
	header []byte
}

// copyQuietNativeFile copies name and its WAL into stage, and keeps the copy
// only when nothing moved: each file keeps its inode, size, modification and
// change time (or stays absent) from before the copy to after it, both by
// name and through the one descriptor each copy reads. A copy of one quiet
// instant is what a crash would leave, which SQLite recovers. Coarse
// timestamps can miss a rewrite, so the WAL header must match too: a reset
// or reuse of the WAL rewrites its salts and checkpoint sequence, while a
// checkpoint without a reset leaves every frame in place, so an older
// database copied with the same WAL still recovers in full. Native keeps
// its stores in WAL mode, so a rollback journal means a transaction outside
// it, or a file that is not native's; it is never copied and counts as
// moved.
func copyQuietNativeFile(srcDir *os.File, dst *os.Root, stageDir *os.File, stage, name string) (err error) {
	hook := func(phase string) {
		if importHook != nil {
			importHook(phase, name)
		}
	}
	files := []*nativeFile{{name: name}, {name: name + "-wal"}}
	defer func() {
		for _, file := range files {
			if file.file != nil {
				err = errors.Join(err, file.file.Close())
			}
		}
	}()
	if err := refuseNativeJournal(srcDir, name); err != nil {
		return err
	}
	for _, file := range files {
		state, err := sys.FingerprintAt(srcDir, file.name)
		if errors.Is(err, fs.ErrNotExist) {
			if file.name == name {
				return importMoved{reason: name + " vanished"}
			}
			continue
		}
		if err != nil {
			return err
		}
		if !state.IsRegular() {
			return fmt.Errorf("%s is not a regular file", file.name)
		}
		file.before = &state
	}
	hook("observed")
	for _, file := range files {
		if file.before == nil {
			continue
		}
		opened, err := sys.OpenReadOnlyAt(srcDir, file.name)
		if errors.Is(err, fs.ErrNotExist) {
			return importMoved{reason: file.name + " vanished"}
		}
		if err != nil {
			return err
		}
		file.file = opened
		if err := file.unmoved(); err != nil {
			return err
		}
		if file.name != name {
			if file.header, err = readImportWALHeader(opened); err != nil {
				return err
			}
		}
	}
	hook("opened")
	for _, file := range files {
		if file.file != nil {
			if err := copyNativeFile(file.file, dst, stageDir, stage, file.name); err != nil {
				return err
			}
		}
	}
	hook("copied")
	if err := refuseNativeJournal(srcDir, name); err != nil {
		return err
	}
	for _, file := range files {
		state, err := sys.FingerprintAt(srcDir, file.name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if file.before != nil {
				return importMoved{reason: file.name + " vanished"}
			}
			continue
		case err != nil:
			return err
		case file.before == nil:
			return importMoved{reason: file.name + " appeared"}
		case !sameImportFile(*file.before, state):
			return importMoved{reason: file.name + " changed"}
		}
		if err := file.unmoved(); err != nil {
			return err
		}
		if file.header != nil {
			header, err := readImportWALHeader(file.file)
			if err != nil {
				return err
			}
			if !bytes.Equal(header, file.header) {
				return importMoved{reason: file.name + " was reset"}
			}
		}
	}
	return nil
}

// unmoved checks the open descriptor still shows the observed file.
func (f *nativeFile) unmoved() error {
	state, err := sys.FingerprintFile(f.file)
	if err != nil {
		return err
	}
	if !state.IsRegular() || !sameImportFile(*f.before, state) {
		return importMoved{reason: f.name + " changed"}
	}
	return nil
}

func sameImportFile(before, after sys.FileFingerprint) bool {
	return before.Device == after.Device && before.Inode == after.Inode && importSameStamps(before, after)
}

func refuseNativeJournal(srcDir *os.File, name string) error {
	_, err := sys.FingerprintAt(srcDir, name+"-journal")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return importMoved{reason: name + "-journal exists", journal: true}
}

// readImportWALHeader reads the WAL header, or what there is of it.
func readImportWALHeader(file *os.File) ([]byte, error) {
	header := make([]byte, importWALHeader)
	n, err := file.ReadAt(header, 0)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return header[:n], err
}

// copyNativeFile clones the open source into stage (fclonefileat on
// Darwin, FICLONE on Linux), writing nothing to it, or copies its bytes
// where the volume cannot clone, such as ext4. A byte copy of a large store
// outlasts the gap between native's commits more often, so it may take more
// copies or not settle while native is busy. The staged leaf must be a
// regular file before it is made private.
func copyNativeFile(source *os.File, dst *os.Root, stageDir *os.File, stage, name string) error {
	leaf := filepath.Join(stage, name)
	if sys.CloneFile(source, stageDir, name) != nil {
		if err := dst.Remove(leaf); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		target, err := dst.OpenFile(leaf, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(target, io.NewSectionReader(source, 0, math.MaxInt64))
		if err := errors.Join(err, target.Close()); err != nil {
			return err
		}
	}
	if importHook != nil {
		importHook("staged", name)
	}
	info, err := dst.Lstat(leaf)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the staged copy of %s is not a regular file", name)
	}
	return dst.Chmod(leaf, 0o600)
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
