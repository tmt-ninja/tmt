package pagestore

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

// A share service lets whoever has an address use one page. The addresses lie
// beside the pages, so that a change and the check of its address are one
// transaction. Only a share service makes the table, and the store's version
// stays the same.

// ErrAddressTaken reports an ID or a secret that another address has.
var ErrAddressTaken = errors.New("another address has this ID or secret")

const addressSchema = `
CREATE TABLE IF NOT EXISTS addresses(id TEXT PRIMARY KEY, hash BLOB NOT NULL UNIQUE CHECK(length(hash)=32), page TEXT NOT NULL, edit INTEGER NOT NULL CHECK(edit IN (0,1)), kind TEXT NOT NULL CHECK(kind IN ('browser','mcp')), name BLOB, made INTEGER NOT NULL, ended INTEGER) STRICT, WITHOUT ROWID;`

const (
	BrowserAddress = "browser"
	MCPAddress     = "mcp"
)

// Address lets whoever knows its secret view or edit one page. An ended one
// never comes back. Times are in milliseconds.
type Address struct {
	ID, Page string
	Edit     bool
	Kind     string
	Name     string // for MCP: who its comments are from
	Made     uint64
	Ended    uint64 // 0 while it is open
}

// AllowAddresses makes the store able to hold addresses.
func (s *Store) AllowAddresses(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, "PRAGMA temp_store=MEMORY"); err != nil { // no file outside the folder
		return err
	}
	err := s.alone(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, addressSchema+commentSchema)
		return err
	})
	if err == nil {
		s.addresses.Store(true)
	}
	return err
}

func (s *Store) findAddresses(ctx context.Context) error {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='addresses')").Scan(&found)
	s.addresses.Store(found)
	return err
}

// MakeAddresses stores new addresses, all or none. The same ones again change
// nothing, also after they ended.
func (s *Store) MakeAddresses(ctx context.Context, hashes [][32]byte, list []Address) error {
	if !s.addresses.Load() || len(hashes) != len(list) {
		return colabpage.ErrDenied
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for i, a := range list {
			k, err := s.pageKeys(ctx, tx, a.Page)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO addresses(id,hash,page,edit,kind,name,made) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING",
				a.ID, hashes[i][:], a.Page, a.Edit, a.Kind, k.sealWho(colabpage.Who{Name: a.Name}, "address", a.Page, a.ID), int64(a.Made)); err != nil {
				return err
			}
			var name []byte
			err = tx.QueryRowContext(ctx, "SELECT name FROM addresses WHERE id=? AND hash=? AND page=? AND edit=? AND kind=?", a.ID, hashes[i][:], a.Page, a.Edit, a.Kind).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrAddressTaken
			}
			if err != nil {
				return err
			}
			if who, err := k.openWho(name, "address", a.Page, a.ID); err != nil || who.Name != a.Name {
				return errors.Join(ErrAddressTaken, err)
			}
		}
		return nil
	})
}

// EndAddresses ends an address, or every one of a page. Once it returns no
// change can be stored through them. It returns the ones it ended.
func (s *Store) EndAddresses(ctx context.Context, id, page string, now uint64) (ended []string, err error) {
	if !s.addresses.Load() {
		return nil, colabpage.ErrDenied
	}
	err = s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var id string
			err := rows.Scan(&id)
			ended = append(ended, id)
			return err
		}, "UPDATE addresses SET ended=?1 WHERE ended IS NULL AND (?2<>'' AND id=?2 OR ?3<>'' AND page=?3) RETURNING id", int64(now), id, page)
	})
	if err != nil {
		return nil, err
	}
	return ended, nil
}

// FindAddress returns a page's open address of a kind that has this secret, and
// colabpage.ErrDenied for anything else.
func (s *Store) FindAddress(ctx context.Context, page string, hash [32]byte, kind string) (Address, error) {
	return s.oneAddress(ctx, "page=? AND hash=? AND kind=?", page, hash[:], kind)
}

// OpenAddress returns an address that is still open.
func (s *Store) OpenAddress(ctx context.Context, id string) (Address, error) {
	return s.oneAddress(ctx, "id=?", id)
}

func (s *Store) oneAddress(ctx context.Context, where string, args ...any) (Address, error) {
	list, err := s.listAddresses(ctx, "ended IS NULL AND "+where, args...)
	if err == nil && len(list) != 1 {
		err = colabpage.ErrDenied
	}
	if err != nil {
		return Address{}, err
	}
	return list[0], nil
}

// Addresses lists every address, the ended ones too, in the order they were made.
func (s *Store) Addresses(ctx context.Context) ([]Address, error) {
	return s.listAddresses(ctx, "1")
}

func (s *Store) listAddresses(ctx context.Context, where string, args ...any) (list []Address, err error) {
	if !s.addresses.Load() {
		return nil, nil
	}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		var names [][]byte
		if err := each(ctx, tx, func(rows *sql.Rows) error {
			var a Address
			var name []byte
			var ended sql.NullInt64
			err := rows.Scan(&a.ID, &a.Page, &a.Edit, &a.Kind, &name, &a.Made, &ended)
			a.Ended = uint64(ended.Int64)
			names, list = append(names, slices.Clone(name)), append(list, a)
			return err
		}, "SELECT id,page,edit,kind,name,made,ended FROM addresses WHERE "+where+" ORDER BY made,id", args...); err != nil {
			return err
		}
		for i, a := range list {
			k, err := s.pageKeys(ctx, tx, a.Page)
			if err != nil {
				return err
			}
			who, err := k.openWho(names[i], "address", a.Page, a.ID)
			if err != nil {
				return err
			}
			list[i].Name = who.Name
		}
		return nil
	})
	return list, err
}
