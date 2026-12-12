package remotestore

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// journalFixture prepares SQLite failure and capacity states independently;
// protocol admission is covered by the session package.
type journalFixture struct {
	t     *testing.T
	root  string
	store *Store
	grant remoteprotocol.Grant
	now   uint64
}

func newJournalFixture(t *testing.T) *journalFixture {
	t.Helper()
	root := t.TempDir()
	store, err := OpenServing(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := uint64(time.Now().UnixMilli())
	grant := remoteprotocol.Grant{ClientID: remoteprotocol.NewID(), PublicKey: [32]byte{7}, Kind: "cli", Origin: "cli",
		Name: "Test device", Agents: "all", Scopes: []string{"agents.read", "check.read", "results.read", "status.read", "talk"},
		Mode: "direct", IssuedAtMs: now, Revision: 1}
	if _, err := store.CommitGrant(t.Context(), grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	return &journalFixture{t: t, root: root, store: store, grant: grant, now: now}
}

// message is already-admitted syntax; its bytes are never published.
func (f *journalFixture) message() remoteprotocol.SignedMessage {
	f.t.Helper()
	machine, err := f.store.Machine(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"version": 1, "profile": "local-v1", "kind": "request", "id": remoteprotocol.NewID(),
		"correlationId": nil, "machineId": machine.ID, "windowId": remoteprotocol.NewID(), "clientId": f.grant.ClientID,
		"sessionId": remoteprotocol.NewID(), "sequence": "1", "timestampMs": f.now, "origin": "cli", "operation": "dispatch.create",
		"payload":   remoteprotocol.EncodeBase64URL([]byte(`{"message":"private prompt"}`)),
		"signature": remoteprotocol.EncodeBase64URL(make([]byte, 64))})
	message, ok := remoteprotocol.DecodeSignedMessage(body, 1024)
	if !ok {
		f.t.Fatal("fixture message did not decode")
	}
	return message
}

func (f *journalFixture) adopt(message remoteprotocol.SignedMessage, now uint64) (Owned, error) {
	return f.store.Adopt(f.t.Context(), f.grant, message, message.Envelope().Payload, nil, []byte("{}"), now)
}

func (f *journalFixture) count(table string) int {
	f.t.Helper()
	var rows int
	if err := f.store.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&rows); err != nil {
		f.t.Fatal(err)
	}
	return rows
}

func (f *journalFixture) exec(query string, values ...any) {
	f.t.Helper()
	if _, err := f.store.db.Exec(query, values...); err != nil {
		f.t.Fatal(err)
	}
}

