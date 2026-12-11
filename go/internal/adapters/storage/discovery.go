package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const discoveryEntryLimit = 256

type DiscoveryEntry struct {
	Identity core.Identity
	Binding  core.Binding
}

type DiscoveryPage struct {
	Entries   []DiscoveryEntry
	Truncated bool
	ServerID  *string
}

// HostServerIncarnation identifies the exact external server process on its
// socket. Go has no authority to record one until the caller verifies these
// coordinates against the driver answer and Core's process observation.
type HostServerIncarnation struct {
	Host            string
	SocketPath      string
	ServerPID       uint64
	ServerStartTime string
}

// hostServerRecordError retains both the storage cause and the operation
// shown by native StorageError (storage/host_servers.rs, identities.rs).
type hostServerRecordError struct {
	diagnostic string
	cause      error
}

func (e *hostServerRecordError) Error() string { return e.cause.Error() }
func (e *hostServerRecordError) Unwrap() error { return e.cause }

// HostServerRecordDiagnostic is the bounded user-facing StorageError text.
func HostServerRecordDiagnostic(err error) string {
	var record *hostServerRecordError
	if errors.As(err, &record) {
		return record.diagnostic
	}
	return "Record host server failed"
}

// HostServerID returns the recorded ID for the incarnation, or allocates its
// UUIDv4 in the same IMMEDIATE transaction as the lookup.
func (s *Storage) HostServerID(ctx context.Context, server HostServerIncarnation, nowMs uint64) (string, error) {
	if server.ServerPID > math.MaxInt64 {
		return "", &hostServerRecordError{diagnostic: "Invalid server PID", cause: errors.New("invalid server PID")}
	}
	if nowMs > math.MaxInt64 {
		return "", &hostServerRecordError{diagnostic: "Invalid clock value", cause: errors.New("invalid clock value")}
	}
	var id string
	diagnostic := "Begin host server transaction failed"
	err := s.transact(ctx, false, func(r records) error {
		diagnostic = "Read host server failed"
		existing, err := r.lookupHostServerID(server)
		if err != nil {
			return err
		}
		if existing == nil {
			diagnostic = "Record host server failed"
			id, err = newStorageUUID()
			if err != nil {
				return err
			}
			_, err = r.exec(`INSERT INTO host_servers
				(server_id, host, socket_path, server_pid, server_start_time, first_seen_at_ms)
				VALUES (?, ?, ?, ?, ?, ?)`, id, server.Host, server.SocketPath, int64(server.ServerPID),
				server.ServerStartTime, int64(nowMs))
			if err != nil {
				return fmt.Errorf("record host server: %w", err)
			}
		} else {
			id = *existing
		}
		diagnostic = "Commit host server transaction failed"
		return nil
	})
	if err != nil {
		return "", &hostServerRecordError{diagnostic: diagnostic, cause: err}
	}
	return id, nil
}

func (r records) lookupHostServerID(server HostServerIncarnation) (*string, error) {
	var id string
	err := r.one(`SELECT server_id FROM host_servers
		WHERE host=? AND socket_path=? AND server_pid=? AND server_start_time=?`,
		server.Host, server.SocketPath, int64(server.ServerPID), server.ServerStartTime).Scan(&id)
	idOrNone, err := optional(&id, err)
	if err != nil {
		return nil, fmt.Errorf("read host server: %w", err)
	}
	return idOrNone, nil
}

// ReadDiscovery observes at most 256 active ownership records on the exact
// host and socket. It opens existing current-schema state without provisioning.
func ReadDiscovery(ctx context.Context, root home.Root, host, socket string) (DiscoveryPage, error) {
	return readDiscovery(ctx, root, host, socket, nil)
}

// ReadExternalDiscovery also reads the recorded ID of the observed server
// incarnation. Ownership and server ID come from the same read-only snapshot.
func ReadExternalDiscovery(ctx context.Context, root home.Root, server core.ServerEvidence) (DiscoveryPage, error) {
	if server.PID > math.MaxInt64 {
		return DiscoveryPage{}, errors.New("invalid discovery server PID")
	}
	return readDiscovery(ctx, root, server.Host, server.Socket, &server)
}

func readDiscovery(ctx context.Context, root home.Root, host, socket string, server *core.ServerEvidence) (DiscoveryPage, error) {
	page := DiscoveryPage{Entries: []DiscoveryEntry{}}
	err := withCurrentReadOnlyDatabase(ctx, root, "discovery", 0, func(r records) error {
		if err := readDiscoveryPage(r, host, socket, &page); err != nil {
			return err
		}
		if server == nil {
			return nil
		}
		// Like native RecordedHostServers::lookup, read the registered
		// incarnation even if it has no active binding on this socket.
		var err error
		page.ServerID, err = r.lookupHostServerID(HostServerIncarnation{
			Host: server.Host, SocketPath: server.Socket, ServerPID: server.PID, ServerStartTime: server.StartTime,
		})
		return err
	})
	if err != nil {
		return DiscoveryPage{}, err
	}
	return page, nil
}

// withCurrentReadOnlyDatabase observes only existing current-schema state
// with a caller-supplied busy timeout. A missing home or database is an empty observation.
func withCurrentReadOnlyDatabase(ctx context.Context, root home.Root, use string, waitMs uint64, read func(records) error) error {
	return withReadOnlyDatabase(ctx, root, use, waitMs, func(r records) error {
		if err := validateHistoryTable(ctx, r.tx); err != nil {
			return err
		}
		version, err := validateHistory(ctx, r.tx)
		if err != nil {
			return err
		}
		if version != SchemaVersion {
			return fmt.Errorf("%s requires schema version %d, found %d", use, SchemaVersion, version)
		}
		return read(r)
	})
}

func withReadOnlyDatabase(ctx context.Context, root home.Root, use string, waitMs uint64, read func(records) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	directory := filepath.Clean(root.Dir)
	database := filepath.Clean(root.Database)
	if !filepath.IsAbs(directory) || !home.IsDatabaseOf(directory, database) {
		return errors.New("invalid tmt-go database path")
	}
	base, err := os.OpenRoot(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer base.Close()
	file, err := base.Lstat(filepath.Base(database))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !file.Mode().IsRegular() {
		return fmt.Errorf("%s database is not a regular file", use)
	}
	return withExistingSQLiteReadOnly(ctx, base, database, waitMs, func(tx *sql.Tx) error {
		return read(records{ctx: ctx, tx: tx, readOnly: true})
	})
}

func readDiscoveryPage(r records, host, socket string, page *DiscoveryPage) error {
	ids, err := scanRows(r, `SELECT b.identity_id FROM bindings b JOIN identities i ON i.id=b.identity_id
		WHERE b.transport=? AND b.socket_path=? AND i.retired_at_ms IS NULL ORDER BY b.pane_id LIMIT ?`,
		func(row scanner) (core.IdentityID, error) {
			var id core.IdentityID
			err := row.Scan(&id)
			return id, err
		}, host, socket, discoveryEntryLimit+1)
	if err != nil {
		return err
	}
	page.Truncated = len(ids) > discoveryEntryLimit
	for _, id := range ids[:min(len(ids), discoveryEntryLimit)] {
		identity, err := r.Identities().FindByID(id)
		if err != nil {
			return err
		}
		binding, err := r.Bindings().FindByIdentity(id)
		if err != nil {
			return err
		}
		if identity != nil && binding != nil {
			page.Entries = append(page.Entries, DiscoveryEntry{Identity: *identity, Binding: *binding})
		}
	}
	return nil
}
