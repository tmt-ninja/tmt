package remotestore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Journal bounds: entries and ownership records per device, the recovery
// horizon of a finished record, and the frozen send bytes held per device
// (four times that installation-wide).
const (
	journalEntries    = 1000
	journalOperations = 1000
	day               = 86_400_000
	recoveryHorizon   = 30 * day
	frozenBytes       = 64 * 1024 * 1024
	auditRecords      = 100_000
)

const finishedPhases = "phase IN ('accepted','cancelled','refused')"

// Owned is one device's ownership record for an adopted request ID.
type Owned struct {
	ID         string
	Operation  string
	Phase      string
	Receipt    jsontext.Value
	Frozen     []byte
	References []string
}

// ErrOwnedUnavailable marks an owned read whose record is absent, belongs to
// another device or member, or is past recovery; any other owned-read failure
// is a store failure. Both keep the same wire refusal.
var ErrOwnedUnavailable = errors.New("owned state unavailable")

type stream struct {
	incarnation                                    string
	key                                            []byte
	tip, floor, observed, acknowledged, lastMillis int64
}

func openStream(ctx context.Context, tx *sql.Tx, client string) (stream, error) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO streams(client_id,incarnation,key) VALUES (?1,?2,?3)",
		client, newMachineID(), key); err != nil {
		return stream{}, remoteprotocol.StateUnavailable(err)
	}
	var value stream
	if err := tx.QueryRowContext(ctx, "SELECT incarnation,key,tip,floor,observed,acknowledged,last_ms FROM streams WHERE client_id=?1",
		client).Scan(&value.incarnation, &value.key, &value.tip, &value.floor, &value.observed, &value.acknowledged, &value.lastMillis); err != nil {
		return stream{}, remoteprotocol.StateUnavailable(err)
	}
	if len(value.key) != 32 || !remoteprotocol.CoreID(value.incarnation) || value.floor < 0 || value.observed < 0 ||
		value.acknowledged < 0 || value.lastMillis < 0 || value.floor > value.tip || value.observed > value.tip ||
		value.acknowledged > value.observed {
		return stream{}, remoteprotocol.StateUnavailable("invalid stream state")
	}
	return value, nil
}

func cursorBytes(ctx context.Context, tx *sql.Tx, client string, current stream, header []byte) ([]byte, error) {
	var machine string
	if err := tx.QueryRowContext(ctx, "SELECT machine_id FROM machine WHERE singleton=1").Scan(&machine); err != nil {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	framed, err := remoteprotocol.Frame([]byte("tmt-remote-cursor-v1"), []byte(machine), []byte(client), []byte(current.incarnation), header)
	if err != nil {
		return nil, remoteprotocol.StateUnavailable(err)
	}
	return framed, nil
}

func cursorMAC(key, message []byte) []byte {
	hash := hmac.New(sha256.New, key)
	hash.Write(message)
	return hash.Sum(nil)
}

func makeCursor(ctx context.Context, tx *sql.Tx, client string, current stream, position int64, at uint64) (string, error) {
	header := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, uint64(position)), at)
	framed, err := cursorBytes(ctx, tx, client, current, header)
	if err != nil {
		return "", err
	}
	return remoteprotocol.EncodeBase64URL(append(header, cursorMAC(current.key, framed)...)), nil
}

func cursorPosition(ctx context.Context, tx *sql.Tx, client string, current stream, token string, now uint64) (int64, error) {
	expired := remoteprotocol.NewError("REMOTE_CURSOR_EXPIRED", "Cursor unavailable; recover owned state.")
	raw, err := remoteprotocol.DecodeBinary(token, 48)
	if err != nil {
		return 0, expired
	}
	framed, err := cursorBytes(ctx, tx, client, current, raw[:16])
	if err != nil {
		return 0, err
	}
	if !hmac.Equal(cursorMAC(current.key, framed), raw[16:]) {
		return 0, expired
	}
	position := int64(binary.BigEndian.Uint64(raw[:8]))
	at := binary.BigEndian.Uint64(raw[8:16])
	if position < current.floor || position > current.tip || now > at && now-at >= day {
		return 0, expired
	}
	return position, nil
}