// cursorAt mints a cursor for position as the stream owner would.
func (f *journalFixture) cursorAt(position int64) string {
	f.t.Helper()
	ctx := f.t.Context()
	tx, err := f.store.db.BeginTx(ctx, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback()
	current, err := openStream(ctx, tx, f.grant.ClientID)
	if err != nil {
		f.t.Fatal(err)
	}
	cursor, err := makeCursor(ctx, tx, f.grant.ClientID, current, position, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return cursor
}

// Native journal/tests.rs recovery_capacity_refuses_new_work_without_evicting_uncertain_work.
func TestRecoveryCapacityRefusesNewWorkWithoutEvictingUncertainWork(t *testing.T) {
	f := newJournalFixture(t)
	if _, err := f.adopt(f.message(), f.now); err != nil {
		t.Fatal(err)
	}
	f.exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<999)
		INSERT INTO operations(id,client_id,operation,digest,phase,receipt,updated_ms,member_id)
		SELECT printf('00000000-0000-4000-8000-%012x',x),?1,'dispatch.create',zeroblob(32),'uncertain','{}',?2,
		(SELECT member_id FROM member_machines WHERE client_id=?1) FROM n`, f.grant.ClientID, int64(f.now))
	if _, err := f.adopt(f.message(), f.now+recoveryHorizon+1); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("adoption at capacity = %v", err)
	}
	if operations, entries := f.count("operations"), f.count("entries"); operations != 1000 || entries != 1 {
		t.Fatalf("operations %d, entries %d", operations, entries)
	}
}

// Native journal/tests.rs opaque_cursor_cannot_ack_an_unobserved_position_or_another_client.
func TestOpaqueCursorCannotAckAnUnobservedPositionOrAnotherClient(t *testing.T) {
	f := newJournalFixture(t)
	ctx := t.Context()
	if _, err := f.adopt(f.message(), f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Ack(ctx, f.grant, f.cursorAt(1), f.now); remoteCode(err) != "REMOTE_INPUT_INVALID" {
		t.Fatalf("ack of an unseen entry = %v", err)
	}
	page, err := f.store.JournalPage(ctx, f.grant, nil, 50, f.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Ack(ctx, f.grant, page.NextCursor, f.now); err != nil {
		t.Fatal(err)
	}
	other := f.grant
	other.ClientID, other.PublicKey = remoteprotocol.NewID(), [32]byte{8}
	if _, err := f.store.CommitGrant(ctx, other, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Ack(ctx, other, page.NextCursor, f.now); remoteCode(err) != "REMOTE_CURSOR_EXPIRED" {
		t.Fatalf("another client's cursor = %v", err)
	}
	if _, err := f.store.JournalPage(ctx, f.grant, nil, 50, f.now); err != nil {
		t.Fatal(err)
	}
	if entries, operations := f.count("entries"), f.count("operations"); entries != 0 || operations != 1 {
		t.Fatalf("entries %d, operations %d after the acknowledged page", entries, operations)
	}
}

// Native journal/tests.rs expired_completed_id_is_not_adopted_again_after_metadata_eviction.
func TestExpiredCompletedIDIsNotAdoptedAgainAfterMetadataEviction(t *testing.T) {
	f := newJournalFixture(t)
	message := f.message()
	if _, err := f.adopt(message, f.now); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE operations SET phase='accepted',frozen=NULL")
	if _, err := f.store.JournalPage(t.Context(), f.grant, nil, 50, f.now+recoveryHorizon); err != nil {
		t.Fatal(err)
	}
	if entries := f.count("entries"); entries != 0 {
		t.Fatalf("entries after a day = %d", entries)
	}
	if _, err := f.adopt(message, f.now+recoveryHorizon); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("re-adoption past recovery = %v", err)
	}
	if operations, audit := f.count("operations"), f.count("audit WHERE operation!='remote.pair'"); operations != 1 || audit != 1 {
		t.Fatalf("operations %d, adoption audit %d", operations, audit)
	}
}

// Native journal/tests.rs send_budget_survives_restart_and_an_explicit_retry_spends_once.
func TestSendBudgetSurvivesRestartAndAnExplicitRetrySpendsOnce(t *testing.T) {
	f := newJournalFixture(t)
	for range sendBudget {
		message := f.message()
		for range 2 {
			if _, err := f.adopt(message, f.now); err != nil {
				t.Fatal(err)
			}
		}
	}
	next := f.message()
	f.store.Close()
	store, err := OpenServing(t.Context(), f.root)
	if err != nil {
		t.Fatal(err)
	}
	f.store = store
	if _, err := store.Adopt(t.Context(), f.grant, next, []byte("frozen"), nil, []byte("{}"), f.now); remoteCode(err) != "REMOTE_RATE_LIMITED" {
		t.Fatalf("send past the budget after restart = %v", err)
	}
	if operations := f.count("operations"); operations != sendBudget {
		t.Fatalf("operations = %d", operations)
	}
}

// Native journal/tests.rs audit_age_and_count_retention_roll_back_with_failed_adoption.
func TestAuditAgeAndCountRetentionRollBackWithFailedAdoption(t *testing.T) {
	f := newJournalFixture(t)
	f.exec("DELETE FROM audit")
	f.exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<100001)
		INSERT INTO audit(position,at_ms,client_id,envelope_id,operation,resources_json,digest,grant_revision,decision,code)
		SELECT x,CASE WHEN x=1 THEN ?1 ELSE ?2 END,?3,?3,'capabilities','[]',zeroblob(32),1,'refused','REMOTE_CLOSED' FROM n`,
		int64(f.now-recoveryHorizon), int64(f.now), f.grant.ClientID)
	f.exec("CREATE TRIGGER retention_fault BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'fixture fault'); END;")
	message := f.message()
	if _, err := f.adopt(message, f.now); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("adoption with a failing audit = %v", err)
	}
	if audit := f.count("audit"); audit != 100001 {
		t.Fatalf("audit after rollback = %d", audit)
	}
	for _, table := range []string{"operations", "entries", "budgets", "streams"} {
		if rows := f.count(table); rows != 0 {
			t.Fatalf("%s after rollback = %d", table, rows)
		}
	}
	f.exec("DROP TRIGGER retention_fault")
	if _, err := f.adopt(message, f.now); err != nil {
		t.Fatal(err)
	}
	if audit := f.count("audit"); audit != auditRecords {
		t.Fatalf("audit after retention = %d", audit)
	}
	var position, at int64
	if err := f.store.db.QueryRow("SELECT MIN(position),MIN(at_ms) FROM audit").Scan(&position, &at); err != nil ||
		position != 3 || at != int64(f.now) {
		t.Fatalf("audit bounds = %d %d, %v", position, at, err)
	}
	var metadata string
	if err := f.store.db.QueryRow(`SELECT client_id||envelope_id||operation||COALESCE(operation_id,'')||resources_json||decision||code
		FROM audit ORDER BY position DESC LIMIT 1`).Scan(&metadata); err != nil || strings.Contains(metadata, "private prompt") {
		t.Fatalf("audit metadata = %q, %v", metadata, err)
	}
}

