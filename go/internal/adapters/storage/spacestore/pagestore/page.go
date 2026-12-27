package pagestore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// A load binds the store and page to the owner number issued by SQLite.
// The page key distinguishes a deleted and recreated page at the same number.
type handle struct {
	store       *Store
	ID          string
	owner       uint64
	keys        *keys
	fingerprint [32]byte
	kept        Mark   // of a whiteboard
	fresh       []byte // the sealed key of a page that is not stored yet
	versions    held   // as last stored
}

// held is what the page's earlier versions take. Only the page's owner adds to
// them, so it counts them once and not at each change.
type held struct {
	known   bool
	bytes   int64
	expired uint64 // of the store, when they were counted
}

func (p *handle) Hash(change []byte) []byte { return p.keys.hash(change) }

func (s *Store) owned(ctx context.Context, tx *sql.Tx, page *pagerecord.Page) (*handle, error) {
	h, ok := page.Handle.(*handle)
	if !ok || h.store != s || h.ID != page.ID {
		return nil, pagerecord.ErrNotOwner
	}
	var sealed []byte
	err := tx.QueryRowContext(ctx, "SELECT key FROM pages WHERE page=? AND owner=?", h.ID, h.owner).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, pagerecord.ErrNotOwner
	}
	if err != nil {
		return nil, err
	}
	key, err := s.keys.open(sealed, "key", h.ID)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(key) != h.fingerprint {
		return nil, pagerecord.ErrNotOwner
	}
	return h, nil
}

func (s *Store) read(ctx context.Context, page *pagerecord.Page, do func(*sql.Tx, *handle) error) error {
	return s.alone(ctx, func(tx *sql.Tx) error {
		h, err := s.owned(ctx, tx, page)
		if err != nil {
			return err
		}
		return do(tx, h)
	})
}

// Create stores a new page at revision 1.
func (s *Store) Create(ctx context.Context, page string, at uint64, parts map[string][]byte, trash map[string]*pagerecord.Trashed) error {
	p, err := s.Fresh(page)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return p.Handle.(*handle).create(ctx, tx, at, parts, trash)
	})
}

func (h *handle) create(ctx context.Context, tx *sql.Tx, at uint64, parts map[string][]byte, trash map[string]*pagerecord.Trashed) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO pages VALUES(?,1,0,?)", h.ID, h.fresh); err != nil {
		return err
	}
	return h.rows(ctx, tx, &pagerecord.Step{Change: pagerecord.Change{Revision: 1, At: at}, Parts: parts, Trash: trash})
}

// Load takes a page over and reads what its owner keeps in memory. Of the
// deleted blocks it reads only how many there are.
func (s *Store) Load(ctx context.Context, page string) (*pagerecord.Page, error) {
	h := &handle{ID: page, store: s}
	p := &pagerecord.Page{ID: page, Handle: h, Devices: map[string]bool{}}
	return p, s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var key []byte
		err := tx.QueryRowContext(ctx, "UPDATE pages SET owner=owner+1 WHERE page=? RETURNING revision,owner,key", page).Scan(&p.Revision, &h.owner, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return pagerecord.ErrNoPage
		}
		if err != nil {
			return err
		}
		if key, err = s.keys.open(key, "key", page); err != nil {
			return err
		}
		h.fingerprint = sha256.Sum256(key)
		if h.keys, err = newKeys([32]byte(key)); err != nil {
			return err
		}
		if h.kept, err = s.readMark(ctx, tx, h.keys, page); err != nil {
			return err
		}
		if p.Parts, err = h.readParts(ctx, tx); err != nil {
			return err
		}
		if p.Changes, err = h.readChanges(ctx, tx); err != nil {
			return err
		}
		if p.Writers, err = writers(ctx, tx, page); err != nil {
			return err
		}
		if err = each(ctx, tx, func(rows *sql.Rows) error {
			var device string
			err := rows.Scan(&device)
			p.Devices[device] = true
			return err
		}, "SELECT device FROM devices WHERE page=?", page); err != nil {
			return err
		}
		p.Left, err = left(ctx, tx, page)
		return err
	})
}

