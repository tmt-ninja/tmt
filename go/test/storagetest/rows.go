package storagetest

import (
	"context"
	"database/sql"
	"testing"
)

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
