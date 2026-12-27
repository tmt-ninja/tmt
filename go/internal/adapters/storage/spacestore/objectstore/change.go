package objectstore

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

const (
	limit       = sharepage.HostedLimit
	keptChanges = 200
	keptBytes   = 1 << 20
	// mostGone is how many old versions one step removes at most. The next steps
	// and Clean remove the rest, so that every step stays affordable.
	mostGone = 64
	// mostHeld is the most that the earlier versions take until Clean has run. A
	// version that has no room below it is not kept.
	mostHeld = 2 * pagerecord.VersionBytes
	// cleaned is how many rows one step of the cleanup removes at most.
	cleaned = 512
)

var ErrCapacity = errors.New("COLAB_CAPACITY")

func (s *Store) Admit(ctx context.Context, p *pagerecord.Page, device string, may bool) error {
	return s.owner(ctx, p, func(t *tx) error {
		if may {
			t.query("INSERT OR IGNORE INTO devices VALUES(?)", device)
		} else {
			t.query("DELETE FROM devices WHERE id=?", device)
		}
		return nil
	})
}

func (t *tx) may(device, guest string) bool {
	if t.guest != "" && t.guest != guest {
		return false
	}
	if guest == "" {
		return len(t.query("SELECT 1 FROM devices WHERE id=?", device)) == 1
	}
	return guest == device && len(t.query("SELECT 1 FROM addresses WHERE id=? AND edit=1 AND ended=0", guest)) == 1
}

func (s *Store) Know(ctx context.Context, p *pagerecord.Page, writer, device, guest string, at uint64) error {
	err := s.run(ctx, p, func(t *tx) error {
		if err := t.guestMay(device, guest); err != nil {
			return err
		}
		if t.guest != "" && len(t.query("SELECT 1 FROM writers LIMIT 1 OFFSET 1023")) != 0 {
			return ErrCapacity
		}
		if len(t.query("INSERT OR IGNORE INTO writers VALUES(?,?,0,0,'',?) RETURNING id", writer, device, at)) != 1 {
			return pagerecord.ErrDenied
		}
		return nil
	})
	if errors.Is(err, pagerecord.ErrNotOwner) {
		return pagerecord.ErrDenied
	}
	return err
}

func (s *Store) Save(ctx context.Context, p *pagerecord.Page, steps []*pagerecord.Step) error {
	rev, left, over := p.Revision, p.Left, false
	var changes []kept
	err := s.run(ctx, p, func(t *tx) error {
		changes = s.current.kept
		for _, step := range steps {
			if step.Change.Revision != rev+1 {
				return pagerecord.ErrNotOwner
			}
			if t.guest != "" && step.Guest != t.guest {
				return pagerecord.ErrDenied
			}
			if step.Writer != "" {
				w := step.From
				if err := t.guestMay(w.Device, step.Guest); err != nil {
					return err
				}
				if len(t.query("UPDATE writers SET number=?,revision=?,hash=?,at=? WHERE id=? AND device=? AND number=?-1 RETURNING id", w.Number, rev+1, hex.EncodeToString(w.Hash), step.Change.At, step.Writer, w.Device, w.Number)) != 1 {
					return pagerecord.ErrDenied
				}
			} else if step.Guest != "" {
				if err := t.guestMay(step.Guest, step.Guest); err != nil {
					return err
				}
			}
			t.rows(step)
			changes = t.keepChange(step, changes)
			over = t.keepVersions(step) || over
			if err := t.measure(); err != nil {
				return err
			}
			if len(step.Trash) != 0 {
				left = t.left()
			}
			rev++
		}
		if len(t.query("UPDATE page SET revision=? WHERE revision=? AND id=? RETURNING id", rev, p.Revision, s.id)) != 1 {
			return pagerecord.ErrNotOwner
		}
		return nil
	})
	if err == nil {
		p.Revision, p.Left, s.over, s.current.kept = rev, left, over, changes
	}
	return err
}

