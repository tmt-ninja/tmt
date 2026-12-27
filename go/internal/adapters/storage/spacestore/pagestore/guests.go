package pagestore

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// A hub shares one page with one person, its guest. The grant lies beside the
// pages, so that a guest's change and the check of their grant are one
// transaction. Only a hub makes these tables. A guest is a member of the hub's
// Remote network, and holds no key of the page.

// ErrGuestTaken reports that the hub already has a guest.
var ErrGuestTaken = errors.New("this space already has a guest")

const guestSchema = `
CREATE TABLE IF NOT EXISTS guests(member TEXT PRIMARY KEY, page TEXT NOT NULL, live INTEGER UNIQUE CHECK(live=1), invite TEXT NOT NULL, expires INTEGER NOT NULL, invited INTEGER NOT NULL, joined INTEGER, removed INTEGER, revoked INTEGER, name BLOB, CHECK((live IS NULL)=(removed IS NOT NULL))) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS guest_devices(device TEXT PRIMARY KEY, member TEXT NOT NULL REFERENCES guests(member), key BLOB NOT NULL, revision INTEGER NOT NULL) STRICT, WITHOUT ROWID;`

// Guest is a person's grant on one page. Times are in milliseconds, 0 for what
// has not happened. A removed grant never comes back: whoever is invited again
// is another member.
type Guest struct {
	Member, Page, Name string
	Invite             string // Remote's invitation
	Expires            uint64
	Invited, Joined    uint64
	Removed            uint64
	Revoked            uint64 // Remote confirmed that the member is gone
}

// GuestDevice is a device that Remote admitted for a member.
type GuestDevice struct {
	ID       string
	Key      [32]byte
	Revision uint64
}

// AllowGuests makes the store able to hold grants.
func (s *Store) AllowGuests(ctx context.Context) error {
	err := s.alone(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, guestSchema)
		return err
	})
	if err == nil {
		s.guests.Store(true)
	}
	return err
}

func (s *Store) findGuests(ctx context.Context) error {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='guests')").Scan(&found)
	s.guests.Store(found)
	return err
}

// ForgetGuests leaves no grant. A copy of the space starts without guests.
func (s *Store) ForgetGuests(ctx context.Context) error {
	if !s.guests.Load() {
		return nil
	}
	if err := s.remove(ctx, []removal{{"DELETE FROM guest_devices WHERE ?=1", []any{1}}, {"DELETE FROM guests WHERE ?=1", []any{1}}}); err != nil {
		return err
	}
	return s.alone(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DROP TABLE guest_devices; DROP TABLE guests")
		if err == nil {
			s.guests.Store(false)
		}
		return err
	})
}

func (s *Store) guestWrite(ctx context.Context, do func(context.Context, *sql.Tx) error) error {
	if !s.guests.Load() {
		return pagerecord.ErrDenied
	}
	return s.write(ctx, do)
}

func (s *Store) pageKeys(ctx context.Context, tx *sql.Tx, page string) (*keys, error) {
	var key []byte
	err := tx.QueryRowContext(ctx, "SELECT key FROM pages WHERE page=?", page).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, pagerecord.ErrNoPage
	}
	if err != nil {
		return nil, err
	}
	if key, err = s.keys.open(key, "key", page); err != nil {
		return nil, err
	}
	return newKeys([32]byte(key))
}

// InviteGuest stores the grant of a member who has not joined.
func (s *Store) InviteGuest(ctx context.Context, g Guest) error {
	return s.guestWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		k, err := s.pageKeys(ctx, tx, g.Page)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO guests(member,page,live,invite,expires,invited,name) SELECT ?1,?2,1,?3,?4,?5,?6
 WHERE NOT EXISTS(SELECT 1 FROM guests WHERE live=1 OR member=?1)`, g.Member, g.Page, g.Invite, int64(g.Expires), int64(g.Invited), k.sealWho(pagerecord.Who{Name: g.Name}, "guest", g.Page, g.Member))
		return one(result, err, ErrGuestTaken)
	})
}

// AdmitGuest checks that a member's device may use the page, and lets the first
// one in. A device keeps its key, and never goes back to an earlier revision.
func (s *Store) AdmitGuest(ctx context.Context, member, page string, d GuestDevice, now uint64) error {
	return s.guestWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var expires int64
		var joined sql.NullInt64
		err := tx.QueryRowContext(ctx, "SELECT expires,joined FROM guests WHERE member=? AND page=? AND live=1", member, page).Scan(&expires, &joined)
		if errors.Is(err, sql.ErrNoRows) {
			return pagerecord.ErrDenied
		}
		if err != nil {
			return err
		}
		var of string
		var key []byte
		var revision int64
		err = tx.QueryRowContext(ctx, "SELECT member,key,revision FROM guest_devices WHERE device=?", d.ID).Scan(&of, &key, &revision)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !joined.Valid && int64(now) > expires {
				return pagerecord.ErrDenied
			}
		case err != nil:
			return err
		case of != member || subtle.ConstantTimeCompare(key, d.Key[:]) != 1 || int64(d.Revision) < revision:
			return pagerecord.ErrDenied
		case int64(d.Revision) == revision && joined.Valid:
			return nil
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO guest_devices VALUES(?,?,?,?) ON CONFLICT DO UPDATE SET revision=excluded.revision", d.ID, member, d.Key[:], int64(d.Revision)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE guests SET joined=coalesce(joined,?) WHERE member=?", int64(now), member)
		return err
	})
}

// RemoveGuest ends a grant, also one that nobody used. Once it returns no
// change of the guest can be stored. Remote still has to revoke the member.
func (s *Store) RemoveGuest(ctx context.Context, page, member string, now uint64) error {
	return s.guestWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE guests SET live=NULL,removed=? WHERE member=? AND page=? AND live=1", int64(now), member, page)
		if err = one(result, err, pagerecord.ErrDenied); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM guest_devices WHERE member=?", member)
		return err
	})
}

// GuestRevoked notes that Remote confirmed a removal.
func (s *Store) GuestRevoked(ctx context.Context, member string, now uint64) error {
	return s.guestWrite(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE guests SET revoked=coalesce(revoked,?) WHERE member=? AND live IS NULL", int64(now), member)
		return err
	})
}

// Guests lists every grant, the removed ones too, the newest first. The name is
// gone with its page.
func (s *Store) Guests(ctx context.Context) (list []Guest, err error) {
	if !s.guests.Load() {
		return nil, nil
	}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		names := map[string][]byte{}
		if err := each(ctx, tx, func(rows *sql.Rows) error {
			var g Guest
			var joined, removed, revoked sql.NullInt64
			var name []byte
			err := rows.Scan(&g.Member, &g.Page, &g.Invite, &g.Expires, &g.Invited, &joined, &removed, &revoked, &name)
			g.Joined, g.Removed, g.Revoked = uint64(joined.Int64), uint64(removed.Int64), uint64(revoked.Int64)
			names[g.Member] = slices.Clone(name)
			list = append(list, g)
			return err
		}, "SELECT member,page,invite,expires,invited,joined,removed,revoked,name FROM guests ORDER BY invited DESC,member"); err != nil {
			return err
		}
		for i, g := range list {
			if names[g.Member] == nil {
				continue
			}
			k, err := s.pageKeys(ctx, tx, g.Page)
			if err != nil {
				return err
			}
			who, err := k.openWho(names[g.Member], "guest", g.Page, g.Member)
			if err != nil {
				return err
			}
			list[i].Name = who.Name
		}
		return nil
	})
	return list, err
}
