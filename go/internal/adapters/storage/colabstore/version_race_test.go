package colabstore

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// betweenReads changes the space right after a reader's first answer.
type betweenReads struct {
	*sql.DB
	change func()
}

func (r *betweenReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	row := r.DB.QueryRowContext(ctx, query, args...)
	if r.change != nil {
		defer func() { r.change = nil }()
		_ = row.Err()
		r.change()
	}
	return row
}

// A command reads the format number while the serve writes the last page back
// (#8368). The space is then an ordinary one, not one of a newer Colab.
func TestTheLastWriteBackIsNoNewerFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "space.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	run := func(db *sql.DB, query string) {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	serve, command := open(), open()
	run(serve, "CREATE TABLE unwritten_pages(page TEXT PRIMARY KEY); INSERT INTO unwritten_pages VALUES('p'); PRAGMA user_version="+fmt.Sprint(unwrittenVersion))
	version, err := checkVersion(t.Context(), &betweenReads{command, func() {
		run(serve, "BEGIN; DELETE FROM unwritten_pages; PRAGMA user_version="+fmt.Sprint(SchemaVersion)+"; COMMIT")
	}}, path)
	if err != nil || version != SchemaVersion {
		t.Fatal(version, err)
	}
	// Without a listed page the number is the one of a newer Colab.
	run(serve, "PRAGMA user_version="+fmt.Sprint(unwrittenVersion))
	if _, err := checkVersion(t.Context(), command, path); err == nil {
		t.Fatal("a newer format was taken for this one")
	}
}