func pruneStream(ctx context.Context, tx *sql.Tx, client string, now uint64) error {
	cutoff := int64(-1)
	if now >= day {
		cutoff = int64(now - day)
	}
	var expired sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT MAX(position) FROM entries WHERE client_id=?1 AND at_ms<=?2",
		client, cutoff).Scan(&expired); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE streams SET floor=MAX(floor,acknowledged,?2) WHERE client_id=?1",
		client, expired.Int64); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return dropBelowFloor(ctx, tx, client)
}

func dropBelowFloor(ctx context.Context, tx *sql.Tx, client string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM entries WHERE client_id=?1 AND position<=(SELECT floor FROM streams WHERE client_id=?1)",
		client); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// makeRoomForEntry drops the oldest entries so one more fits. An entry is
// delivery metadata, not the once-only fence, so a full stream never refuses
// work: a cursor behind the new floor takes the expired-cursor recovery.
func makeRoomForEntry(ctx context.Context, tx *sql.Tx, client string) error {
	var entries int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM entries WHERE client_id=?1", client).Scan(&entries); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if entries < journalEntries {
		return nil
	}
	var lastDropped int64
	if err := tx.QueryRowContext(ctx, "SELECT position FROM entries WHERE client_id=?1 ORDER BY position LIMIT 1 OFFSET ?2",
		client, entries-journalEntries).Scan(&lastDropped); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE streams SET floor=MAX(floor,?2) WHERE client_id=?1", client, lastDropped); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return dropBelowFloor(ctx, tx, client)
}

// makeRoomForOperation drops ownership records that can no longer matter:
// rows left by reads, finished records past recovery and, over the limit, the
// oldest finished sends. Held, dispatching and uncertain records are live
// work and never dropped; a send under a dropped ID asks Core for that
// operation ID before creating anything, so dropping cannot resend.
func makeRoomForOperation(ctx context.Context, tx *sql.Tx, client string, now uint64) error {
	horizon := int64(0)
	if now > recoveryHorizon {
		horizon = int64(now - recoveryHorizon)
	}
	for _, statement := range []struct {
		query  string
		values []any
	}{
		{"DELETE FROM operations WHERE client_id=?1 AND operation!='dispatch.create'", []any{client}},
		{"DELETE FROM operations WHERE client_id=?1 AND " + finishedPhases + " AND updated_ms<=?2", []any{client, horizon}},
	} {
		if _, err := tx.ExecContext(ctx, statement.query, statement.values...); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
	}
	var operations int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM operations WHERE client_id=?1", client).Scan(&operations); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if operations >= journalOperations {
		if _, err := tx.ExecContext(ctx, "DELETE FROM operations WHERE id IN (SELECT id FROM operations WHERE client_id=?1 AND operation='dispatch.create' AND "+
			finishedPhases+" ORDER BY updated_ms,id LIMIT ?2)", client, operations-journalOperations+1); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
	}
	return nil
}

func requireAuthority(ctx context.Context, tx *sql.Tx, grant remoteprotocol.Grant, now uint64) error {
	current, exists, err := grantIn(ctx, tx, grant.ClientID)
	if err != nil {
		return err
	}
	if !exists || current.Revision != grant.Revision || !current.LiveAt(now) {
		return remoteprotocol.NewError("REMOTE_CLOSED", "Device authority ended.")
	}
	return nil
}

// authorized begins a write transaction that has rechecked the persisted
// grant revision and liveness at now.
func (s *Store) authorized(ctx context.Context, grant remoteprotocol.Grant, now uint64) (*sql.Tx, context.CancelFunc, error) {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := requireAuthority(ctx, tx, grant, now); err != nil {
		tx.Rollback()
		cancel()
		return nil, nil, err
	}
	return tx, cancel, nil
}

