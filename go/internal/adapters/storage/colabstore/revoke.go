package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type CommitRotation func(*colabmodel.StatementEnvelope, *EpochChange) ([]byte, error)

// RevokeRemote holds one writer transaction across the registration tombstone,
// signed prefix cuts and new baselines. A failed fold must leave no partial grant change.
func (s *Store) RevokeRemote(ctx context.Context, key *Keyring, id string, grant uint64, rotate func(*PageSnapshot, CommitRotation) error) (bool, error) {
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
	known := err == nil
	if !known && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO device_registrations VALUES (?,NULL,1,?)
 ON CONFLICT(device_id) DO UPDATE SET binding=NULL,revoked=1,grant_revision=excluded.grant_revision`, id, sequence(grant)); err != nil {
		return false, err
	}
	if !known {
		return true, tx.Commit()
	}
	a, err := readLog(ctx, tx, key, colabmodel.SpaceScopePage)
	if err != nil {
		return false, err
	}
	if a.RevokedDevice(id) {
		return false, nil
	}
	cert, err := a.Writer(chain, id, "content", a.Head.Revision, nil)
	if err != nil || cert.IssuerKind != "member" || cert.IssuerID != a.Head.OwnerMember.ID {
		return false, ErrDenied
	}
	rows, err := tx.QueryContext(ctx, "SELECT page FROM pages ORDER BY page LIMIT 1001")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var page string
		if err = rows.Scan(&page); err != nil {
			return false, err
		}
		if len(ids) >= 1000 {
			return false, ErrCapacity
		}
		ids = append(ids, page)
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	var active []string
	cuts := []colabmodel.StatementCut{}
	for _, page := range ids {
		log, e := readLog(ctx, tx, key, page)
		if e != nil {
			return false, e
		}
		if !log.Policy.Writable() {
			continue
		}
		active = append(active, page)
		p, e := snapshot(ctx, tx, key, page)
		if e != nil {
			return false, e
		}
		for _, cut := range p.Cuts {
			if cut.StreamID != id {
				continue
			}
			if len(cuts) >= 512 {
				return false, ErrCapacity
			}
			raw, e := cut.Encode()
			if e != nil {
				return false, e
			}
			cuts = append(cuts, colabmodel.StatementCut{PageID: page, Epoch: strconv.FormatUint(log.Policy.Epoch, 10), Namespace: cut.Namespace, Cut: b64(raw)})
		}
	}
	rows, err = tx.QueryContext(ctx, "SELECT hash FROM checkpoints WHERE signer=? AND payload IS NOT NULL ORDER BY hash LIMIT 513", id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var folds []string
	for rows.Next() {
		var hash []byte
		if err = rows.Scan(&hash); err != nil {
			return false, err
		}
		if len(hash) != 32 {
			return false, ErrInvalid
		}
		if len(folds) >= 512 {
			return false, ErrCapacity
		}
		folds = append(folds, b64(hash))
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	payload := map[string]any{"deviceId": id, "cuts": cuts}
	if len(folds) > 0 {
		payload["folds"] = folds
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	statement, err := key.SignStatement(&a.Head, "device.revoke", raw)
	if err != nil {
		return false, err
	}
	if _, err = appendStatement(ctx, tx, key, &a.Head, statement); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE devices SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE id=?`, id); err != nil {
		return false, err
	}
	for _, page := range active {
		p, e := snapshot(ctx, tx, key, page)
		if e != nil {
			return false, e
		}
		applied := false
		e = rotate(p, func(st *colabmodel.StatementEnvelope, change *EpochChange) ([]byte, error) {
			if applied || change == nil {
				return nil, ErrInvalid
			}
			data, e := s.applyTransition(ctx, tx, key, p, st, change, nil)
			applied = e == nil
			return data, e
		})
		if e != nil {
			return false, e
		}
		if !applied {
			return false, ErrInvalid
		}
	}
	return true, tx.Commit()
}
