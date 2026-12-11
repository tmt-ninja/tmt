// Package sqliteopen supplies per-open options missing from the pinned SQLite driver.
package sqliteopen

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"unsafe"

	"modernc.org/libc"
	"modernc.org/libc/sys/types"
	sqlite "modernc.org/sqlite/lib"
)

const (
	noFollowVFS        = "tmt-go-nofollow-unix"
	noCheckpointOption = "tmt_no_close_checkpoint"
)

type Options struct {
	NoFollow            bool
	NoCheckpointOnClose bool
}

// ConfigureDSN opts this file connection into the selected options. For a
// strict open, resolve the selected directory without resolving the leaf.
func ConfigureDSN(dsn url.URL, options Options) (string, error) {
	if dsn.Scheme != "file" || dsn.Host != "" || !filepath.IsAbs(dsn.Path) {
		return "", errors.New("SQLite open options require an absolute local file")
	}
	if options == (Options{}) {
		return dsn.String(), nil
	}
	query, err := url.ParseQuery(dsn.RawQuery)
	if err != nil {
		return "", err
	}
	if options.NoFollow {
		if noFollowErr != nil {
			return "", noFollowErr
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(dsn.Path))
		if err != nil {
			return "", fmt.Errorf("resolve SQLite directory: %w", err)
		}
		dsn.Path = filepath.Join(parent, filepath.Base(dsn.Path))
		dsn.RawPath = ""
		query.Set("vfs", noFollowVFS)
	}
	if options.NoCheckpointOnClose {
		if noCheckpoint.err != nil {
			return "", noCheckpoint.err
		}
		query.Set(noCheckpointOption, "1")
	}
	dsn.RawQuery = query.Encode()
	return dsn.String(), nil
}

// Install before application connections can open. Registering here avoids
// modifying SQLite's static extension list while an open can be reading it.
var (
	noCheckpoint checkpointOption
	parentVFS    uintptr
	noFollowErr  error
)

func init() {
	noCheckpoint = registerNoCheckpoint()
	parentVFS, noFollowErr = registerNoFollow()
}

type checkpointOption struct {
	main, parameter uintptr
	err             error
}

func registerNoCheckpoint() checkpointOption {
	tls := libc.NewTLS()
	defer tls.Close()
	main, err := libc.CString("main")
	if err != nil {
		return checkpointOption{err: err}
	}
	parameter, err := libc.CString(noCheckpointOption)
	if err != nil {
		libc.Xfree(tls, main)
		return checkpointOption{err: err}
	}
	if code := sqlite.Xsqlite3_auto_extension(tls, callbackAddress(configureClose)); code != sqlite.SQLITE_OK {
		libc.Xfree(tls, parameter)
		libc.Xfree(tls, main)
		return checkpointOption{err: fmt.Errorf("register SQLite close option: code %d", code)}
	}
	return checkpointOption{main: main, parameter: parameter}
}

func configureClose(tls *libc.TLS, db, _, _ uintptr) int32 {
	filename := sqlite.Xsqlite3_db_filename(tls, db, noCheckpoint.main)
	if sqlite.Xsqlite3_uri_boolean(tls, filename, noCheckpoint.parameter, 0) == 0 {
		return sqlite.SQLITE_OK
	}
	// The translated libc uses eight bytes per vararg, including pointers.
	const twoVarargSlots = 16
	args := tls.Alloc(twoVarargSlots)
	defer tls.Free(twoVarargSlots)
	return sqlite.Xsqlite3_db_config(tls, db, sqlite.SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE,
		libc.VaList(args, int32(1), uintptr(0)))
}

// Clone the native Unix VFS table so its locking, SHM, WAL, and sync
// behavior remains available to native and Go processes sharing the DB.
func registerNoFollow() (uintptr, error) {
	tls := libc.NewTLS()
	defer tls.Close()
	unix, err := libc.CString("unix")
	if err != nil {
		return 0, err
	}
	defer libc.Xfree(tls, unix)
	base := sqlite.Xsqlite3_vfs_find(tls, unix)
	if base == 0 {
		return 0, errors.New("SQLite Unix VFS is unavailable")
	}
	if _, err := registerUnixClone(tls, base, noFollowVFS, callbackAddress(noFollowFullPath)); err != nil {
		return 0, err
	}
	return base, nil
}

func registerUnixClone(tls *libc.TLS, base uintptr, vfsName string, fullPath uintptr) (uintptr, error) {
	name, err := libc.CString(vfsName)
	if err != nil {
		return 0, err
	}
	address := libc.Xmalloc(tls, types.Size_t(unsafe.Sizeof(sqlite.Tsqlite3_vfs{})))
	if address == 0 {
		libc.Xfree(tls, name)
		return 0, errors.New("allocate SQLite no-follow VFS")
	}
	clone := (*sqlite.Tsqlite3_vfs)(sqlitePointer(address))
	*clone = *(*sqlite.Tsqlite3_vfs)(sqlitePointer(base))
	clone.FpNext = 0
	clone.FzName = name
	clone.FxFullPathname = fullPath
	if code := sqlite.Xsqlite3_vfs_register(tls, address, 0); code != sqlite.SQLITE_OK {
		libc.Xfree(tls, address)
		libc.Xfree(tls, name)
		return 0, fmt.Errorf("register SQLite no-follow VFS: code %d", code)
	}
	return address, nil
}

func noFollowFullPath(tls *libc.TLS, _ uintptr, path uintptr, size int32, out uintptr) int32 {
	parent := (*sqlite.Tsqlite3_vfs)(sqlitePointer(parentVFS))
	fullPath := *(*func(*libc.TLS, uintptr, uintptr, int32, uintptr) int32)(unsafe.Pointer(&parent.FxFullPathname))
	code := fullPath(tls, parentVFS, path, size, out)
	if code == sqlite.SQLITE_OK_SYMLINK {
		// Match the pager's SQLITE_OPEN_NOFOLLOW handling. The stock Unix
		// xOpen separately uses O_NOFOLLOW at the leaf.
		return sqlite.SQLITE_CANTOPEN_SYMLINK
	}
	return code
}

// The pinned modernc translation stores callbacks as funcval pointers.
// See the static extension registration in sqlite/vec/patches.go.
func callbackAddress(fn any) uintptr {
	return (*[2]uintptr)(unsafe.Pointer(&fn))[1]
}

// These addresses are SQLite-owned or allocated by its translated libc.
func sqlitePointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}