func (p *handle) readParts(ctx context.Context, tx *sql.Tx) (map[string][]byte, error) {
	parts := map[string][]byte{}
	return parts, each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		var revision int64
		var value []byte
		err := rows.Scan(&id, &revision, &value)
		if err == nil {
			parts[id], err = p.keys.open(value, "part", p.ID, id, revision)
		}
		return err
	}, "SELECT id,revision,value FROM parts WHERE page=?", p.ID)
}

func (p *handle) readChanges(ctx context.Context, tx *sql.Tx) (changes []pagerecord.Change, err error) {
	return changes, each(ctx, tx, func(rows *sql.Rows) error {
		var c pagerecord.Change
		err := rows.Scan(&c.Revision, &c.At, &c.Value)
		if err == nil {
			c.Value, err = p.keys.open(c.Value, "change", p.ID, c.Revision, c.At)
			changes = append(changes, c)
		}
		return err
	}, "SELECT revision,at,value FROM changes WHERE page=? ORDER BY revision", p.ID)
}

func writers(ctx context.Context, tx *sql.Tx, page string) (map[string]pagerecord.Writer, error) {
	known := map[string]pagerecord.Writer{}
	return known, each(ctx, tx, func(rows *sql.Rows) error {
		var name string
		var w pagerecord.Writer
		err := rows.Scan(&name, &w.Device, &w.Number, &w.Hash, &w.Revision)
		known[name] = w
		return err
	}, "SELECT writer,device,number,hash,revision FROM writers WHERE page=?", page)
}

func left(ctx context.Context, tx *sql.Tx, page string) (l pagerecord.Left, err error) {
	err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0),count(*)>count(until) FROM trash INDEXED BY trash_size WHERE page=?", page).Scan(&l.Blocks, &l.Bytes, &l.Held)
	return l, err
}

// Reread reads the parts again as they are stored.
func (s *Store) Reread(ctx context.Context, p *pagerecord.Page) (map[string][]byte, error) {
	var parts map[string][]byte
	err := s.read(ctx, p, func(tx *sql.Tx, h *handle) (err error) {
		parts, err = h.readParts(ctx, tx)
		return err
	})
	return parts, err
}

// Save stores changes of a page, in their order, all or none. In the same
// transaction it refuses an owner from before and a device that was removed.
func (s *Store) Save(ctx context.Context, p *pagerecord.Page, steps []*pagerecord.Step) error {
	after := p.Left
	var versions held
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		h, err := s.owned(ctx, tx, p)
		if err != nil {
			return err
		}
		if versions = h.versions; versions.expired != s.expired.Load() {
			versions = held{}
		}
		counted := true
		for _, step := range steps {
			result, err := tx.ExecContext(ctx, "UPDATE pages SET revision=? WHERE page=? AND revision=? AND owner=?", step.Change.Revision, p.ID, step.Change.Revision-1, h.owner)
			if err = one(result, err, pagerecord.ErrNotOwner); err != nil {
				return err
			}
			if err = s.thawed(ctx, tx, p.ID, step.Guest); err != nil {
				return err
			}
			if step.Writer != "" {
				result, err = tx.ExecContext(ctx, "UPDATE writers SET number=@number,hash=@hash,revision=@revision,at=@at WHERE page=@page AND writer=@writer AND device=@device AND number=@number-1 AND "+s.may(step.Guest),
					sql.Named("number", step.From.Number), sql.Named("hash", step.From.Hash), sql.Named("revision", step.Change.Revision), sql.Named("at", step.Change.At),
					sql.Named("page", p.ID), sql.Named("writer", step.Writer), sql.Named("device", step.From.Device), sql.Named("guest", step.Guest))
				if err = one(result, err, pagerecord.ErrDenied); err != nil {
					return err
				}
			}
			if step.Writer == "" && step.Guest != "" {
				if err = s.admits(ctx, tx, p.ID, step.Guest); err != nil {
					return err
				}
			}
			if err = h.rows(ctx, tx, step); err != nil {
				return err
			}
			if err = h.keepVersions(ctx, tx, step, &versions); err != nil {
				return err
			}
			counted = counted && len(step.Trash) == 0
		}
		if counted {
			return nil
		}
		after, err = left(ctx, tx, p.ID)
		return err
	})
	if err == nil {
		p.Left, p.Revision = after, steps[len(steps)-1].Change.Revision
		p.Handle.(*handle).versions = versions
	}
	return err
}

