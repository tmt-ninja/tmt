package storage

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"slices"
	"strings"
	"sync"
)

// Schema owns the migration SQL. The rollback test pins the original Rust bytes.
//
//go:embed schema/*.sql
var Schema embed.FS

// Embed the approved Go migration owners themselves so that the exporter
// describes the compiled binary even outside a source checkout.
//
//go:embed schema.go migration_names.go migrations.go migration_rebuilds.go hook_queue_schema.go hook_queue_bootstrap.go
var compiledSchemaOwners embed.FS

type CompiledSchemaSource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// CompiledSchemaSources hashes the SQL and Go owners at their repository paths.
// The preparation caller binds the resulting evidence to its captured cut.
func CompiledSchemaSources() ([]CompiledSchemaSource, error) {
	const owner = "go/internal/adapters/storage/"
	var sources []CompiledSchemaSource
	for _, input := range []struct {
		files embed.FS
		dir   string
	}{{Schema, "schema"}, {compiledSchemaOwners, "."}} {
		entries, err := fs.ReadDir(input.files, input.dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if input.dir != "." {
				name = input.dir + "/" + name
			}
			body, err := input.files.ReadFile(name)
			if err != nil {
				return nil, err
			}
			digest := sha256.Sum256(body)
			sources = append(sources, CompiledSchemaSource{Path: owner + name, SHA256: hex.EncodeToString(digest[:])})
		}
	}
	slices.SortFunc(sources, func(a, b CompiledSchemaSource) int { return strings.Compare(a.Path, b.Path) })
	return sources, nil
}

// Digest v1 is an optional set of additive tables. The pinned Rust rollback
// binary rejects any shared migration beyond 103. Never rewrite that ledger
// or change existing tables. The first opted-in write provisions all three
// tables in the caller's transaction. A failed write leaves no partial store.
const digestSchemaV1 = `
-- Effective priority is frozen at request admission, including a downgraded urgent request.
CREATE TABLE digest_priorities (
 request_id TEXT PRIMARY KEY REFERENCES request_attempts(request_id) ON DELETE CASCADE,
 requested TEXT NOT NULL CHECK(requested IN ('urgent','normal','low')),
 effective TEXT NOT NULL CHECK(effective IN ('urgent','normal','low')),
 eligible_ms INTEGER NOT NULL CHECK(eligible_ms >= 0)
) STRICT;

-- A revision stores the complete effective team definition and its sparse seat patches.
CREATE TABLE digest_rule_revisions (
 team_id TEXT NOT NULL,
 rule_id TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(revision > 0),
 actor_id TEXT NOT NULL,
 changed_ms INTEGER NOT NULL,
 reason TEXT NOT NULL,
 operation TEXT NOT NULL,
 seat_id TEXT NOT NULL,
 document TEXT NOT NULL,
 PRIMARY KEY(team_id,rule_id,revision)
) STRICT;

CREATE TABLE digest_rule_events (
 team_id TEXT NOT NULL,
 rule_id TEXT NOT NULL,
 revision INTEGER NOT NULL,
 seat_id TEXT NOT NULL,
 event_id TEXT NOT NULL,
 observed_ms INTEGER NOT NULL,
 outcome TEXT NOT NULL,
 evidence TEXT NOT NULL,
 PRIMARY KEY(team_id,rule_id,seat_id,event_id),
 FOREIGN KEY(team_id,rule_id,revision) REFERENCES digest_rule_revisions(team_id,rule_id,revision)
) STRICT;
CREATE INDEX digest_rule_events_window ON digest_rule_events(seat_id,observed_ms);
CREATE TRIGGER digest_priorities_advances_change_cursor_on_insert AFTER INSERT ON digest_priorities
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_priorities_advances_change_cursor_on_update AFTER UPDATE ON digest_priorities
WHEN OLD.request_id IS NOT NEW.request_id
 OR OLD.requested IS NOT NEW.requested
 OR OLD.effective IS NOT NEW.effective
 OR OLD.eligible_ms IS NOT NEW.eligible_ms
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_priorities_advances_change_cursor_on_delete AFTER DELETE ON digest_priorities
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_revisions
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_update AFTER UPDATE ON digest_rule_revisions
WHEN OLD.team_id IS NOT NEW.team_id
 OR OLD.rule_id IS NOT NEW.rule_id
 OR OLD.revision IS NOT NEW.revision
 OR OLD.actor_id IS NOT NEW.actor_id
 OR OLD.changed_ms IS NOT NEW.changed_ms
 OR OLD.reason IS NOT NEW.reason
 OR OLD.operation IS NOT NEW.operation
 OR OLD.seat_id IS NOT NEW.seat_id
 OR OLD.document IS NOT NEW.document
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_revisions_advances_change_cursor_on_delete AFTER DELETE ON digest_rule_revisions
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_events
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_update AFTER UPDATE ON digest_rule_events
WHEN OLD.team_id IS NOT NEW.team_id
 OR OLD.rule_id IS NOT NEW.rule_id
 OR OLD.revision IS NOT NEW.revision
 OR OLD.seat_id IS NOT NEW.seat_id
 OR OLD.event_id IS NOT NEW.event_id
 OR OLD.observed_ms IS NOT NEW.observed_ms
 OR OLD.outcome IS NOT NEW.outcome
 OR OLD.evidence IS NOT NEW.evidence
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER digest_rule_events_advances_change_cursor_on_delete AFTER DELETE ON digest_rule_events
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
`

