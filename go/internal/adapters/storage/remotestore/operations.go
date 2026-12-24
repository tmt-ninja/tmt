package remotestore

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// HeldIntent validates a frozen send against the grant that owns it and
// returns its recipients. The operation owner supplies it.
type HeldIntent func(grant remoteprotocol.Grant, id string, frozen []byte) ([]string, error)

func invalidOperation() *remoteprotocol.Error {
	return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid remote operation input.")
}

// requireOperationMember refuses an operation captured for another or a
// previous member of this machine.
func requireOperationMember(ctx context.Context, tx *sql.Tx, client, id string) error {
	member, err := currentMember(ctx, tx, client)
	if err != nil {
		return err
	}
	var captured sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT member_id FROM operations WHERE id=?1 AND client_id=?2", id, client).Scan(&captured)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return remoteprotocol.StateUnavailable(err)
	}
	if !captured.Valid || captured.String != member {
		return errMemberClosed()
	}
	return nil
}

// Effect runs action on the frozen send under the transaction that holds
// the rechecked authority, the member fence and the dispatching audit row,
// so a revocation orders against the actual bounded Core call.
func Effect[T any](ctx context.Context, s *Store, grant remoteprotocol.Grant, id string, clock func() (uint64, error),
	intent HeldIntent, action func(frozen []byte) T) (T, error) {
	var zero T
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return zero, err
	}
	defer cancel()
	defer tx.Rollback()
	now, err := clock()
	if err != nil {
		return zero, err
	}
	if err := requireAuthority(ctx, tx, grant, now); err != nil {
		return zero, err
	}
	if err := requireOperationMember(ctx, tx, grant.ClientID, id); err != nil {
		return zero, err
	}
	var frozen, digest []byte
	var updated int64
	if err := tx.QueryRowContext(ctx, "SELECT frozen,updated_ms,digest FROM operations WHERE id=?1 AND client_id=?2 AND operation='dispatch.create'",
		id, grant.ClientID).Scan(&frozen, &updated, &digest); err != nil {
		return zero, remoteprotocol.StateUnavailable(err)
	}
	if updated >= 0 && now > uint64(updated) && now-uint64(updated) >= recoveryHorizon {
		return zero, remoteprotocol.StateUnavailable("recovery horizon")
	}
	recipients, err := intent(grant, id, frozen)
	if err != nil {
		return zero, err
	}
	if err := appendAudit(ctx, tx, auditEvent{time: now, client: grant.ClientID, request: id, operation: "dispatch.create",
		operationID: id, resources: recipients, digest: digest, revision: grant.Revision, decision: "dispatching"}); err != nil {
		return zero, err
	}
	references, _ := json.Marshal(nonNil(recipients))
	if _, err := tx.ExecContext(ctx, "UPDATE operations SET references_json=?2 WHERE id=?1", id, string(references)); err != nil {
		return zero, remoteprotocol.StateUnavailable(err)
	}
	result := action(frozen)
	return result, commit(tx)
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// SendNowFence orders a send-now against revocation like a dispatch effect:
// authority, this device's ownership of the request and the audit row
// commit with the bounded Core call.
func SendNowFence[T any](ctx context.Context, s *Store, grant remoteprotocol.Grant, envelope, request string, digest []byte,
	clock func() (uint64, error), action func() T) (T, error) {
	return auditedCall(ctx, s, grant, envelope, "requests.sendNow", []string{request}, digest, clock, sentBy(ctx, grant, request), action)
}

// TerminalSendFence orders the person's answer to a terminal send against
// revocation; authority and the audit row commit with the Core call.
func TerminalSendFence[T any](ctx context.Context, s *Store, grant remoteprotocol.Grant, envelope, send string, digest []byte,
	clock func() (uint64, error), action func() T) (T, error) {
	return auditedCall(ctx, s, grant, envelope, "terminalSends.answer", []string{send}, digest, clock, nil, action)
}

// CoreSettingFence orders a change of one Core setting against revocation and
// against the end of the owner browser's designation: both are checked, and the
// audit row commits, with the bounded Core calls. Audit resources are identity
// UUIDs, so the setting is only in the digest of the signed request.
func CoreSettingFence[T any](ctx context.Context, s *Store, grant remoteprotocol.Grant, envelope string, digest []byte,
	clock func() (uint64, error), action func() T) (T, error) {
	return auditedCall(ctx, s, grant, envelope, "core.settings.set", nil, digest, clock, func(tx *sql.Tx, now uint64) error {
		scope, err := access(ctx, tx, &grant, now)
		if err == nil && !scope.admin() {
			err = readOnly()
		}
		return err
	}, action)
}

// Administers reports whether grant is the designated owner browser now.
func (s *Store) Administers(ctx context.Context, grant remoteprotocol.Grant) (bool, error) {
	return writeLocal(ctx, s, func(tx *sql.Tx, now uint64) (bool, error) {
		scope, err := access(ctx, tx, &grant, now)
		return err == nil && scope.admin(), err
	})
}