// rows writes a step's rows.
func (p *handle) rows(ctx context.Context, tx *sql.Tx, step *pagerecord.Step) error {
	run := func(query string, args ...any) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	}
	revision, at := int64(step.Change.Revision), int64(step.Change.At)
	for id, value := range step.Parts {
		var err error
		if value == nil {
			err = run("DELETE FROM parts WHERE page=? AND id=?", p.ID, id)
		} else {
			err = run("INSERT INTO parts VALUES(?,?,?,?) ON CONFLICT DO UPDATE SET revision=excluded.revision,value=excluded.value", p.ID, id, revision, p.keys.seal(value, "part", p.ID, id, revision))
		}
		if err != nil {
			return err
		}
	}
	for id, t := range step.Trash {
		var err error
		if t == nil {
			err = run("DELETE FROM trash WHERE page=? AND id=?", p.ID, id)
		} else {
			var until any
			if t.Until > 0 {
				until = int64(t.Until)
			}
			err = run("INSERT OR REPLACE INTO trash(page,id,root,until,revision,size,value,who) VALUES(?,?,?,?,?,?,?,?)", p.ID, id, t.Root, until, revision, pageschema.TrashBytes(id, t.Value),
				p.keys.seal(t.Value, "trash", p.ID, id, t.Root, int64(t.Until), revision), p.keys.sealWho(t.Who, "trash", p.ID, id, revision))
		}
		if err != nil {
			return err
		}
	}
	if step.Change.Value == nil {
		return nil
	}
	if err := run("INSERT INTO changes VALUES(?,?,?,?)", p.ID, revision, at, p.keys.seal(step.Change.Value, "change", p.ID, step.Change.Revision, step.Change.At)); err != nil {
		return err
	}
	return run("DELETE FROM changes WHERE page=? AND revision<?", p.ID, int64(step.KeepFrom))
}

// keepVersions stores a step's versions and removes the oldest that are too many.
func (p *handle) keepVersions(ctx context.Context, tx *sql.Tx, step *pagerecord.Step, h *held) error {
	revision, at := int64(step.Change.Revision), int64(step.Change.At)
	added := int64(0)
	for _, v := range step.Versions {
		result, err := tx.ExecContext(ctx, `INSERT INTO versions(page,id,revision,at,person,size,value,who) SELECT ?1,?2,?3,?4,?5,?6,?7,?9 WHERE ?5='' OR NOT EXISTS(SELECT 1 FROM versions WHERE page=?1 AND id=?2 AND person=?5 AND at>?4-?8)`,
			p.ID, v.ID, revision, at, v.Person, len(v.Value), p.keys.seal(v.Value, "version", p.ID, v.ID, revision, at, v.Person), pagerecord.TypingVersion, p.keys.sealWho(v.Who, "version", p.ID, v.ID, revision))
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		added += n * int64(len(v.Value))
	}
	if h.known {
		h.bytes += added
	} else if len(step.Versions) > 0 {
		h.known, h.expired = true, p.store.expired.Load()
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(sum(size),0) FROM versions WHERE page=?", p.ID).Scan(&h.bytes); err != nil {
			return err
		}
	}
	if h.bytes <= pagerecord.VersionBytes {
		return nil
	}
	type row struct {
		id       string
		revision int64
	}
	var oldest []row
	if err := func() error {
		rows, err := tx.QueryContext(ctx, "SELECT id,revision,size FROM versions WHERE page=? ORDER BY at,revision,id DESC", p.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for h.bytes > pagerecord.VersionBytes && rows.Next() {
			var r row
			var size int64
			if err := rows.Scan(&r.id, &r.revision, &size); err != nil {
				return err
			}
			h.bytes -= size
			oldest = append(oldest, r)
		}
		return rows.Err()
	}(); err != nil {
		return err
	}
	for _, r := range oldest {
		if _, err := tx.ExecContext(ctx, "DELETE FROM versions WHERE page=? AND id=? AND revision=?", p.ID, r.id, r.revision); err != nil {
			return err
		}
	}
	return nil
}

