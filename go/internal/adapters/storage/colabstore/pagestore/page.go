package pagestore

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const (
	day = 24 * 60 * 60 * 1000

	// KeptFor is how long what left a page can come back, and the longest that
	// anything in the list of changes stays.
	KeptFor = colabschema.PurgeAfterMillis
	// WriterKeptFor is how long a writer's last number is known.
	WriterKeptFor = 30 * day
	// TypingVersion is the time of one person's typing in one block that keeps
	// one earlier version.
	TypingVersion = 10 * 60 * 1000
	// VersionBytes is the most that one page's earlier versions take. The
	// oldest go first. Deleted blocks never go for this.
	VersionBytes = 8 << 20
)

// Page is a loaded page. Loading takes it over: an owner from before can no
// longer save to it.
type Page struct {
	ID       string
	Revision uint64
	Parts    map[string][]byte
	Changes  []Change
	Writers  map[string]Writer
	Devices  map[string]bool
	Left     Left
	Kept     Mark // of a whiteboard
	owner    uint64
	keys     *keys
}

// Left counts what is off the page.
type Left struct {
	Blocks, Bytes int  // deleted blocks
	Held          bool // some of them have no end
}

// Change is one entry of the page's last changes.
type Change struct {
	Revision, At uint64
	Value        []byte
}

// Writer is one browser tab. The hash of its last change tells a repeat from
// another change with the same number.
type Writer struct {
	Device   string
	Number   uint64
	Revision uint64
	Hash     []byte
}

// Who made a change. The name is only to show, and may be empty. Guest is what
// lets a guest bring back what they deleted.
type Who struct {
	Name  string `json:"name"`
	Agent bool   `json:"agent,omitempty"`
	Guest string `json:"guest,omitempty"` // for a guest of the page, the writer of their comments
}

// Trashed is a deleted block, and who deleted it.
type Trashed struct {
	colabschema.HiddenBlock
	Value []byte
	Who   Who
}

// Version is a block as it was before the change of Revision, which Who made.
// Typing names the person, so that only one is kept for a while of it.
type Version struct {
	ID       string
	Revision uint64
	At       uint64
	Person   string
	Value    []byte
	Who      Who
}

// Step is everything that one change stores. A nil value removes the row.
type Step struct {
	Change   Change
	Writer   string // empty for a change that no tab made
	Guest    string // the member, if the writer is a guest's
	From     Writer
	Parts    map[string][]byte
	Trash    map[string]*Trashed
	Versions []Version
	KeepFrom uint64 // earlier changes are dropped
}

// Hash names a change for its writer. It takes the page's key, so that nobody
// can try out texts on a copied file.
func (p *Page) Hash(change []byte) []byte { return p.keys.hash(change) }

// Create stores a new page at revision 1.
func (s *Store) Create(ctx context.Context, page string, at uint64, parts map[string][]byte, trash map[string]*Trashed) error {
	key := newKey()
	k, err := newKeys(key)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO pages VALUES(?,1,0,?)", page, s.keys.seal(key[:], "key", page)); err != nil {
			return err
		}
		return (&Page{ID: page, keys: k}).rows(ctx, tx, &Step{Change: Change{Revision: 1, At: at}, Parts: parts, Trash: trash})
	})
}

