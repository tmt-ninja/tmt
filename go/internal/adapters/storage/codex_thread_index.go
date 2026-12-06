package storage

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	codexIndexUnavailable = core.CallerSessionIndexUnavailable
	codexIndexShape       = core.CallerSessionIndexShape
	codexNotRoot          = core.CallerSessionNotRoot
)

// codexThreadColumns are the threads columns the content query reads, with
// their captured shape (type, not-null, primary key). Each must appear
// exactly once; other columns are additive and ignored (#5494).
var codexThreadColumns = []codexThreadColumn{
	{"id", "TEXT", 0, 1}, {"rollout_path", "TEXT", 1, 0}, {"source", "TEXT", 1, 0},
}

// codexThreadParent links a thread attached to a parent (Codex 0.165). When
// the column exists a linked thread is not a root caller session.
var codexThreadParent = codexThreadColumn{"attached_thread_parent_id", "TEXT", 0, 0}

type codexThreadColumn struct {
	name, kind  string
	notNull, pk int64
}

// ReadCodexThreadRollout is native indexed_path: the rollout path of an
// exact root CLI or exec thread in Codex's state database, read without
// following a linked database, without waiting and without creating or
// repairing WAL state. Anything else refuses with its layer.
func ReadCodexThreadRollout(ctx context.Context, database, session string) (string, error) {
	info, err := os.Lstat(database)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(database) {
		return "", codexIndexUnavailable
	}
	base := strings.TrimSuffix(database, filepath.Ext(database))
	if exists(base+".sqlite-wal") && !exists(base+".sqlite-shm") {
		return "", codexIndexUnavailable
	}
	params := url.Values{"mode": {"ro"}, "readonly_shm": {"1"}, "_pragma": {"busy_timeout(0)"}}
	dsn := url.URL{Scheme: "file", Path: database, RawQuery: params.Encode()}
	name, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true})
	if err != nil {
		return "", codexIndexUnavailable
	}
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return "", codexIndexUnavailable
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return "", codexIndexUnavailable
	}
	defer conn.Close()
	rows, err := conn.QueryContext(ctx, "PRAGMA table_info(threads)")
	if err != nil {
		return "", codexIndexUnavailable
	}
	var columns []codexThreadColumn
	for rows.Next() {
		var cid int64
		var column codexThreadColumn
		var fallback sql.NullString
		if err := rows.Scan(&cid, &column.name, &column.kind, &column.notNull, &fallback, &column.pk); err != nil {
			_ = rows.Close()
			return "", codexIndexUnavailable
		}
		columns = append(columns, column)
	}
	if rows.Close() != nil || rows.Err() != nil {
		return "", codexIndexUnavailable
	}
	shaped := func(expected codexThreadColumn) (bool, error) {
		var found []codexThreadColumn
		for _, column := range columns {
			if column.name == expected.name {
				found = append(found, column)
			}
		}
		switch {
		case len(found) == 0:
			return false, nil
		case len(found) == 1 && found[0] == expected:
			return true, nil
		}
		return false, codexIndexShape
	}
	for _, expected := range codexThreadColumns {
		if ok, err := shaped(expected); err != nil || !ok {
			return "", codexIndexShape
		}
	}
	parent := "0"
	if ok, err := shaped(codexThreadParent); err != nil {
		return "", err
	} else if ok {
		parent = "attached_thread_parent_id IS NOT NULL"
	}
	var rollout, source string
	var linked bool
	err = conn.QueryRowContext(ctx, "SELECT rollout_path, source, "+parent+" FROM threads WHERE id = ?1", session).
		Scan(&rollout, &source, &linked)
	if err != nil {
		return "", codexIndexUnavailable
	}
	if linked || source != "cli" && source != "exec" {
		return "", codexNotRoot
	}
	return rollout, nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}
