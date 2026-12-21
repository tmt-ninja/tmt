package storagetest

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// EveryTable reads every table's rows from the database at path, read-only
// and without the implementation. It holds one connection for the whole
// read: opening SQLite parses the full schema, so a connection per table
// costs one schema parse per table.
func EveryTable(t *testing.T, ctx context.Context, path string) map[string][]map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", ReadOnlyOracleDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tables := QueryRows(t, ctx, db, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	out := make(map[string][]map[string]any, len(tables))
	for _, table := range tables {
		name := table["name"].(string)
		out[name] = QueryRows(t, ctx, db, `SELECT * FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	return out
}

// QueryRows reads the committed values directly, without running a CLI
// reconciliation. Order the query explicitly when comparing multiple rows.
func QueryRows(t *testing.T, ctx context.Context, db *sql.DB, statement string, args ...any) []map[string]any {
	t.Helper()
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			if data, ok := values[i].([]byte); ok {
				values[i] = string(data)
			}
			row[column] = values[i]
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