// Intent is the digest of a signed request's operation and exact payload.
func Intent(message remoteprotocol.SignedMessage) ([sha256.Size]byte, error) {
	envelope := message.Envelope()
	framed, err := remoteprotocol.Frame([]byte(envelope.Operation), envelope.Payload)
	if err != nil {
		return [sha256.Size]byte{}, remoteprotocol.StateUnavailable(err)
	}
	return sha256.Sum256(framed), nil
}

func currentMember(ctx context.Context, tx *sql.Tx, client string) (string, error) {
	var member string
	err := tx.QueryRowContext(ctx, "SELECT member_id FROM member_machines WHERE client_id=?1 AND remote_id=(SELECT machine_id FROM machine WHERE singleton=1)",
		client).Scan(&member)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errMemberClosed()
	}
	if err != nil {
		return "", remoteprotocol.StateUnavailable(err)
	}
	return member, nil
}

func errMemberClosed() *remoteprotocol.Error {
	return remoteprotocol.NewError("REMOTE_CLOSED", "Operation belongs to an unavailable or previous member.")
}

type storedOwned struct {
	client string
	member sql.NullString
	digest []byte
	owned  Owned
	time   uint64
}

func readOwned(ctx context.Context, tx *sql.Tx, id string) (storedOwned, bool, error) {
	var stored storedOwned
	var receipt, references string
	var updated int64
	err := tx.QueryRowContext(ctx, "SELECT client_id,operation,digest,phase,receipt,frozen,references_json,updated_ms,member_id FROM operations WHERE id=?1",
		id).Scan(&stored.client, &stored.owned.Operation, &stored.digest, &stored.owned.Phase, &receipt, &stored.owned.Frozen,
		&references, &updated, &stored.member)
	if errors.Is(err, sql.ErrNoRows) {
		return storedOwned{}, false, nil
	}
	if err != nil {
		return storedOwned{}, false, remoteprotocol.StateUnavailable(err)
	}
	if updated < 0 || !jsontext.Value(receipt).IsValid() || json.Unmarshal([]byte(references), &stored.owned.References) != nil {
		return storedOwned{}, false, remoteprotocol.StateUnavailable("invalid ownership record")
	}
	stored.owned.ID, stored.owned.Receipt, stored.time = id, jsontext.Value(receipt), uint64(updated)
	return stored, true, nil
}

// auditEvent is immutable metadata committed with its owning state change.
type auditEvent struct {
	time        uint64
	client      string
	request     string
	operation   string
	operationID string
	resources   []string
	digest      []byte
	revision    uint64
	decision    string
	code        string
}

func messageEvent(grant remoteprotocol.Grant, message remoteprotocol.SignedMessage, digest []byte, now uint64, decision, code string) auditEvent {
	envelope := message.Envelope()
	event := auditEvent{time: now, client: grant.ClientID, request: envelope.ID, operation: envelope.Operation,
		digest: digest, revision: grant.Revision, decision: decision, code: code}
	if envelope.Operation == "dispatch.create" {
		event.operationID = envelope.ID
	}
	return event
}