// Load takes a page over and reads what its owner keeps in memory. Of the
// deleted blocks it reads only how many there are.
func (s *Store) Load(ctx context.Context, page string) (*Page, error) {
	p := &Page{ID: page, Devices: map[string]bool{}}
	return p, s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var key []byte
		err := tx.QueryRowContext(ctx, "UPDATE pages SET owner=owner+1 WHERE page=? RETURNING revision,owner,key", page).Scan(&p.Revision, &p.owner, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoPage
		}
		if err != nil {
			return err
		}
		if key, err = s.keys.open(key, "key", page); err != nil {
			return err
		}
		if p.keys, err = newKeys([32]byte(key)); err != nil {
			return err
		}
		if p.Kept, err = s.readMark(ctx, tx, p.keys, page); err != nil {
			return err
		}
		if err = p.readParts(ctx, tx); err != nil {
			return err
		}
		if p.Changes, err = p.readChanges(ctx, tx); err != nil {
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

func (p *Page) readParts(ctx context.Context, tx *sql.Tx) error {
	p.Parts = map[string][]byte{}
	return each(ctx, tx, func(rows *sql.Rows) error {
		var id string
		var revision int64
		var value []byte
		err := rows.Scan(&id, &revision, &value)
		if err == nil {
			p.Parts[id], err = p.keys.open(value, "part", p.ID, id, revision)
		}
		return err
	}, "SELECT id,revision,value FROM parts WHERE page=?", p.ID)
}

func (p *Page) readChanges(ctx context.Context, tx *sql.Tx) (changes []Change, err error) {
	return changes, each(ctx, tx, func(rows *sql.Rows) error {
		var c Change
		err := rows.Scan(&c.Revision, &c.At, &c.Value)
		if err == nil {
			c.Value, err = p.keys.open(c.Value, "change", p.ID, c.Revision, c.At)
			changes = append(changes, c)
		}
		return err
	}, "SELECT revision,at,value FROM changes WHERE page=? ORDER BY revision", p.ID)
}

func writers(ctx context.Context, tx *sql.Tx, page string) (map[string]Writer, error) {
	known := map[string]Writer{}
	return known, each(ctx, tx, func(rows *sql.Rows) error {
		var name string
		var w Writer
		err := rows.Scan(&name, &w.Device, &w.Number, &w.Hash, &w.Revision)
		known[name] = w
		return err
	}, "SELECT writer,device,number,hash,revision FROM writers WHERE page=?", page)
}

func left(ctx context.Context, tx *sql.Tx, page string) (l Left, err error) {
	err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0),count(*)>count(until) FROM trash INDEXED BY trash_size WHERE page=?", page).Scan(&l.Blocks, &l.Bytes, &l.Held)
	return l, err
}

// Reread reads the parts again as they are stored.
func (s *Store) Reread(ctx context.Context, p *Page) (map[string][]byte, error) {
	again := &Page{ID: p.ID, keys: p.keys}
	return again.Parts, s.alone(ctx, func(tx *sql.Tx) error { return again.readParts(ctx, tx) })
}

// Save stores changes of a page, in their order, all or none. In the same
// transaction it refuses an owner from before and a device that was removed.
func (s *Store) Save(ctx context.Context, p *Page, steps []*Step) error {
	after := p.Left
	err := s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		counted := true
		for _, step := range steps {
			result, err := tx.ExecContext(ctx, "UPDATE pages SET revision=? WHERE page=? AND revision=? AND owner=?", step.Change.Revision, p.ID, step.Change.Revision-1, p.owner)
			if err = one(result, err, ErrNotOwner); err != nil {
				return err
			}
			if step.Writer != "" {
				result, err = tx.ExecContext(ctx, "UPDATE writers SET number=@number,hash=@hash,revision=@revision,at=@at WHERE page=@page AND writer=@writer AND device=@device AND number=@number-1 AND "+s.may(step.Guest),
					sql.Named("number", step.From.Number), sql.Named("hash", step.From.Hash), sql.Named("revision", step.Change.Revision), sql.Named("at", step.Change.At),
					sql.Named("page", p.ID), sql.Named("writer", step.Writer), sql.Named("device", step.From.Device), sql.Named("guest", step.Guest))
				if err = one(result, err, ErrDenied); err != nil {
					return err
				}
			}
			if err = p.rows(ctx, tx, step); err != nil {
				return err
			}
			counted = counted && len(step.Trash) == 0
		}
		if counted {
			return nil
		}
		var err error
		after, err = left(ctx, tx, p.ID)
		return err
	})
	if err == nil {
		p.Left, p.Revision = after, steps[len(steps)-1].Change.Revision
	}
	return err
}

// rows writes a step's rows.
func (p *Page) rows(ctx context.Context, tx *sql.Tx, step *Step) error {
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
			err = run("INSERT OR REPLACE INTO trash(page,id,root,until,revision,size,value,who) VALUES(?,?,?,?,?,?,?,?)", p.ID, id, t.Root, until, revision, colabschema.TrashBytes(id, t.Value),
				p.keys.seal(t.Value, "trash", p.ID, id, t.Root, int64(t.Until), revision), p.keys.sealWho(t.Who, "trash", p.ID, id, revision))
		}
		if err != nil {
			return err
		}
	}
	for _, v := range step.Versions {
		err := run(`INSERT INTO versions(page,id,revision,at,person,size,value,who) SELECT ?1,?2,?3,?4,?5,?6,?7,?9 WHERE ?5='' OR NOT EXISTS(SELECT 1 FROM versions WHERE page=?1 AND id=?2 AND person=?5 AND at>?4-?8)`,
			p.ID, v.ID, revision, at, v.Person, len(v.Value), p.keys.seal(v.Value, "version", p.ID, v.ID, revision, at, v.Person), TypingVersion, p.keys.sealWho(v.Who, "version", p.ID, v.ID, revision))
		if err != nil {
			return err
		}
	}
	if len(step.Versions) > 0 {
		if err := run(`DELETE FROM versions WHERE page=?1 AND (id,revision) IN (SELECT id,revision FROM
 (SELECT id,revision,sum(size) OVER (ORDER BY at DESC,revision DESC,id) AS held FROM versions WHERE page=?1) WHERE held>?2)`, p.ID, VersionBytes); err != nil {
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

// InTrash reports whether any of these blocks is deleted, from the index alone.
func (s *Store) InTrash(ctx context.Context, p *Page, ids []string) (found bool, err error) {
	for _, id := range ids {
		if err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM trash WHERE page=? AND id=?)", p.ID, id).Scan(&found); found || err != nil {
			return found, err
		}
	}
	return false, nil
}