// InTrash reports whether any of these blocks is deleted, from the index alone.
func (s *Store) InTrash(ctx context.Context, p *pagerecord.Page, ids []string) (found bool, err error) {
	err = s.read(ctx, p, func(tx *sql.Tx, _ *handle) error {
		for _, id := range ids {
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM trash WHERE page=? AND id=?)", p.ID, id).Scan(&found); found || err != nil {
				return err
			}
		}
		return nil
	})
	return found, err
}

// Trash reads a page's deleted blocks. One whose time has passed is gone, also
// if its row was not removed yet.
func (s *Store) Trash(ctx context.Context, p *pagerecord.Page, now uint64) (map[string]*pagerecord.Trashed, error) {
	out := map[string]*pagerecord.Trashed{}
	return out, s.read(ctx, p, func(tx *sql.Tx, h *handle) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var id string
			var t pagerecord.Trashed
			var revision int64
			var who []byte
			err := rows.Scan(&id, &t.Root, &t.Until, &revision, &t.Value, &who)
			if err != nil {
				return err
			}
			if t.Value, err = h.keys.open(t.Value, "trash", p.ID, id, t.Root, int64(t.Until), revision); err != nil {
				return err
			}
			if t.Who, err = h.keys.openWho(who, "trash", p.ID, id, revision); err == nil && (t.Until == 0 || now <= t.Until) {
				out[id] = &t
			}
			return err
		}, "SELECT id,root,coalesce(until,0),revision,value,who FROM trash WHERE page=?", p.ID)
	})
}

// Versions reads the earlier versions of a block that can still come back, the
// newest first.
func (s *Store) Versions(ctx context.Context, p *pagerecord.Page, id string, now uint64) (list []pagerecord.Version, err error) {
	return s.versions(ctx, p, now, " AND id=? ORDER BY revision DESC", id)
}

// AllVersions also checks versions of blocks no longer on the page. The
// migration reads one page at a time, in stable order for its verification.
func (s *Store) AllVersions(ctx context.Context, p *pagerecord.Page, now uint64) ([]pagerecord.Version, error) {
	return s.versions(ctx, p, now, " ORDER BY id,revision")
}

func (s *Store) versions(ctx context.Context, p *pagerecord.Page, now uint64, suffix string, args ...any) (list []pagerecord.Version, err error) {
	return list, s.read(ctx, p, func(tx *sql.Tx, h *handle) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var v pagerecord.Version
			var who []byte
			err := rows.Scan(&v.ID, &v.Revision, &v.At, &v.Person, &v.Value, &who)
			if err != nil {
				return err
			}
			if v.Value, err = h.keys.open(v.Value, "version", p.ID, v.ID, int64(v.Revision), int64(v.At), v.Person); err != nil {
				return err
			}
			if v.Who, err = h.keys.openWho(who, "version", p.ID, v.ID, int64(v.Revision)); err == nil && now <= v.At+pagerecord.KeptFor {
				list = append(list, v)
			}
			return err
		}, "SELECT id,revision,at,person,value,who FROM versions WHERE page=?"+suffix, append([]any{p.ID}, args...)...)
	})
}