func appendAudit(ctx context.Context, tx *sql.Tx, event auditEvent) error {
	unsupported := event.decision == "refused" && event.operation == "unsupported" && event.operationID == "" && len(event.resources) == 0
	valid := remoteprotocol.CoreID(event.client) && remoteprotocol.CoreID(event.request) &&
		(event.operationID == "" || remoteprotocol.CoreID(event.operationID)) && len(event.resources) <= 256 &&
		len(event.digest) == 32 && (event.revision != 0 || unsupported) && event.revision <= maxSafeInt && event.time <= maxSafeInt
	for _, id := range event.resources {
		valid = valid && remoteprotocol.CoreID(id)
	}
	switch event.decision {
	case "committed", "adopted", "refused", "dispatching", "held", "accepted", "uncertain", "cancelled":
	default:
		valid = false
	}
	if !valid {
		return remoteprotocol.StateUnavailable("invalid audit metadata")
	}
	cutoff := int64(-1)
	if event.time >= recoveryHorizon {
		cutoff = int64(event.time - recoveryHorizon)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM audit WHERE at_ms<=?1", cutoff); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM audit WHERE position IN (SELECT position FROM audit ORDER BY position DESC LIMIT -1 OFFSET ?1)",
		auditRecords-1); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	operation := "unsupported"
	if _, ok := remoteprotocol.LookupOperation(event.operation); ok || event.operation == "remote.pair" {
		operation = event.operation
	}
	code := event.code
	if len(code) > 64 || bytes.ContainsFunc([]byte(code), func(r rune) bool { return (r < 'A' || r > 'Z') && r != '_' }) {
		code = "REMOTE_STATE_UNAVAILABLE"
	}
	resources := event.resources
	if resources == nil {
		resources = []string{}
	}
	encoded, err := json.Marshal(resources)
	if err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	var operationID sql.NullString
	if event.operationID != "" {
		operationID = sql.NullString{String: event.operationID, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit(at_ms,client_id,envelope_id,operation,operation_id,resources_json,
		digest,grant_revision,decision,code) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10)`,
		int64(event.time), event.client, event.request, operation, operationID, string(encoded), event.digest,
		int64(event.revision), event.decision, code); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

// Adopt commits the sanitized metadata entry and the ownership record of an
// effect request, with frozen send bytes for dispatch.create, before any
// bounded Core call. A retried ID with the same intent returns its record.
func (s *Store) Adopt(ctx context.Context, grant remoteprotocol.Grant, message remoteprotocol.SignedMessage, frozen []byte,
	resources []string, metadata []byte, now uint64) (Owned, error) {
	envelope := message.Envelope()
	digest, err := Intent(message)
	if err != nil {
		return Owned{}, err
	}
	operation, registered := remoteprotocol.LookupOperation(envelope.Operation)
	send := envelope.Operation == "dispatch.create"
	valid := envelope.ClientID == grant.ClientID && envelope.Kind == "request" && registered &&
		operation.Class == remoteprotocol.ClassEffect && send == (frozen != nil) && len(resources) <= 256 &&
		len(metadata) <= remoteprotocol.MetadataBytes
	for _, id := range resources {
		valid = valid && remoteprotocol.CoreID(id)
	}
	if !valid {
		return Owned{}, remoteprotocol.StateUnavailable("invalid adoption")
	}
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return Owned{}, err
	}
	defer cancel()
	defer tx.Rollback()
	member, err := currentMember(ctx, tx, grant.ClientID)
	if err != nil {
		return Owned{}, err
	}
	var management bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM management_receipts WHERE id=?1)", envelope.ID).Scan(&management); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	if management {
		return Owned{}, remoteprotocol.NewError("REMOTE_INTENT_CONFLICT", "Request ID belongs to a management intent.")
	}
	if stored, exists, err := readOwned(ctx, tx, envelope.ID); err != nil {
		return Owned{}, err
	} else if exists {
		if stored.client != grant.ClientID || stored.owned.Operation != envelope.Operation || !bytes.Equal(stored.digest, digest[:]) {
			return Owned{}, remoteprotocol.NewError("REMOTE_INTENT_CONFLICT", "Request ID or intent conflicts.")
		}
		if !stored.member.Valid || stored.member.String != member {
			return Owned{}, errMemberClosed()
		}
		if now > stored.time && now-stored.time >= recoveryHorizon {
			return Owned{}, remoteprotocol.StateUnavailable("recovery horizon")
		}
		return stored.owned, nil
	}
	current, err := openStream(ctx, tx, grant.ClientID)
	if err != nil {
		return Owned{}, err
	}
	for _, step := range []func() error{
		func() error { return pruneStream(ctx, tx, grant.ClientID, now) },
		func() error { return makeRoomForEntry(ctx, tx, grant.ClientID) },
		func() error { return makeRoomForOperation(ctx, tx, grant.ClientID, now) },
	} {
		if err := step(); err != nil {
			return Owned{}, err
		}
	}
	var operations, held, total int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(length(frozen)),0) FROM operations WHERE client_id=?1",
		grant.ClientID).Scan(&operations, &held); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(length(frozen)),0) FROM operations").Scan(&total); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	size := int64(len(frozen))
	if total+size > 4*frozenBytes || operations >= journalOperations || held+size > frozenBytes {
		return Owned{}, remoteprotocol.StateUnavailable("journal capacity")
	}
	phase := "observed"
	if send {
		if err := charge(ctx, tx, grant.ClientID, sendCharge, now); err != nil {
			return Owned{}, err
		}
		phase = "dispatching"
		if grant.Mode == "hold" {
			var outstanding int64
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM operations WHERE client_id=?1 AND phase='held'",
				grant.ClientID).Scan(&outstanding); err != nil {
				return Owned{}, remoteprotocol.StateUnavailable(err)
			}
			if outstanding >= HeldBudget {
				return Owned{}, remoteprotocol.NewError("REMOTE_RATE_LIMITED", "Outstanding hold capacity exhausted.")
			}
			phase = "held"
		}
	}
	receipt := Receipt(envelope.ID, envelope.Operation, phase)
	event := messageEvent(grant, message, digest[:], now, "adopted", "")
	event.resources = resources
	if err := appendAudit(ctx, tx, event); err != nil {
		return Owned{}, err
	}
	if current.tip == 1<<63-1 {
		return Owned{}, remoteprotocol.StateUnavailable("stream exhausted")
	}
	current.tip++
	if resources == nil {
		resources = []string{}
	}
	references, err := json.Marshal(resources)
	if err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,
		references_json,session_id,grant_revision,member_id) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12)`,
		envelope.ID, grant.ClientID, envelope.Operation, digest[:], frozen, phase, string(receipt), int64(now),
		string(references), envelope.SessionID, int64(grant.Revision), member); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	at := max(int64(now), current.lastMillis)
	if _, err := tx.ExecContext(ctx, "INSERT INTO entries VALUES (?1,?2,?3,?4)", grant.ClientID, current.tip, metadata, at); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE streams SET tip=?2,last_ms=?3 WHERE client_id=?1", grant.ClientID, current.tip, at); err != nil {
		return Owned{}, remoteprotocol.StateUnavailable(err)
	}
	if err := commit(tx); err != nil {
		return Owned{}, err
	}
	return Owned{ID: envelope.ID, Operation: envelope.Operation, Phase: phase, Receipt: receipt,
		Frozen: bytes.Clone(frozen), References: resources}, nil
}

