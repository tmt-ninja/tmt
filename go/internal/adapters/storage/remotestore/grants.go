package remotestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"modernc.org/sqlite"
)

const grantColumns = `client_id, public_key, kind, origin, name, agents, scopes, mode,
	issued_at_ms, expires_at_ms, revision, disabled`

const (
	maxSafeInt    = 9_007_199_254_740_991
	sqliteClass   = 0xff
	sqlConstraint = 19 // SQLite primary result code SQLITE_CONSTRAINT.
)

var (
	errPairExpired   = errors.New("The selected grant expiry has passed; pair again.")
	errAlreadyPaired = errors.New("This device key already has a live grant.")
	errPairAudit     = errors.New("invalid audit metadata")
)

// CommitGrant stores the approved grant, its member association and the audit
// digest atomically. The pairing service waits for this commit before releasing
// the receipt. The deadline also bounds waiting for this store's connection.
func (s *Store) CommitGrant(ctx context.Context, grant remoteprotocol.Grant, offer string, digest [sha256.Size]byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if now < 0 || !grant.LiveAt(uint64(now)) {
		return "", errPairExpired
	}
	if !storedIDShape(grant.ClientID) || !storedIDShape(offer) || grant.IssuedAtMs > maxSafeInt || grant.Revision > maxSafeInt {
		return "", errPairAudit
	}
	if err := insertGrant(ctx, tx, grant); err != nil {
		return "", err
	}
	if err := appendPairAudit(ctx, tx, grant, offer, digest); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return grant.ClientID, nil
}

func appendPairAudit(ctx context.Context, tx *sql.Tx, grant remoteprotocol.Grant, offer string, digest [sha256.Size]byte) error {
	return appendAudit(ctx, tx, auditEvent{time: grant.IssuedAtMs, client: grant.ClientID, request: offer,
		operation: "remote.pair", resources: []string{grant.ClientID}, digest: digest[:], revision: grant.Revision,
		decision: "committed"})
}

// Grant reads one complete persisted grant through the existing serve lease.
func (s *Store) Grant(ctx context.Context, client string) (remoteprotocol.Grant, bool, error) {
	grant, exists, err := readGrant(s.db.QueryRowContext(ctx, "SELECT "+grantColumns+" FROM grants WHERE client_id=?1", client))
	if err != nil {
		return grant, false, remoteprotocol.StateUnavailable(err)
	}
	return grant, exists, nil
}

// HasLiveBrowserGrant is the read-only automatic pairing cancellation fence.
func (s *Store) HasLiveBrowserGrant(ctx context.Context, key [32]byte, origin string, now uint64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, AuthorityWait)
	defer cancel()
	grant, exists, err := readGrant(s.db.QueryRowContext(ctx, "SELECT "+grantColumns+
		" FROM grants WHERE public_key=?1 AND kind='browser' AND origin=?2 AND disabled=0", key[:], origin))
	return exists && grant.LiveAt(now), err
}

func readGrant(row interface{ Scan(...any) error }) (remoteprotocol.Grant, bool, error) {
	var grant remoteprotocol.Grant
	var key []byte
	var scopes string
	var issued, revision int64
	var expires sql.NullInt64
	err := row.Scan(&grant.ClientID, &key, &grant.Kind, &grant.Origin, &grant.Name, &grant.Agents, &scopes,
		&grant.Mode, &issued, &expires, &revision, &grant.Disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return remoteprotocol.Grant{}, false, nil
	}
	if err != nil {
		return remoteprotocol.Grant{}, false, err
	}
	if len(key) == len(grant.PublicKey) {
		copy(grant.PublicKey[:], key)
	}
	if scopes != "" {
		grant.Scopes = strings.Split(scopes, " ")
	}
	grant.IssuedAtMs, grant.Revision = uint64(issued), uint64(revision)
	if expires.Valid {
		value := uint64(expires.Int64)
		grant.ExpiresAtMs = &value
	}
	return grant, true, nil
}

func insertGrant(ctx context.Context, tx *sql.Tx, grant remoteprotocol.Grant) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM settings_designation WHERE public_key=?1", grant.PublicKey[:]); err != nil {
		return err
	}
	if err := insertGrantRow(ctx, tx, grant); err != nil {
		return err
	}
	return mapLocalGrant(ctx, tx, grant)
}
func insertGrantRow(ctx context.Context, tx *sql.Tx, grant remoteprotocol.Grant) error {
	scopes := strings.Join(grant.Scopes, " ")
	_, err := tx.ExecContext(ctx, "INSERT INTO grants VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12)",
		grant.ClientID, grant.PublicKey[:], grant.Kind, grant.Origin, grant.Name, grant.Agents, scopes,
		grant.Mode, grant.IssuedAtMs, grant.ExpiresAtMs, grant.Revision, grant.Disabled)
	if err != nil {
		var fault *sqlite.Error
		if errors.As(err, &fault) && fault.Code()&sqliteClass == sqlConstraint {
			return errAlreadyPaired
		}
		return err
	}
	return nil
}
func mapLocalGrant(ctx context.Context, tx *sql.Tx, grant remoteprotocol.Grant) error {
	machine, err := machineIn(ctx, tx)
	if err != nil {
		return err
	}
	if err := insertMemberMapping(ctx, tx, machine.ID, memberGrant{
		id: grant.ClientID, name: grant.Name, scopes: strings.Join(grant.Scopes, " "), issued: int64(grant.IssuedAtMs), disabled: grant.Disabled,
	}); err != nil {
		return err
	}
	if err := syncMemberDesignation(ctx, tx); err != nil {
		return err
	}
	return nil
}

// Grants includes disabled rows so a replaced mount receives every tombstone.
func (s *Store) Grants(ctx context.Context) ([]remoteprotocol.Grant, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+grantColumns+" FROM grants ORDER BY issued_at_ms,client_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []remoteprotocol.Grant
	for rows.Next() {
		g, _, err := readGrant(rows)
		if err != nil {
			return nil, err
		}
		grants = append(grants, g)
	}
	return grants, rows.Err()
}
