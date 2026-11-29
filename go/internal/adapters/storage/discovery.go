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
		var id string
		err := r.one(`SELECT server_id FROM host_servers
			WHERE host=? AND socket_path=? AND server_pid=? AND server_start_time=?`,
			server.Host, server.Socket, int64(server.PID), server.StartTime).Scan(&id)
		page.ServerID, err = optional(&id, err)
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
	if err := ctx.Err(); err != nil {
		return err
	}
	directory := filepath.Clean(root.Dir)
	database := filepath.Join(directory, home.DatabaseName)
	if !filepath.IsAbs(directory) || filepath.Clean(root.Database) != database {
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
	file, err := base.Lstat(home.DatabaseName)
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
		if err := validateHistoryTable(ctx, tx); err != nil {
			return err
		}
		version, err := validateHistory(ctx, tx)
		if err != nil {
			return err
		}
		if version != SchemaVersion {
			return fmt.Errorf("%s requires schema version %d, found %d", use, SchemaVersion, version)
		}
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
