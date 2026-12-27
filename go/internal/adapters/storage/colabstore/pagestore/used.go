package pagestore

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// copiedTables have what every page has that somebody opened. The page itself
// says what is in them, once it is written back. The last ones name no page.
var copiedTables = []string{"pages", "parts", "changes", "writers", "devices", "outside", "store", "guest_devices"}

// Used reports whether the store has more of a page than the page itself: a
// deleted block, an earlier version, a guest. A table that is not known here
// counts too.
func (s *Store) Used(ctx context.Context, page string) (used bool, err error) {
	return used, s.alone(ctx, func(tx *sql.Tx) error {
		var names []string
		err := each(ctx, tx, func(rows *sql.Rows) error {
			var name string
			err := rows.Scan(&name)
			names = append(names, name)
			return err
		}, "SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\'")
		for _, name := range names {
			if err != nil || used {
				break
			}
			if slices.Contains(copiedTables, name) {
				continue
			}
			var column bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='page')", name).Scan(&column); err != nil {
				break
			}
			query, args := `SELECT EXISTS(SELECT 1 FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`, []any(nil)
			if column {
				query, args = query+" WHERE page=?", []any{page}
			}
			err = tx.QueryRowContext(ctx, query+")", args...).Scan(&used)
		}
		return err
	})
}

// BoardOf reports whether a store of whiteboards has one of this page. A board
// is stored under its page and its conversation.
func (s *Store) BoardOf(ctx context.Context, page string) (found bool, err error) {
	return found, s.alone(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pages WHERE substr(page,1,length(?1)+1)=?1||'/')", page).Scan(&found)
	})
}