func (t *tx) rows(step *pagerecord.Step) {
	t.put(step.Parts)
	var count, bytes, held int
	for id, v := range step.Trash {
		for _, r := range t.query("DELETE FROM trash WHERE id=? RETURNING size,until=0", id) {
			count--
			bytes -= int(t.number(r[0]))
			held -= int(t.number(r[1]))
		}
		if v == nil {
			continue
		}
		size := pageschema.TrashBytes(id, v.Value)
		t.query("INSERT INTO trash VALUES(?,?,?,?)", id, v.Until, size, t.encode(v))
		count++
		bytes += size
		if v.Until == 0 {
			held++
		}
	}
	t.trashed(count, bytes, held)
}

// keepChange stores a step's change and removes the oldest that are too many.
// Each turn reads all of them. A tab that missed more gets a snapshot on rejoin.
func (t *tx) keepChange(step *pagerecord.Step, list []kept) []kept {
	c := step.Change
	if c.Value == nil {
		return list
	}
	t.query("INSERT INTO changes VALUES(?,?,?)", c.Revision, c.At, string(c.Value))
	list = append(slices.Clip(list), kept{c.Revision, len(c.Value)})
	from, bytes := len(list), 0
	for from > 0 {
		k := list[from-1]
		if bytes += k.bytes; bytes > keptBytes || k.revision < step.KeepFrom || k.revision+keptChanges <= c.Revision {
			break
		}
		from--
	}
	if from > 0 {
		t.query("DELETE FROM changes WHERE revision<=?", list[from-1].revision)
	}
	return list[from:]
}

// keepVersions stores a step's versions and removes the oldest that are too many.
// The page has the sum of their sizes, so that no edit reads them all. over tells
// that too many are left.
func (t *tx) keepVersions(step *pagerecord.Step) (over bool) {
	if len(step.Versions) == 0 {
		return false
	}
	bytes, before := 0, 0
	for _, r := range t.query("SELECT version_bytes FROM page") {
		bytes = int(t.number(r[0]))
	}
	before = bytes
	c := step.Change
	for _, v := range step.Versions {
		if bytes+len(v.Value) > mostHeld {
			continue
		}
		v.Revision, v.At = c.Revision, c.At
		bytes += len(v.Value) * len(t.query("INSERT INTO versions SELECT ?1,?2,?3,?4,?5,?6 WHERE ?4='' OR NOT EXISTS(SELECT 1 FROM versions WHERE id=?1 AND person=?4 AND at>?3-?7) RETURNING 1", v.ID, v.Revision, v.At, v.Person, len(v.Value), t.encode(v), pagerecord.TypingVersion))
	}
	bytes = t.fit(bytes, mostGone)
	if bytes != before {
		t.query("UPDATE page SET version_bytes=?", bytes)
	}
	return bytes > pagerecord.VersionBytes
}

// fit removes the oldest versions, but only so many, and returns what is left.
func (t *tx) fit(bytes, most int) int {
	for ; most > 0 && bytes > pagerecord.VersionBytes && t.err == nil; most-- {
		gone := t.query("DELETE FROM versions WHERE (id,revision)=(SELECT id,revision FROM versions ORDER BY at,revision,id DESC LIMIT 1) RETURNING size")
		if len(gone) != 1 {
			t.err = cmp.Or(t.err, errors.New("the sizes of the versions do not add up"))
			return bytes
		}
		bytes -= int(t.number(gone[0][0]))
	}
	return bytes
}

func (t *tx) partSize(id string, raw []byte) int {
	switch id {
	case "html":
		return 0
	case "meta":
		var meta map[string]any
		t.decode(string(raw), &meta)
		if t.err != nil {
			return 0
		}
		files, _ := meta["attachments"].([]any)
		n, err := sharepage.HostedBytes(meta, nil, len(files))
		if err != nil {
			t.err = err
		}
		return n - sharepage.HostedBraces(0)
	default:
		return sharepage.HostedBlockBytes(id, raw)
	}
}

func (t *tx) measure() error {
	rows := t.query("UPDATE page SET size=(SELECT coalesce(sum(size),0)+CASE WHEN sum(blocks)>0 THEN 1 ELSE 2 END FROM packs) RETURNING size")
	if len(rows) != 1 || t.number(rows[0][0]) > limit {
		return ErrCapacity
	}
	return t.err
}

// trashed adds to what the page row knows of the trash, so that no edit reads
// all of it.
func (t *tx) trashed(count, bytes, held int) {
	if count != 0 || bytes != 0 || held != 0 {
		t.query("UPDATE page SET trash_count=trash_count+?,trash_bytes=trash_bytes+?,trash_held=trash_held+?", count, bytes, held)
	}
}