func sentBy(ctx context.Context, grant remoteprotocol.Grant, request string) func(*sql.Tx, uint64) error {
	return func(tx *sql.Tx, _ uint64) error {
		var sent bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operations o, json_each(o.references_json) r
			WHERE o.client_id=?1 AND o.operation='dispatch.create' AND r.value=?2 AND `+currentOperationMember+`)`,
			grant.ClientID, request).Scan(&sent); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
		if !sent {
			return remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Request was not sent by this device.")
		}
		return nil
	}
}

func auditedCall[T any](ctx context.Context, s *Store, grant remoteprotocol.Grant, envelope, operation string, resources []string, digest []byte,
	clock func() (uint64, error), allowed func(*sql.Tx, uint64) error, action func() T) (T, error) {
	var zero T
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return zero, err
	}
	defer cancel()
	defer tx.Rollback()
	now, err := clock()
	if err != nil {
		return zero, err
	}
	if err := requireAuthority(ctx, tx, grant, now); err != nil {
		return zero, err
	}
	if allowed != nil {
		if err := allowed(tx, now); err != nil {
			return zero, err
		}
	}
	if err := appendAudit(ctx, tx, auditEvent{time: now, client: grant.ClientID, request: envelope, operation: operation,
		resources: resources, digest: digest, revision: grant.Revision, decision: "dispatching"}); err != nil {
		return zero, err
	}
	result := action()
	return result, commit(tx)
}

// currentOperationMember is a predicate over an ownership row aliased o. A
// missing migration association stays NULL and confers no history or effect.
const currentOperationMember = "o.member_id=(SELECT mm.member_id FROM member_machines mm WHERE mm.client_id=o.client_id AND mm.remote_id=(SELECT machine_id FROM machine WHERE singleton=1))"

// Settle records an effect's outcome and publishes its metadata entry.
func (s *Store) Settle(ctx context.Context, grant remoteprotocol.Grant, id string, payload jsontext.Value, metadata []byte, now uint64) error {
	return s.settlement(ctx, grant, id, payload, metadata, now, false)
}

// SettleRecovery records an observed acceptance of a dispatching or
// uncertain send, even if no notification entry fits.
func (s *Store) SettleRecovery(ctx context.Context, grant remoteprotocol.Grant, id string, payload jsontext.Value, metadata []byte, now uint64) error {
	return s.settlement(ctx, grant, id, payload, metadata, now, true)
}

func (s *Store) settlement(ctx context.Context, grant remoteprotocol.Grant, id string, payload jsontext.Value, metadata []byte, now uint64, recovery bool) error {
	var outcome struct {
		State     string  `json:"state"`
		RequestID *string `json:"requestId"`
	}
	_ = json.Unmarshal(payload, &outcome)
	switch outcome.State {
	case "held", "accepted", "uncertain", "refused", "cancelled":
	default:
		return invalidOperation()
	}
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := requireOperationMember(ctx, tx, grant.ClientID, id); err != nil {
		return err
	}
	var old, references, operation string
	var digest []byte
	err = tx.QueryRowContext(ctx, "SELECT phase,digest,references_json,operation FROM operations WHERE id=?1 AND client_id=?2",
		id, grant.ClientID).Scan(&old, &digest, &references, &operation)
	if errors.Is(err, sql.ErrNoRows) {
		return remoteprotocol.StateUnavailable("owned state absent")
	}
	if err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if old == outcome.State {
		return nil
	}
	finished := old == "accepted" || old == "cancelled" || old == "refused"
	if finished || recovery && (old != "dispatching" && old != "uncertain" || outcome.State != "accepted") {
		return invalidOperation()
	}
	var resources []string
	if err := json.Unmarshal([]byte(references), &resources); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if outcome.RequestID != nil {
		reference, ok := RequestReference(*outcome.RequestID)
		if !ok {
			return invalidOperation()
		}
		resources = append(resources, reference)
	}
	if err := appendAudit(ctx, tx, auditEvent{time: now, client: grant.ClientID, request: id, operation: operation,
		operationID: id, resources: resources, digest: digest, revision: grant.Revision, decision: outcome.State}); err != nil {
		return err
	}
	encoded, _ := json.Marshal(nonNil(resources))
	compact := payload.Clone()
	if err := compact.Compact(); err != nil {
		return invalidOperation()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE operations SET phase=?2,receipt=?3,references_json=?4,updated_ms=?5,
		frozen=CASE WHEN ?2 IN ('accepted','cancelled','refused') THEN NULL ELSE frozen END WHERE id=?1`,
		id, outcome.State, string(compact), string(encoded), int64(now)); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if metadata != nil {
		if err := pruneStream(ctx, tx, grant.ClientID, now); err != nil {
			return err
		}
		if err := makeRoomForEntry(ctx, tx, grant.ClientID); err != nil {
			return err
		}
		if len(metadata) > remoteprotocol.MetadataBytes {
			return invalidOperation()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE streams SET tip=tip+1,last_ms=MAX(last_ms,?2) WHERE client_id=?1", grant.ClientID, int64(now)); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO entries SELECT client_id,tip,?2,last_ms FROM streams WHERE client_id=?1", grant.ClientID, metadata); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
	}
	return commit(tx)
}