// Use SQLite's own stored representation, including the exact trigger bodies.
// Only the independent reference is cached. Recheck the live schema inside
// each transaction so a replacement or edit cannot inherit a prior approval.
var digestReference = schemaReference(digestSchemaV1, digestObjects)

func schemaReference(ddl string, objects func(records) ([]schemaObject, error)) func() ([]schemaObject, error) {
	return sync.OnceValues(func() ([]schemaObject, error) {
		db, err := openSQLitePool(":memory:")
		if err != nil {
			return nil, err
		}
		defer db.Close()
		var want []schemaObject
		err = transactOn(context.Background(), db.BeginTx, false, func(r records) error {
			if _, err := r.exec(ddl); err != nil {
				return err
			}
			var err error
			want, err = objects(r)
			return err
		})
		return want, err
	})
}

func digestObjects(r records) ([]schemaObject, error) {
	// Three tables, one explicit index and nine triggers, plus one row to detect extras.
	return scanRows(r, `SELECT type,name,tbl_name,sql FROM main.sqlite_schema
 WHERE sql IS NOT NULL AND (tbl_name COLLATE NOCASE IN ('digest_priorities','digest_rule_revisions','digest_rule_events')
 OR name COLLATE NOCASE = 'digest_rule_events_window'
 OR lower(name) GLOB 'digest_priorities_advances_change_cursor_on_*'
 OR lower(name) GLOB 'digest_rule_revisions_advances_change_cursor_on_*'
 OR lower(name) GLOB 'digest_rule_events_advances_change_cursor_on_*')
 ORDER BY type,name LIMIT 14`, scanSchemaObject)
}

func optionalTables(r records, create bool, ddl string, objects func(records) ([]schemaObject, error), reference func() ([]schemaObject, error), code, message string) (bool, error) {
	actual, err := objects(r)
	if err != nil {
		return false, err
	}
	if len(actual) == 0 {
		if !create {
			return false, nil
		}
		if _, err := r.exec(ddl); err != nil {
			return false, err
		}
		actual, err = objects(r)
		if err != nil {
			return false, err
		}
	}
	want, err := reference()
	if err != nil {
		return false, err
	}
	if !slices.Equal(actual, want) {
		return false, requestFailure(code, message, 1)
	}
	return true, nil
}

func digestTables(r records, create bool) (bool, error) {
	return optionalTables(r, create, digestSchemaV1, digestObjects, digestReference,
		"DIGEST_STORAGE_INCOMPATIBLE", "Digest storage differs from the supported v1 definitions. No changes were applied.")
}

// A sent pin owns its snapshot after ordinary request expiry. Provision only
// on first use, leaving the rollback ledger and original tables unchanged.
const sentPinSchema = `
CREATE TABLE kept_messages (
 owner_id TEXT NOT NULL REFERENCES identities(id),
 request_id TEXT NOT NULL,
 member_id TEXT NOT NULL REFERENCES identities(id),
 at_ms INTEGER NOT NULL CHECK(at_ms BETWEEN 1 AND 9007199254740991),
 body TEXT NOT NULL,
 PRIMARY KEY(owner_id,request_id)
) STRICT;
CREATE TRIGGER kept_messages_advances_change_cursor_on_insert AFTER INSERT ON kept_messages
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER kept_messages_advances_change_cursor_on_update AFTER UPDATE ON kept_messages
WHEN OLD.owner_id IS NOT NEW.owner_id OR OLD.request_id IS NOT NEW.request_id
 OR OLD.member_id IS NOT NEW.member_id OR OLD.at_ms IS NOT NEW.at_ms OR OLD.body IS NOT NEW.body
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER kept_messages_advances_change_cursor_on_delete AFTER DELETE ON kept_messages
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
`

func sentPinObjects(r records) ([]schemaObject, error) {
	return scanRows(r, `SELECT type,name,tbl_name,sql FROM main.sqlite_schema WHERE sql IS NOT NULL
 AND (tbl_name COLLATE NOCASE='kept_messages' OR lower(name) GLOB 'kept_messages_advances_change_cursor_on_*')
 ORDER BY type,name LIMIT 5`, scanSchemaObject)
}

func scanSchemaObject(row scanner) (schemaObject, error) {
	var o schemaObject
	err := row.Scan(&o.kind, &o.name, &o.table, &o.definition)
	return o, err
}

var sentPinReference = schemaReference(sentPinSchema, sentPinObjects)

func sentPinTable(r records, create bool) (bool, error) {
	return optionalTables(r, create, sentPinSchema, sentPinObjects, sentPinReference,
		"KEEP_STORAGE_INCOMPATIBLE", "Unsupported kept message storage.")
}
