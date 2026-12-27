// Package objectstore keeps one page in one Durable Object's SQLite database.
package objectstore

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

//go:embed schema.sql
var schema string

// Database executes synchronously. Transaction rolls back on callback error.
// Query returns text and integer columns in their text or decimal form.
type Database interface {
	Transaction(func() error) error
	Query(string, ...any) ([][]string, error)
}

// Store belongs to the object's exclusive turn. A new turn starts a new
// instance. Neither handles nor page data escape into the shared runtime.
type Store struct {
	db      Database
	id      string
	current *handle
	closed  bool
	guest   string
	writer  *string
	over    bool
}

var _ pageowner.Store = (*Store)(nil)

func New(db Database, id string) *Store { return &Store{db: db, id: id} }

// ForGuest binds a request to the grant of the person who was admitted. Every
// step checks it again as it is stored.
func ForGuest(db Database, page, guest string) (*Store, error) {
	if guest == "" {
		return nil, pagerecord.ErrDenied
	}
	return &Store{db: db, id: page, guest: guest}, nil
}

// Only makes Load read this writer and no other. A turn that stores the change of
// one tab needs no more.
func (s *Store) Only(writer string) { s.writer = &writer }

type handle struct {
	store *Store
	seed  [32]byte
	kept  []kept
}

// kept is a change that the page still has.
type kept struct {
	revision uint64
	bytes    int
}

func pageSeed(stored string) (seed [32]byte, err error) {
	raw, err := hex.DecodeString(stored)
	if err != nil || len(raw) != len(seed) {
		return seed, errors.New("invalid page key")
	}
	return [32]byte(raw), nil
}

func (h *handle) Hash(change []byte) []byte {
	m := hmac.New(sha256.New, h.seed[:])
	m.Write(change)
	return m.Sum(nil)
}

func (s *Store) Close() error { s.closed = true; s.current = nil; return nil }

// tx keeps the first storage error. Skip later statements on failure and
// return the original error to the transaction for rollback.
type tx struct {
	guest string
	seed  [32]byte
	db    Database
	err   error
}

func (t *tx) query(q string, args ...any) [][]string {
	if t.err != nil {
		return nil
	}
	var rows [][]string
	rows, t.err = t.db.Query(q, args...)
	return rows
}

func (t *tx) number(raw string) uint64 {
	if t.err != nil {
		return 0
	}
	var n uint64
	n, t.err = strconv.ParseUint(raw, 10, 64)
	return n
}

func (t *tx) decode(raw string, v any) {
	if t.err == nil {
		t.err = json.Unmarshal([]byte(raw), v)
	}
}

func (t *tx) encode(v any) string {
	if t.err != nil {
		return ""
	}
	var b []byte
	b, t.err = json.Marshal(v)
	return string(b)
}

// exists tells whether the page has its tables. A look into sqlite_schema would
// read a row for each of them, several times in a turn.
func (t *tx) exists() bool {
	return len(t.query("SELECT 1 FROM pragma_table_info('page') LIMIT 1")) == 1
}

// Upgrade brings the tables of an earlier build up to date, in one step. The
// caller runs it before anything else of the page.
func (s *Store) Upgrade(ctx context.Context) error {
	return s.owner(ctx, nil, func(t *tx) error {
		have := map[string]bool{}
		for _, r := range t.query("SELECT name FROM sqlite_schema WHERE name IN ('parts','version_age','version_person')") {
			have[r[0]] = true
		}
		if !have["parts"] {
			return nil
		}
		if !have["version_age"] {
			t.query("ALTER TABLE page ADD COLUMN version_bytes INTEGER NOT NULL DEFAULT 0")
		}
		for _, column := range []string{"trash_count", "trash_bytes", "trash_held"} {
			t.query("ALTER TABLE page ADD COLUMN " + column + " INTEGER NOT NULL DEFAULT 0")
		}
		t.query("UPDATE page SET (trash_count,trash_bytes,trash_held)=(SELECT count(*),coalesce(sum(size),0),coalesce(sum(until=0),0) FROM trash)")
		t.query(schema)
		if !have["version_person"] {
			t.query("UPDATE page SET version_bytes=(SELECT coalesce(sum(size),0) FROM versions)")
			// One edit could not afford to remove all that were kept before.
			t.query("DELETE FROM changes WHERE revision<=(SELECT max(revision) FROM changes)-?", keptChanges)
		}
		// Each block had a row.
		for _, r := range t.query("SELECT seed FROM page") {
			seed, err := pageSeed(r[0])
			if err != nil {
				return err
			}
			t.seed = seed
		}
		parts := map[string][]byte{}
		for _, r := range t.query("SELECT id,value FROM parts") {
			parts[r[0]] = []byte(r[1])
		}
		t.put(parts)
		t.query("DROP TABLE parts")
		return nil
	})
}