// Native journal/tests.rs eviction_moves_the_floor_so_older_cursors_expire_and_the_floor_cursor_stays_valid.
func TestEvictionMovesTheFloorSoOlderCursorsExpireAndTheFloorCursorStaysValid(t *testing.T) {
	f := newJournalFixture(t)
	f.exec("INSERT INTO streams(client_id,incarnation,key,tip,last_ms) VALUES (?1,?2,zeroblob(32),1000,?3)",
		f.grant.ClientID, remoteprotocol.NewID(), int64(f.now))
	f.exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1000)
		INSERT INTO entries(client_id,position,envelope,at_ms) SELECT ?1,x,CAST('{}' AS BLOB),?2 FROM n`, f.grant.ClientID, int64(f.now))
	if _, err := f.adopt(f.message(), f.now); err != nil {
		t.Fatal(err)
	}
	if entries := f.count("entries"); entries != 1000 {
		t.Fatalf("entries = %d", entries)
	}
	var floor int64
	if err := f.store.db.QueryRow("SELECT floor FROM streams WHERE client_id=?1", f.grant.ClientID).Scan(&floor); err != nil || floor != 1 {
		t.Fatalf("floor = %d, %v", floor, err)
	}
	below, atFloor := f.cursorAt(0), f.cursorAt(1)
	if _, err := f.store.JournalPage(t.Context(), f.grant, &below, 50, f.now); remoteCode(err) != "REMOTE_CURSOR_EXPIRED" {
		t.Fatalf("cursor below the floor = %v", err)
	}
	page, err := f.store.JournalPage(t.Context(), f.grant, &atFloor, 50, f.now)
	if err != nil || len(page.Entries) != 50 {
		t.Fatalf("page at the floor = %d, %v", len(page.Entries), err)
	}
}

// Native journal/tests.rs owned_read_provenance_separates_unavailable_from_store_failure_without_wire_changes.
func TestOwnedReadProvenanceSeparatesUnavailableFromStoreFailure(t *testing.T) {
	f := newJournalFixture(t)
	ctx := t.Context()
	wire := func(err error) string {
		var coded *remoteprotocol.Error
		if !errors.As(err, &coded) {
			t.Fatalf("not a Remote error: %v", err)
		}
		return coded.Code + ": " + coded.Message
	}
	_, absent := f.store.OwnedRecord(ctx, f.grant, remoteprotocol.NewID(), f.now)
	if !errors.Is(absent, ErrOwnedUnavailable) || wire(absent) != wire(remoteprotocol.StateUnavailable("owned state absent")) {
		t.Fatalf("absent record = %v", absent)
	}
	owned, err := f.adopt(f.message(), f.now)
	if err != nil {
		t.Fatal(err)
	}
	other := f.grant
	other.ClientID, other.PublicKey = remoteprotocol.NewID(), [32]byte{8}
	if _, err := f.store.CommitGrant(ctx, other, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	_, foreign := f.store.OwnedRecord(ctx, other, owned.ID, f.now)
	_, expired := f.store.OwnedRecord(ctx, f.grant, owned.ID, f.now+recoveryHorizon)
	for _, err := range []error{foreign, expired} {
		if !errors.Is(err, ErrOwnedUnavailable) || wire(err) != wire(remoteprotocol.StateUnavailable("owned state unavailable")) {
			t.Fatalf("unavailable record = %v", err)
		}
	}
	f.exec("ALTER TABLE operations RENAME TO unavailable_operations")
	_, failure := f.store.OwnedRecord(ctx, f.grant, owned.ID, f.now)
	if errors.Is(failure, ErrOwnedUnavailable) || remoteCode(failure) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("store failure = %v", failure)
	}
}