// may is the SQL that lets a device change a page: one of the owner's, or one of
// the guest, if there is one. A share service's guest is an address.
func (s *Store) may(guest string) string {
	if guest != "" && s.addresses.Load() {
		return "@device=@guest AND EXISTS(SELECT 1 FROM addresses a WHERE a.id=@guest AND a.page=@page AND a.edit=1 AND a.ended IS NULL)"
	}
	if guest != "" {
		return "EXISTS(SELECT 1 FROM guests g JOIN guest_devices d ON d.member=g.member WHERE g.page=@page AND d.device=@device AND g.member=@guest AND g.live=1 AND g.joined IS NOT NULL)"
	}
	return "@guest='' AND EXISTS(SELECT 1 FROM devices d WHERE d.page=@page AND d.device=@device)"
}

// admits refuses an address that may not change the page now.
func (s *Store) admits(ctx context.Context, tx *sql.Tx, page, address string) error {
	var may bool
	err := tx.QueryRowContext(ctx, "SELECT "+s.may(address), sql.Named("page", page), sql.Named("device", address), sql.Named("guest", address)).Scan(&may)
	if err == nil && !may {
		err = pagerecord.ErrDenied
	}
	return err
}

// Know notes a new writer of a device that may change the page. guest is the
// member whose device it is, or empty for one of the owner's.
func (s *Store) Know(ctx context.Context, p *pagerecord.Page, writer, device, guest string, at uint64) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		h, err := s.owned(ctx, tx, p)
		if errors.Is(err, pagerecord.ErrNotOwner) {
			return pagerecord.ErrDenied
		}
		if err != nil {
			return err
		}
		if err = s.thawed(ctx, tx, p.ID, guest); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO writers SELECT @page,@writer,@device,0,x'',0,@at WHERE EXISTS(SELECT 1 FROM pages WHERE page=@page AND owner=@owner) AND "+s.may(guest),
			sql.Named("page", p.ID), sql.Named("writer", writer), sql.Named("device", device), sql.Named("at", int64(at)), sql.Named("owner", h.owner), sql.Named("guest", guest))
		return one(result, err, pagerecord.ErrDenied)
	})
}

// Admit lets a device change the page, or ends that.
func (s *Store) Admit(ctx context.Context, p *pagerecord.Page, device string, may bool) error {
	query := "INSERT INTO devices VALUES(?,?) ON CONFLICT DO NOTHING"
	if !may {
		query = "DELETE FROM devices WHERE page=? AND device=?"
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := s.owned(ctx, tx, p); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, query, p.ID, device)
		return err
	})
}

// Expire removes what is older than it may be, on every page, without reading
// any of it. Afterwards no file of the store holds those rows.
func (s *Store) Expire(ctx context.Context, now uint64) error {
	old := func(age uint64) int64 { return int64(now) - int64(age) }
	return s.remove(ctx, []removal{
		{"DELETE FROM trash WHERE until<?", []any{int64(now)}},
		{"DELETE FROM versions WHERE at<?", []any{old(pagerecord.KeptFor)}},
		{"DELETE FROM changes WHERE at<?", []any{old(pagerecord.KeptFor)}},
		{"DELETE FROM writers WHERE at<?", []any{old(pagerecord.WriterKeptFor)}},
	})
}

type removal struct {
	query string
	which []any
}

// remove deletes rows and then every trace of them. Overwriting a deleted row
// is not enough: SQLite leaves copies behind when it moves rows between pages.
// So the file is written anew, and the log is emptied. The mark in the store
// makes the next call finish what a crash interrupted.
func (s *Store) remove(ctx context.Context, removals []removal) error {
	if err := s.drop(ctx, removals); err != nil {
		return err
	}
	return s.clean(ctx)
}

func (s *Store) drop(ctx context.Context, removals []removal) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		s.expired.Add(1)
		gone := int64(0)
		for _, r := range removals {
			result, err := tx.ExecContext(ctx, r.query, r.which...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			gone += n
		}
		if gone == 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, "UPDATE store SET removed=1")
		return err
	})
}