func (s *Store) owner(ctx context.Context, p *pagerecord.Page, fn func(*tx) error) error {
	if s.guest != "" {
		return pagerecord.ErrDenied
	}
	return s.run(ctx, p, fn)
}

func (s *Store) run(ctx context.Context, p *pagerecord.Page, fn func(*tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.db.Transaction(func() error {
		if s.closed || p != nil && (p.ID != s.id || s.current == nil || p.Handle != s.current) {
			return pagerecord.ErrNotOwner
		}
		t := &tx{db: s.db, guest: s.guest}
		if s.current != nil {
			t.seed = s.current.seed
		}
		if s.guest != "" && (!t.exists() || len(t.query("SELECT 1 FROM addresses JOIN page WHERE page.id=? AND addresses.id=? AND kind=? AND ended=0", s.id, s.guest, pagerecord.PersonAddress)) != 1) {
			return pagerecord.ErrDenied
		}
		err := fn(t)
		if t.err != nil {
			return t.err
		}
		return err
	})
}

func (s *Store) Fresh(id string) (*pagerecord.Page, error) {
	if id != s.id || s.closed {
		return nil, pagerecord.ErrNoPage
	}
	h := &handle{store: s}
	if _, err := rand.Read(h.seed[:]); err != nil {
		return nil, err
	}
	return &pagerecord.Page{ID: id, Handle: h}, nil
}

// Staged recovers a fresh handle from the private upload record. Only the
// object's owner path supplies this seed, never a publication request.
func (s *Store) Staged(seed [32]byte) (*pagerecord.Page, error) {
	if s.closed || s.guest != "" || seed == ([32]byte{}) {
		return nil, pagerecord.ErrDenied
	}
	return &pagerecord.Page{ID: s.id, Handle: &handle{store: s, seed: seed}}, nil
}

func (s *Store) Create(ctx context.Context, id string, at uint64, parts map[string][]byte, trash map[string]*pagerecord.Trashed) error {
	p, err := s.Fresh(id)
	if err != nil {
		return err
	}
	return s.owner(ctx, nil, func(t *tx) error { return s.create(t, p, at, parts, trash) })
}

func (s *Store) create(t *tx, p *pagerecord.Page, at uint64, parts map[string][]byte, trash map[string]*pagerecord.Trashed) error {
	h, ok := p.Handle.(*handle)
	if !ok || h.store != s || p.ID != s.id {
		return pagerecord.ErrNotOwner
	}
	t.seed = h.seed
	t.query(schema)
	if len(t.query("SELECT 1 FROM page")) != 0 {
		return errors.New("page exists")
	}
	t.query("INSERT INTO page(id,revision,seed,size) VALUES(?,1,?,0)", s.id, hex.EncodeToString(h.seed[:]))
	t.rows(&pagerecord.Step{Change: pagerecord.Change{Revision: 1, At: at}, Parts: parts, Trash: trash})
	return t.measure()
}

func (s *Store) Pages(ctx context.Context) (ids []string, err error) {
	err = s.run(ctx, nil, func(t *tx) error {
		if t.exists() && len(t.query("SELECT 1 FROM page WHERE id=?", s.id)) != 0 {
			ids = []string{s.id}
		}
		return nil
	})
	return
}

func (s *Store) Delete(ctx context.Context, ids ...string) error {
	dropped := false
	err := s.owner(ctx, nil, func(t *tx) error {
		for _, id := range ids {
			if id != s.id {
				continue
			}
			t.query(schema)
			t.query("INSERT OR IGNORE INTO retired VALUES(?)", id)
			t.query("DELETE FROM packs; DELETE FROM changes; DELETE FROM trash; DELETE FROM versions; DELETE FROM writers; DELETE FROM devices; DELETE FROM addresses; DELETE FROM threads; DELETE FROM comments; DELETE FROM standing; DELETE FROM page")
			dropped = true
		}
		return nil
	})
	if err == nil && dropped {
		s.current = nil
	}
	return err
}

func (s *Store) Load(ctx context.Context, id string) (*pagerecord.Page, error) {
	h := &handle{store: s}
	p := &pagerecord.Page{ID: id, Handle: h, Devices: map[string]bool{}}
	err := s.run(ctx, nil, func(t *tx) error {
		if id != s.id || !t.exists() {
			return pagerecord.ErrNoPage
		}
		rows := t.query("SELECT revision,seed,size FROM page WHERE id=?", id)
		if len(rows) != 1 {
			return pagerecord.ErrNoPage
		}
		row := rows[0]
		if t.number(row[2]) > limit {
			return ErrCapacity
		}
		var err error
		if h.seed, err = pageSeed(row[1]); err != nil {
			return err
		}
		p.Revision = t.number(row[0])
		p.Parts = t.parts()
		for _, r := range t.query("SELECT revision,at,value FROM changes ORDER BY revision") {
			p.Changes = append(p.Changes, pagerecord.Change{Revision: t.number(r[0]), At: t.number(r[1]), Value: []byte(r[2])})
			h.kept = append(h.kept, kept{t.number(r[0]), len(r[2])})
		}
		for _, r := range t.query("SELECT id FROM devices") {
			p.Devices[r[0]] = true
		}
		p.Writers = t.writers(s.writer)
		p.Left = t.left()
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.current = h
	return p, nil
}

// Meta returns the page's metadata as it is stored, without reading the rest.
func (s *Store) Meta(ctx context.Context) (meta []byte, err error) {
	err = s.run(ctx, nil, func(t *tx) error {
		if !t.exists() {
			return pagerecord.ErrNoPage
		}
		rows := t.query("SELECT value FROM packs WHERE id='meta'")
		if len(rows) != 1 {
			return pagerecord.ErrNoPage
		}
		meta = []byte(rows[0][0])
		return nil
	})
	return meta, err
}

func (s *Store) Reread(ctx context.Context, p *pagerecord.Page) (parts map[string][]byte, err error) {
	err = s.run(ctx, p, func(t *tx) error { parts = t.parts(); return nil })
	return
}

// writers returns all, or only one.
func (t *tx) writers(only *string) map[string]pagerecord.Writer {
	q, args := "SELECT id,device,number,revision,hash FROM writers", []any{}
	if only != nil {
		q, args = q+" WHERE id=?", []any{*only}
	}
	out := map[string]pagerecord.Writer{}
	for _, r := range t.query(q, args...) {
		hash, err := hex.DecodeString(r[4])
		if err != nil {
			t.err = err
			break
		}
		out[r[0]] = pagerecord.Writer{Device: r[1], Number: t.number(r[2]), Revision: t.number(r[3]), Hash: hash}
	}
	return out
}

func (s *Store) Recount(ctx context.Context, p *pagerecord.Page) (writers map[string]pagerecord.Writer, err error) {
	var left pagerecord.Left
	err = s.run(ctx, p, func(t *tx) error { writers = t.writers(s.writer); left = t.left(); return nil })
	if err == nil {
		p.Left = left
	}
	return
}