// Receipt is the ownership receipt {"requestEnvelopeId","operation","state"}
// in native member order.
func Receipt(id, operation, phase string) jsontext.Value {
	encoded, _ := json.Marshal(struct {
		RequestEnvelopeID string `json:"requestEnvelopeId"`
		Operation         string `json:"operation"`
		State             string `json:"state"`
	}{id, operation, phase})
	return encoded
}

// OwnedRecord reads the device's current ownership record for id.
func (s *Store) OwnedRecord(ctx context.Context, grant remoteprotocol.Grant, id string, now uint64) (Owned, error) {
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return Owned{}, err
	}
	defer cancel()
	defer tx.Rollback()
	stored, exists, err := readOwned(ctx, tx, id)
	if err != nil {
		return Owned{}, err
	}
	if !exists {
		return Owned{}, fmt.Errorf("%w: %w", ErrOwnedUnavailable, remoteprotocol.StateUnavailable("owned state absent"))
	}
	member, err := currentMember(ctx, tx, grant.ClientID)
	if err != nil {
		return Owned{}, err
	}
	if stored.client != grant.ClientID || !stored.member.Valid || stored.member.String != member ||
		now > stored.time && now-stored.time >= recoveryHorizon {
		return Owned{}, fmt.Errorf("%w: %w", ErrOwnedUnavailable, remoteprotocol.StateUnavailable("owned state unavailable"))
	}
	return stored.owned, nil
}

// PageEntry is one journal entry and the cursor just after it.
type PageEntry struct {
	Cursor   string         `json:"cursor"`
	Envelope jsontext.Value `json:"envelope"`
}