func (t *tx) left() (out pagerecord.Left) {
	for _, r := range t.query("SELECT trash_count,trash_bytes,trash_held>0 FROM page") {
		out = pagerecord.Left{Blocks: int(t.number(r[0])), Bytes: int(t.number(r[1])), Held: r[2] == "1"}
	}
	return
}

func (s *Store) InTrash(ctx context.Context, p *pagerecord.Page, ids []string) (found bool, err error) {
	err = s.run(ctx, p, func(t *tx) error {
		for _, id := range ids {
			if len(t.query("SELECT 1 FROM trash WHERE id=?", id)) != 0 {
				found = true
				break
			}
		}
		return nil
	})
	return
}

func (s *Store) Trash(ctx context.Context, p *pagerecord.Page, now uint64) (map[string]*pagerecord.Trashed, error) {
	out := map[string]*pagerecord.Trashed{}
	err := s.run(ctx, p, func(t *tx) error {
		for _, r := range t.query("SELECT id,value FROM trash WHERE until=0 OR until>=?", now) {
			var v pagerecord.Trashed
			t.decode(r[1], &v)
			out[r[0]] = &v
		}
		return nil
	})
	return out, err
}

func (s *Store) Versions(ctx context.Context, p *pagerecord.Page, id string, now uint64) ([]pagerecord.Version, error) {
	return s.versions(ctx, p, now, " AND id=? ORDER BY revision DESC", id)
}

func (s *Store) AllVersions(ctx context.Context, p *pagerecord.Page, now uint64) ([]pagerecord.Version, error) {
	return s.versions(ctx, p, now, " ORDER BY id,revision")
}

func (s *Store) versions(ctx context.Context, p *pagerecord.Page, now uint64, suffix string, args ...any) (list []pagerecord.Version, err error) {
	err = s.run(ctx, p, func(t *tx) error {
		for _, r := range t.query("SELECT value FROM versions WHERE at>=?"+suffix, append([]any{int64(now) - pagerecord.KeptFor}, args...)...) {
			var v pagerecord.Version
			t.decode(r[0], &v)
			list = append(list, v)
		}
		return nil
	})
	return
}

// Expire removes all that is due.
func (s *Store) Expire(ctx context.Context, now uint64) error {
	for {
		if more, err := s.Clean(ctx, now); err != nil || !more {
			return err
		}
	}
}

// Clean is one bounded step of Expire. more tells that there may be more to do.
func (s *Store) Clean(ctx context.Context, now uint64) (more bool, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if !t.exists() {
			return nil
		}
		left, old := cleaned, int64(now)-pagerecord.KeptFor
		gone := func(q string, before int64) (bytes int) {
			for _, r := range t.query(q, before, left) {
				left--
				bytes += int(t.number(r[0]))
			}
			return
		}
		// None of these is held.
		trash := gone("DELETE FROM trash WHERE id IN (SELECT id FROM trash WHERE until>0 AND until<? LIMIT ?) RETURNING size", int64(now))
		t.trashed(left-cleaned, -trash, 0)
		gone("DELETE FROM changes WHERE revision IN (SELECT revision FROM changes WHERE at<? LIMIT ?) RETURNING 0", old)
		gone("DELETE FROM writers WHERE id IN (SELECT id FROM writers WHERE at<? LIMIT ?) RETURNING 0", int64(now)-pagerecord.WriterKeptFor)
		bytes := gone("DELETE FROM versions WHERE (id,revision) IN (SELECT id,revision FROM versions WHERE at<? ORDER BY at LIMIT ?) RETURNING size", old)
		for _, r := range t.query("SELECT version_bytes FROM page") {
			before := int(t.number(r[0]))
			after := t.fit(before-bytes, left)
			if after != before {
				t.query("UPDATE page SET version_bytes=?", after)
			}
			more = left == 0 || after > pagerecord.VersionBytes
		}
		return nil
	})
	return more && err == nil, err
}

// Over tells that a step left more earlier versions than a page aims to keep, so
// that Clean should run soon.
func (s *Store) Over() bool { return s.over }