func (s *Store) clean(ctx context.Context) (err error) {
	var removed bool
	if err = s.db.QueryRowContext(ctx, "SELECT removed FROM store").Scan(&removed); err != nil || !removed {
		return err
	}
	if s.boards {
		err = s.shrink(ctx)
	} else {
		_, err = s.db.ExecContext(ctx, "VACUUM")
	}
	if err != nil {
		return err
	}
	var busy, frames, done int
	if err = s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil || busy != 0 {
		return errors.Join(err, errors.New("the log of the Colab page store could not be emptied"))
	}
	_, err = s.db.ExecContext(ctx, "UPDATE store SET removed=0")
	return err
}

// Recount reads again what is off the page, and its writers, after Expire.
func (s *Store) Recount(ctx context.Context, p *pagerecord.Page) (known map[string]pagerecord.Writer, err error) {
	return known, s.read(ctx, p, func(tx *sql.Tx, _ *handle) (err error) {
		if p.Left, err = left(ctx, tx, p.ID); err == nil {
			known, err = writers(ctx, tx, p.ID)
		}
		return err
	})
}

var tables = []string{"pages", "parts", "changes", "writers", "devices", "trash", "versions"}

// Begin notes when the owner turned the store on. The space's pages that the
// store does not have by then stay outside, and only later ones come in.
func (s *Store) Begin(ctx context.Context, since uint64, space []string) (outside map[string]bool, err error) {
	outside = map[string]bool{}
	err = s.alone(ctx, func(tx *sql.Tx) error {
		var was uint64
		if err := tx.QueryRowContext(ctx, "SELECT since FROM store").Scan(&was); err != nil {
			return err
		}
		if was != since {
			if _, err := tx.ExecContext(ctx, "DELETE FROM outside"); err != nil {
				return err
			}
			for _, page := range space {
				if _, err := tx.ExecContext(ctx, "INSERT INTO outside SELECT ?1 WHERE NOT EXISTS(SELECT 1 FROM pages WHERE page=?1)", page); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, "UPDATE store SET since=?", since); err != nil {
				return err
			}
		}
		return each(ctx, tx, func(rows *sql.Rows) error {
			var page string
			err := rows.Scan(&page)
			outside[page] = true
			return err
		}, "SELECT page FROM outside")
	})
	return outside, err
}

// Delete removes pages with all that belongs to them, their keys included.
func (s *Store) Delete(ctx context.Context, pages ...string) error {
	var all []removal
	for _, page := range pages {
		for _, table := range tables {
			all = append(all, removal{"DELETE FROM " + table + " WHERE page=?", []any{page}})
		}
		if s.boards {
			all = append(all, removal{"DELETE FROM files WHERE page=?", []any{page}})
		}
		if s.kept.Load() {
			all = append(all, removal{"DELETE FROM kept WHERE page=?", []any{page}})
		}
		if s.addresses.Load() {
			for _, table := range []string{"addresses", "threads", "comments", "standing"} {
				all = append(all, removal{"DELETE FROM " + table + " WHERE page=?", []any{page}})
			}
			all = append(all, removal{"INSERT INTO gone VALUES(?) ON CONFLICT DO NOTHING", []any{page}}) // its ID never comes back
		}
		if s.guests.Load() { // the member stays until Remote revoked them
			all = append(all, removal{"DELETE FROM guest_devices WHERE member IN (SELECT member FROM guests WHERE page=?)", []any{page}},
				removal{"UPDATE guests SET live=NULL,removed=coalesce(removed,CAST(unixepoch('subsec')*1000 AS INTEGER)),name=NULL WHERE page=?", []any{page}})
		}
	}
	return s.remove(ctx, all)
}

// Pages lists the pages the store has.
func (s *Store) Pages(ctx context.Context) (pages []string, err error) {
	err = s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			pages = append(pages, "")
			return rows.Scan(&pages[len(pages)-1])
		}, "SELECT page FROM pages")
	})
	slices.Sort(pages)
	return pages, err
}