// Page is a subscribe response payload, in native member order.
type Page struct {
	Entries    []PageEntry `json:"entries"`
	NextCursor string      `json:"nextCursor"`
	Reason     string      `json:"reason"`
	HasMore    bool        `json:"hasMore"`
}

// JournalPage reads up to limit entries after token (or the floor) and
// records them as observed.
func (s *Store) JournalPage(ctx context.Context, grant remoteprotocol.Grant, token *string, limit int, now uint64) (Page, error) {
	if limit < 1 || limit > 50 {
		return Page{}, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid subscribe limit.")
	}
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return Page{}, err
	}
	defer cancel()
	defer tx.Rollback()
	if err := pruneStream(ctx, tx, grant.ClientID, now); err != nil {
		return Page{}, err
	}
	current, err := openStream(ctx, tx, grant.ClientID)
	if err != nil {
		return Page{}, err
	}
	start, next := current.floor, ""
	if token != nil {
		if start, err = cursorPosition(ctx, tx, grant.ClientID, current, *token, now); err != nil {
			return Page{}, err
		}
		next = *token
	} else if next, err = makeCursor(ctx, tx, grant.ClientID, current, start, now); err != nil {
		return Page{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT position,envelope FROM entries WHERE client_id=?1 AND position>?2 ORDER BY position LIMIT ?3",
		grant.ClientID, start, limit)
	if err != nil {
		return Page{}, remoteprotocol.StateUnavailable(err)
	}
	type row struct {
		position int64
		envelope []byte
	}
	var found []row
	for rows.Next() {
		var value row
		if err := rows.Scan(&value.position, &value.envelope); err != nil {
			rows.Close()
			return Page{}, remoteprotocol.StateUnavailable(err)
		}
		found = append(found, value)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return Page{}, remoteprotocol.StateUnavailable(err)
	}
	page := Page{Entries: []PageEntry{}}
	last := start
	for _, value := range found {
		envelope := jsontext.Value(value.envelope)
		if err := envelope.Compact(); err != nil {
			return Page{}, remoteprotocol.StateUnavailable(err)
		}
		last = value.position
		if next, err = makeCursor(ctx, tx, grant.ClientID, current, value.position, now); err != nil {
			return Page{}, err
		}
		page.Entries = append(page.Entries, PageEntry{Cursor: next, Envelope: envelope})
	}
	if _, err := tx.ExecContext(ctx, "UPDATE streams SET observed=MAX(observed,?2) WHERE client_id=?1", grant.ClientID, last); err != nil {
		return Page{}, remoteprotocol.StateUnavailable(err)
	}
	if err := commit(tx); err != nil {
		return Page{}, err
	}
	page.NextCursor, page.Reason, page.HasMore = next, "timeout", last < current.tip
	if last > start {
		page.Reason = "changed"
	}
	return page, nil
}

// Ack records that the device acknowledged entries through token, which it
// must already have observed.
func (s *Store) Ack(ctx context.Context, grant remoteprotocol.Grant, token string, now uint64) error {
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	current, err := openStream(ctx, tx, grant.ClientID)
	if err != nil {
		return err
	}
	position, err := cursorPosition(ctx, tx, grant.ClientID, current, token, now)
	if err != nil {
		return err
	}
	if position > current.observed {
		return remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Cannot acknowledge unseen entries.")
	}
	if _, err := tx.ExecContext(ctx, "UPDATE streams SET acknowledged=MAX(acknowledged,?2) WHERE client_id=?1",
		grant.ClientID, position); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return commit(tx)
}

// RecordRefusal audits a refused authenticated request under the device's
// current authority.
func (s *Store) RecordRefusal(ctx context.Context, grant remoteprotocol.Grant, message remoteprotocol.SignedMessage, code string, now uint64) error {
	digest, err := Intent(message)
	if err != nil {
		return err
	}
	tx, cancel, err := s.authorized(ctx, grant, now)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := appendAudit(ctx, tx, messageEvent(grant, message, digest[:], now, "refused", code)); err != nil {
		return err
	}
	return commit(tx)
}
