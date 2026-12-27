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

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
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
	over    bool
}

var _ pageowner.Store = (*Store)(nil)

func New(db Database, id string) *Store { return &Store{db: db, id: id} }

// ForGuest binds a request to the grant of the person who was admitted. Every
// step checks it again as it is stored.
func ForGuest(db Database, page, guest string) (*Store, error) {
	if guest == "" {
		return nil, colabpage.ErrDenied
	}
	return &Store{db: db, id: page, guest: guest}, nil
}

type handle struct {
	store *Store
	seed  [32]byte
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

// exists tells whether the page has its tables.
func (t *tx) exists() bool {
	return len(t.query("SELECT 1 FROM sqlite_schema WHERE type='table' AND name='page'")) == 1
}

// Upgrade brings the tables of an earlier build up to date, in one step. The
// caller runs it before anything else of the page.
func (s *Store) Upgrade(ctx context.Context) error {
	return s.owner(ctx, nil, func(t *tx) error {
		have := map[string]bool{}
		for _, r := range t.query("SELECT name FROM sqlite_schema WHERE name IN ('page','version_age','version_person')") {
			have[r[0]] = true
		}
		if !have["page"] || have["version_person"] {
			return nil
		}
		if !have["version_age"] {
			t.query("ALTER TABLE page ADD COLUMN version_bytes INTEGER NOT NULL DEFAULT 0")
		}
		t.query(schema)
		t.query("UPDATE page SET version_bytes=(SELECT coalesce(sum(size),0) FROM versions)")
		// One edit could not afford to remove all that were kept before.
		t.query("DELETE FROM changes WHERE revision<=(SELECT max(revision) FROM changes)-?", keptChanges)
		return nil
	})
}

func (s *Store) owner(ctx context.Context, p *colabpage.Page, fn func(*tx) error) error {
	if s.guest != "" {
		return colabpage.ErrDenied
	}
	return s.run(ctx, p, fn)
}

func (s *Store) run(ctx context.Context, p *colabpage.Page, fn func(*tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.db.Transaction(func() error {
		if s.closed || p != nil && (p.ID != s.id || s.current == nil || p.Handle != s.current) {
			return colabpage.ErrNotOwner
		}
		t := &tx{db: s.db, guest: s.guest}
		if s.guest != "" && (!t.exists() || len(t.query("SELECT 1 FROM addresses JOIN page WHERE page.id=? AND addresses.id=? AND kind=? AND ended=0", s.id, s.guest, colabpage.PersonAddress)) != 1) {
			return colabpage.ErrDenied
		}
		err := fn(t)
		if t.err != nil {
			return t.err
		}
		return err
	})
}

func (s *Store) Fresh(id string) (*colabpage.Page, error) {
	if id != s.id || s.closed {
		return nil, colabpage.ErrNoPage
	}
	h := &handle{store: s}
	if _, err := rand.Read(h.seed[:]); err != nil {
		return nil, err
	}
	return &colabpage.Page{ID: id, Handle: h}, nil
}

// Staged recovers a fresh handle from the private upload record. Only the
// object's owner path supplies this seed, never a publication request.
func (s *Store) Staged(seed [32]byte) (*colabpage.Page, error) {
	if s.closed || s.guest != "" || seed == ([32]byte{}) {
		return nil, colabpage.ErrDenied
	}
	return &colabpage.Page{ID: s.id, Handle: &handle{store: s, seed: seed}}, nil
}

func (s *Store) Create(ctx context.Context, id string, at uint64, parts map[string][]byte, trash map[string]*colabpage.Trashed) error {
	p, err := s.Fresh(id)
	if err != nil {
		return err
	}
	return s.owner(ctx, nil, func(t *tx) error { return s.create(t, p, at, parts, trash) })
}

func (s *Store) create(t *tx, p *colabpage.Page, at uint64, parts map[string][]byte, trash map[string]*colabpage.Trashed) error {
	h, ok := p.Handle.(*handle)
	if !ok || h.store != s || p.ID != s.id {
		return colabpage.ErrNotOwner
	}
	t.query(schema)
	if len(t.query("SELECT 1 FROM page")) != 0 {
		return errors.New("page exists")
	}
	t.query("INSERT INTO page(id,revision,seed,size) VALUES(?,1,?,0)", s.id, hex.EncodeToString(h.seed[:]))
	t.rows(&colabpage.Step{Change: colabpage.Change{Revision: 1, At: at}, Parts: parts, Trash: trash})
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
			t.query("DELETE FROM parts; DELETE FROM changes; DELETE FROM trash; DELETE FROM versions; DELETE FROM writers; DELETE FROM devices; DELETE FROM addresses; DELETE FROM threads; DELETE FROM comments; DELETE FROM standing; DELETE FROM page")
			dropped = true
		}
		return nil
	})
	if err == nil && dropped {
		s.current = nil
	}
	return err
}

