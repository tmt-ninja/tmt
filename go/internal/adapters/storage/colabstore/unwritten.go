package colabstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The page store holds what people do in open tabs a little before this store
// does (#8101). A page listed here has such text. Until it is written back, no
// one else writes the page's content here, and the space has the next format
// number, which earlier releases refuse. The number is therefore never a
// schema step's: the next step takes the one after it.
const unwrittenVersion = SchemaVersion + 1

const unwrittenSQL = `CREATE TABLE IF NOT EXISTS unwritten_pages(page TEXT PRIMARY KEY, FOREIGN KEY(page) REFERENCES pages(page)) WITHOUT ROWID`

// ErrBehind reports content here that the page store has not followed yet.
var ErrBehind = errors.New("the page has newer content in space.db")

// MarkUnwritten says that the page store is about to take a change that is not
// here. content is the content revision that it followed last.
func (s *Store) MarkUnwritten(ctx context.Context, key *Keyring, page, content string) error {
	return s.onDisk(ctx, func(tx *sql.Tx) error {
		a, err := writablePage(ctx, tx, key, page)
		if err != nil {
			return err
		}
		if now, err := contentRevision(ctx, tx, a); err != nil || now != content {
			return errors.Join(err, ErrBehind)
		}
		if _, err = tx.ExecContext(ctx, unwrittenSQL); err != nil {
			return err
		}
		return setUnwritten(ctx, tx, page, true)
	})
}

// onDisk returns once the disk has the transaction. Other commits here may be
// undone by a power cut: the folder is not flushed after the journal left it,
// and a Mac's disk may still hold them in its cache. The text that a mark
// announces survives one, so a mark that did not would let older text win.
func (s *Store) onDisk(ctx context.Context, do func(*sql.Tx) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "PRAGMA synchronous=EXTRA; PRAGMA fullfsync=ON"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA synchronous=FULL; PRAGMA fullfsync=OFF")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearUnwritten ends the mark of a page whose content is the same in both.
func (s *Store) ClearUnwritten(ctx context.Context, key *Keyring, page, content string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return err
	}
	if now, err := contentRevision(ctx, tx, a); err != nil || now != content {
		return errors.Join(err, ErrBehind)
	}
	if err = setUnwritten(ctx, tx, page, false); err != nil {
		return err
	}
	return tx.Commit()
}

// Unwritten lists the pages whose newest text is only in the page store.
func (s *Store) Unwritten(ctx context.Context) ([]string, error) {
	var version uint32
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != unwrittenVersion {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT page FROM unwritten_pages ORDER BY page")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []string
	for rows.Next() {
		var page string
		if err = rows.Scan(&page); err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	return pages, rows.Err()
}

func writablePage(ctx context.Context, tx *sql.Tx, key *Keyring, page string) (*colabmodel.Authority, error) {
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	if !a.Policy.Writable() {
		return nil, ErrDenied
	}
	return a, nil
}

func contentRevision(ctx context.Context, tx *sql.Tx, a *colabmodel.Authority) (string, error) {
	cuts, err := listedCuts(ctx, tx, a)
	if err != nil {
		return "", err
	}
	if cuts == nil {
		return "", ErrDenied // a frozen page takes no change
	}
	return a.Revision(contentCuts(cuts))
}

func isUnwritten(ctx context.Context, tx *sql.Tx, page string) (listed bool, err error) {
	var version uint32
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != unwrittenVersion {
		return false, err
	}
	err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM unwritten_pages WHERE page=?)", page).Scan(&listed)
	return listed, err
}

// setUnwritten changes a page's mark, and the format number with the first and
// the last one.
func setUnwritten(ctx context.Context, tx *sql.Tx, page string, unwritten bool) error {
	change, version := "DELETE FROM unwritten_pages WHERE page=?", SchemaVersion
	if unwritten {
		change = "INSERT OR IGNORE INTO unwritten_pages VALUES(?)"
	}
	if _, err := tx.ExecContext(ctx, change, page); err != nil {
		return err
	}
	var any bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM unwritten_pages)").Scan(&any); err != nil {
		return err
	}
	if any {
		version = unwrittenVersion
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", version))
	return err
}