// RequestReference is the core UUID of a "req_<uuid>" request ID.
func RequestReference(id string) (string, bool) {
	reference, ok := strings.CutPrefix(id, "req_")
	return reference, ok && remoteprotocol.CoreID(reference)
}

// OperationGrant is the grant of the device that adopted send id.
func (s *Store) OperationGrant(ctx context.Context, id string) (remoteprotocol.Grant, error) {
	var client string
	if err := s.db.QueryRowContext(ctx, "SELECT client_id FROM operations WHERE id=?1 AND operation='dispatch.create'", id).Scan(&client); err != nil {
		return remoteprotocol.Grant{}, remoteprotocol.StateUnavailable(err)
	}
	grant, exists, err := s.Grant(ctx, client)
	if err != nil {
		return grant, err
	}
	if !exists {
		return grant, invalidOperation()
	}
	return grant, nil
}

// ClaimHeld moves a held send to dispatching under the grant revision that
// held it, charging each recipient's approval budget.
func (s *Store) ClaimHeld(ctx context.Context, grant remoteprotocol.Grant, id string, now uint64, intent HeldIntent) error {
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := requireOperationMember(ctx, tx, grant.ClientID, id); err != nil {
		return err
	}
	var frozen []byte
	var revision int64
	if err := tx.QueryRowContext(ctx, "SELECT frozen,grant_revision FROM operations WHERE id=?1 AND client_id=?2 AND phase='held'",
		id, grant.ClientID).Scan(&frozen, &revision); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if revision != int64(grant.Revision) {
		return remoteprotocol.NewError("REMOTE_CLOSED", "Device authority changed.")
	}
	recipients, err := intent(grant, id, frozen)
	if err != nil {
		return err
	}
	for _, recipient := range recipients {
		if err := charge(ctx, tx, recipient, approvalCharge, now); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, "UPDATE operations SET phase='dispatching' WHERE id=?1 AND client_id=?2 AND phase='held'", id, grant.ClientID)
	if err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return invalidOperation()
	}
	return commit(tx)
}

// CancelledReceipt is {"state":"cancelled","operationId":id}.
func CancelledReceipt(id string) jsontext.Value {
	return jsontext.Value(fmt.Sprintf(`{"state":"cancelled","operationId":%q}`, id))
}

// CancelHeld cancels a held send. Cancellation is the local owner's
// authority, even after the grant's expiry or revocation.
func (s *Store) CancelHeld(ctx context.Context, grant remoteprotocol.Grant, id string, now uint64) (jsontext.Value, error) {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer tx.Rollback()
	payload := CancelledReceipt(id)
	var phase string
	err = tx.QueryRowContext(ctx, "SELECT phase FROM operations WHERE id=?1 AND client_id=?2", id, grant.ClientID).Scan(&phase)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	if phase == "cancelled" {
		return payload, nil
	}
	if phase != "held" {
		return nil, invalidOperation()
	}
	var digest []byte
	var references string
	if err := tx.QueryRowContext(ctx, "SELECT digest,references_json FROM operations WHERE id=?1", id).Scan(&digest, &references); err != nil {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	var resources []string
	if err := json.Unmarshal([]byte(references), &resources); err != nil {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	if err := appendAudit(ctx, tx, auditEvent{time: now, client: grant.ClientID, request: id, operation: "dispatch.create",
		operationID: id, resources: resources, digest: digest, revision: grant.Revision, decision: "cancelled"}); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE operations SET phase='cancelled',receipt=?2,frozen=NULL WHERE id=?1", id, string(payload)); err != nil {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	return payload, commit(tx)
}

// CancelPendingHolds cancels every held send, or only client's.
func (s *Store) CancelPendingHolds(ctx context.Context, client *string, now uint64) error {
	var value any
	if client != nil {
		value = *client
	}
	return s.cancelHolds(ctx, "SELECT id FROM operations WHERE phase='held' AND (?1 IS NULL OR client_id=?1)", value, now)
}

// CancelInvalidHolds cancels held sends whose grant was revoked, expired or
// changed revision.
func (s *Store) CancelInvalidHolds(ctx context.Context, now uint64) error {
	return s.cancelHolds(ctx, `SELECT o.id FROM operations o JOIN grants g ON g.client_id=o.client_id WHERE o.phase='held'
		AND (g.disabled=1 OR (g.expires_at_ms IS NOT NULL AND g.expires_at_ms<=?1) OR o.grant_revision!=g.revision)`, int64(now), now)
}

func (s *Store) cancelHolds(ctx context.Context, query string, value any, now uint64) error {
	rows, err := s.db.QueryContext(ctx, query, value)
	if err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return remoteprotocol.StateUnavailable(err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	for _, id := range ids {
		grant, err := s.OperationGrant(ctx, id)
		if err != nil {
			return err
		}
		if _, err := s.CancelHeld(ctx, grant, id, now); err != nil {
			return err
		}
	}
	return nil
}