func (s *Store) Load(ctx context.Context, id string) (*colabpage.Page, error) {
	h := &handle{store: s}
	p := &colabpage.Page{ID: id, Handle: h, Devices: map[string]bool{}}
	err := s.run(ctx, nil, func(t *tx) error {
		if id != s.id || !t.exists() {
			return colabpage.ErrNoPage
		}
		rows := t.query("SELECT revision,seed,size FROM page WHERE id=?", id)
		if len(rows) != 1 {
			return colabpage.ErrNoPage
		}
		row := rows[0]
		if t.number(row[2]) > limit {
			return ErrCapacity
		}
		seed, err := hex.DecodeString(row[1])
		if err != nil || len(seed) != 32 {
			return errors.New("invalid page key")
		}
		copy(h.seed[:], seed)
		p.Revision = t.number(row[0])
		p.Parts = t.parts()
		for _, r := range t.query("SELECT revision,at,value FROM changes ORDER BY revision") {
			p.Changes = append(p.Changes, colabpage.Change{Revision: t.number(r[0]), At: t.number(r[1]), Value: []byte(r[2])})
		}
		for _, r := range t.query("SELECT id FROM devices") {
			p.Devices[r[0]] = true
		}
		p.Writers = t.writers()
		p.Left = t.left()
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.current = h
	return p, nil
}

// Part returns one part of the page as it is stored, without reading the rest.
func (s *Store) Part(ctx context.Context, id string) (part []byte, err error) {
	err = s.run(ctx, nil, func(t *tx) error {
		if !t.exists() {
			return colabpage.ErrNoPage
		}
		rows := t.query("SELECT value FROM parts WHERE id=?", id)
		if len(rows) != 1 {
			return colabpage.ErrNoPage
		}
		part = []byte(rows[0][0])
		return nil
	})
	return part, err
}

func (t *tx) parts() map[string][]byte {
	m := map[string][]byte{}
	for _, r := range t.query("SELECT id,value FROM parts") {
		m[r[0]] = []byte(r[1])
	}
	return m
}

func (s *Store) Reread(ctx context.Context, p *colabpage.Page) (parts map[string][]byte, err error) {
	err = s.run(ctx, p, func(t *tx) error { parts = t.parts(); return nil })
	return
}

func (t *tx) writers() map[string]colabpage.Writer {
	out := map[string]colabpage.Writer{}
	for _, r := range t.query("SELECT id,device,number,revision,hash FROM writers") {
		hash, err := hex.DecodeString(r[4])
		if err != nil {
			t.err = err
			break
		}
		out[r[0]] = colabpage.Writer{Device: r[1], Number: t.number(r[2]), Revision: t.number(r[3]), Hash: hash}
	}
	return out
}

func (s *Store) Recount(ctx context.Context, p *colabpage.Page) (writers map[string]colabpage.Writer, err error) {
	var left colabpage.Left
	err = s.run(ctx, p, func(t *tx) error { writers = t.writers(); left = t.left(); return nil })
	if err == nil {
		p.Left = left
	}
	return
}