// Trash reads a page's deleted blocks. One whose time has passed is gone, also
// if its row was not removed yet.
func (s *Store) Trash(ctx context.Context, p *Page, now uint64) (map[string]*Trashed, error) {
	out := map[string]*Trashed{}
	return out, s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var id string
			var t Trashed
			var revision int64
			var who []byte
			err := rows.Scan(&id, &t.Root, &t.Until, &revision, &t.Value, &who)
			if err != nil {
				return err
			}
			if t.Value, err = p.keys.open(t.Value, "trash", p.ID, id, t.Root, int64(t.Until), revision); err != nil {
				return err
			}
			if t.Who, err = p.keys.openWho(who, "trash", p.ID, id, revision); err == nil && (t.Until == 0 || now <= t.Until) {
				out[id] = &t
			}
			return err
		}, "SELECT id,root,coalesce(until,0),revision,value,who FROM trash WHERE page=?", p.ID)
	})
}

// Versions reads the earlier versions of a block that can still come back, the
// newest first.
func (s *Store) Versions(ctx context.Context, p *Page, id string, now uint64) (list []Version, err error) {
	return s.versions(ctx, p, now, " AND id=? ORDER BY revision DESC", id)
}

// AllVersions also checks versions of blocks no longer on the page. The
// migration reads one page at a time, in stable order for its verification.
func (s *Store) AllVersions(ctx context.Context, p *Page, now uint64) ([]Version, error) {
	return s.versions(ctx, p, now, " ORDER BY id,revision")
}

func (s *Store) versions(ctx context.Context, p *Page, now uint64, suffix string, args ...any) (list []Version, err error) {
	return list, s.alone(ctx, func(tx *sql.Tx) error {
		return each(ctx, tx, func(rows *sql.Rows) error {
			var v Version
			var who []byte
			err := rows.Scan(&v.ID, &v.Revision, &v.At, &v.Person, &v.Value, &who)
			if err != nil {
				return err
			}
			if v.Value, err = p.keys.open(v.Value, "version", p.ID, v.ID, int64(v.Revision), int64(v.At), v.Person); err != nil {
				return err
			}
			if v.Who, err = p.keys.openWho(who, "version", p.ID, v.ID, int64(v.Revision)); err == nil && now <= v.At+KeptFor {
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

// Know notes a new writer of a device that may change the page. guest is the
// member whose device it is, or empty for one of the owner's.
func (s *Store) Know(ctx context.Context, p *Page, writer, device, guest string, at uint64) error {
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "INSERT INTO writers SELECT @page,@writer,@device,0,x'',0,@at WHERE EXISTS(SELECT 1 FROM pages WHERE page=@page AND owner=@owner) AND "+s.may(guest),
			sql.Named("page", p.ID), sql.Named("writer", writer), sql.Named("device", device), sql.Named("at", int64(at)), sql.Named("owner", p.owner), sql.Named("guest", guest))
		return one(result, err, ErrDenied)
	})
}

// Admit lets a device change the page, or ends that.
func (s *Store) Admit(ctx context.Context, p *Page, device string, may bool) error {
	query := "INSERT INTO devices VALUES(?,?) ON CONFLICT DO NOTHING"
	if !may {
		query = "DELETE FROM devices WHERE page=? AND device=?"
	}
	return s.write(ctx, func(ctx context.Context, tx *sql.Tx) error {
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
		{"DELETE FROM versions WHERE at<?", []any{old(KeptFor)}},
		{"DELETE FROM changes WHERE at<?", []any{old(KeptFor)}},
		{"DELETE FROM writers WHERE at<?", []any{old(WriterKeptFor)}},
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
func (s *Store) Recount(ctx context.Context, p *Page) (known map[string]Writer, err error) {
	return known, s.alone(ctx, func(tx *sql.Tx) (err error) {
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
			all = append(all, removal{"DELETE FROM addresses WHERE page=?", []any{page}})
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
