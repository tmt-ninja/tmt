package colabstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type CommitRotation func(*colabmodel.StatementEnvelope, *EpochChange) ([]byte, error)

// RevokeRemote ends a device's access. It reads no page and signs nothing, so it
// takes as long in a large space as in a small one. SignEnd and ChangeDueKey do
// what follows.
func (s *Store) RevokeRemote(ctx context.Context, id string, grant uint64) (bool, error) {
	if !colabmodel.ValidGeneratedID(id) || grant == 0 || grant > 9007199254740991 {
		return false, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var old string
	var revoked bool
	err = tx.QueryRowContext(ctx, "SELECT grant_revision,revoked FROM device_registrations WHERE device_id=?", id).Scan(&old, &revoked)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if revoked || old >= sequence(grant) {
		return false, nil
	}
	chain, err := deviceChain(ctx, tx, id)
	if errors.Is(err, ErrDenied) {
		return false, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil {
		if cert, err := chain.Certificate(); err != nil || cert.IssuerKind != "member" {
			return false, ErrDenied
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO device_registrations VALUES (?,NULL,1,?)
 ON CONFLICT(device_id) DO UPDATE SET binding=NULL,revoked=1,grant_revision=excluded.grant_revision`, id, sequence(grant)); err != nil {
		return false, err
	}
	if err = endDevice(ctx, tx, id); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
