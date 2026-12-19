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

// Schema owns the migration SQL. The schema test pins the persisted migration history.
//
//go:embed schema/*.sql
var Schema embed.FS

// Embed the approved Go migration owners themselves so that the exporter
// describes the compiled binary even outside a source checkout.
//
//go:embed schema.go migration_names.go migrations.go migration_baseline.go migration_rebuilds.go hook_queue_schema.go hook_queue_bootstrap.go baseline/core.sql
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
	}{{Schema, "schema"}, {compiledSchemaOwners, "."}, {compiledSchemaOwners, "baseline"}} {
		entries, err := fs.ReadDir(input.files, input.dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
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

const digestMigration = 108

// Use SQLite's own stored representation, including the exact trigger bodies.
// Only the independent reference is cached. Recheck the live schema inside
// each transaction so a replacement or edit cannot inherit a prior approval.
var digestReference = sync.OnceValues(func() ([]schemaObject, error) {
	body, err := migrationSQL(digestMigration)
	if err != nil {
		return nil, err
	}
	db, err := openSQLitePool(":memory:")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var want []schemaObject
	err = transactOn(context.Background(), db.BeginTx, false, func(r records) error {
		if _, err := r.exec(body); err != nil {
			return err
		}
		var err error
		want, err = digestObjects(r)
		return err
	})
	return want, err
})

func digestObjects(r records) ([]schemaObject, error) {
	// Three tables, one explicit index and nine triggers, plus one row to detect extras.
	return scanRows(r, `SELECT type,name,tbl_name,sql FROM main.sqlite_schema
 WHERE sql IS NOT NULL AND (tbl_name COLLATE NOCASE IN ('digest_priorities','digest_rule_revisions','digest_rule_events')
 OR name COLLATE NOCASE IN ('digest_priorities','digest_rule_revisions','digest_rule_events','digest_rule_events_window')
 OR lower(name) GLOB 'digest_priorities_advances_change_cursor_on_*'
 OR lower(name) GLOB 'digest_rule_revisions_advances_change_cursor_on_*'
 OR lower(name) GLOB 'digest_rule_events_advances_change_cursor_on_*')
 ORDER BY type,name LIMIT 14`, func(row scanner) (schemaObject, error) {
		var o schemaObject
		err := row.Scan(&o.kind, &o.name, &o.table, &o.definition)
		return o, err
	})
}

// Reads can observe an older store before migration. No request may
// provision or repair the schema, including on the first priority write.
func digestTables(r records, required bool) (bool, error) {
	actual, err := digestObjects(r)
	if err != nil {
		return false, err
	}
	if len(actual) == 0 && !required {
		var recorded bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM _migrations WHERE version=?)", digestMigration).Scan(&recorded); err != nil {
			return false, err
		}
		if !recorded {
			return false, nil
		}
	}
	want, err := digestReference()
	if err != nil {
		return false, err
	}
	if !slices.Equal(actual, want) {
		return false, incompatibleSchemaError{requestFailure("DIGEST_STORAGE_INCOMPATIBLE", "Digest storage differs from the supported v1 definitions. No changes were applied.", 1)}
	}
	return true, nil
}
