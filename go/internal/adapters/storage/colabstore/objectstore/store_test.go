//go:build !wasm

package objectstore

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/colabpages/storetest"
)

// local runs the same statements on a temporary SQLite database. A separate
// runtime test crosses the JavaScript boundary on the object itself.
type local struct {
	db     *sql.DB
	tx     *sql.Tx
	before func()
}

func (l *local) Transaction(fn func() error) error {
	if before := l.before; before != nil {
		l.before = nil
		before()
	}
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	l.tx = tx
	defer tx.Rollback()
	if err = fn(); err != nil {
		return err
	}
	return tx.Commit()
}

func (l *local) Query(q string, args ...any) ([][]string, error) {
	if !strings.HasPrefix(q, "SELECT") && !strings.Contains(q, " RETURNING ") {
		_, err := l.tx.Exec(q, args...)
		return nil, err
	}
	rows, err := l.tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]string
	for rows.Next() {
		values := make([]string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range ptrs {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, values)
	}
	return out, rows.Err()
}

func TestObjectStore(t *testing.T) {
	storetest.Run(t, fixture)
	storetest.RunBeside(t, fixture)
	t.Run("Person", func(t *testing.T) { storetest.RunPerson(t, fixture(t)) })
}

func fixture(t *testing.T) storetest.Fixture {
	const page = "10000000-0000-4000-8000-000000000001"
	path := filepath.Join(t.TempDir(), "object.sqlite")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func() *local {
		db, err := sql.Open("sqlite", path)
		must(err)
		db.SetMaxOpenConns(1)
		_, err = db.Exec("PRAGMA journal_mode=WAL")
		must(err)
		t.Cleanup(func() { must(db.Close()) })
		return &local{db: db}
	}
	db := open()
	s := New(db, page)
	return storetest.Fixture{
		Store:  s,
		Reopen: func() pageowner.Store { must(db.db.Close()); return New(open(), page) },
		Full: func() func() {
			var max int
			must(db.db.QueryRow("PRAGMA max_page_count").Scan(&max))
			_, err := db.db.Exec("PRAGMA max_page_count=1")
			must(err)
			return func() { _, err := db.db.Exec(fmt.Sprintf("PRAGMA max_page_count=%d", max)); must(err) }
		},
		IsFull: colabstore.DiskRefuses,
		Older: func() {
			_, err := db.db.Exec("DROP TABLE standing")
			must(err)
		},
		Invite: func(id string) (string, string) {
			if id != "" {
				must(s.MakeAddresses(t.Context(), [][32]byte{{1}}, []colabpage.Address{{ID: "visitor", Page: id, Kind: colabpage.BrowserAddress, Edit: true, Made: 1}}))
			}
			return "visitor", "visitor"
		},
		End: func(guest string, writes ...func() error) []error {
			db.before = func() {
				_, err := s.EndAddresses(t.Context(), guest, "", 2)
				must(err)
			}
			var errs []error
			for _, write := range writes {
				errs = append(errs, write())
			}
			return errs
		},
	}
}

func TestPageObjectSchema(t *testing.T) {
	f := fixture(t)
	s := f.Store.(*Store)
	if ids, err := s.Pages(t.Context()); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	var count int
	if err := s.db.(*local).db.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&count); err != nil || count != 0 {
		t.Fatal("reading an unknown page created schema", count, err)
	}
	if err := s.Create(t.Context(), s.id, 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	db := f.Reopen().(*Store).db.(*local).db
	var names string
	const tables = "SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_schema WHERE type='table' ORDER BY name)"
	if err := db.QueryRow(tables).Scan(&names); err != nil || names != "addresses,changes,comments,devices,page,parts,retired,standing,threads,trash,versions,writers" {
		t.Fatal(names, err)
	}
	var column string
	const index = "SELECT name FROM pragma_index_info('comment_id') WHERE EXISTS (SELECT 1 FROM pragma_index_list('comments') WHERE name='comment_id' AND [unique]=1)"
	if err := db.QueryRow(index).Scan(&column); err != nil || column != "id" {
		t.Fatal("missing unique comment ID index", column, err)
	}
}

func TestBoundStore(t *testing.T) {
	ctx := t.Context()
	const id = "10000000-0000-4000-8000-000000000001"
	f := fixture(t)
	s := f.Store.(*Store)
	if err := s.Create(ctx, id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	secret, _ := f.Invite(id)
	wrong, err := ForGuest(s.db, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wrong.Load(ctx, id); err != colabpage.ErrDenied {
		t.Fatal(err)
	}
	const guest = "10000000-0000-4000-8000-000000000009"
	if err = s.MakeAddresses(ctx, [][32]byte{{9}}, []colabpage.Address{{ID: guest, Page: id, Edit: true, Kind: colabpage.PersonAddress, Name: "Robin"}}); err != nil {
		t.Fatal(err)
	}
	right, err := ForGuest(s.db, id, guest)
	if err != nil {
		t.Fatal(err)
	}
	p, err := right.Load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = right.Delete(ctx, id); err != colabpage.ErrDenied {
		t.Fatal(err)
	}
	if _, err = right.EndAddresses(ctx, guest, "", 2); err != colabpage.ErrDenied {
		t.Fatal(err)
	}
	if _, err = s.EndAddresses(ctx, guest, "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err = right.Reread(ctx, p); err != colabpage.ErrDenied {
		t.Fatal(err)
	}
}

func TestEndAddresses(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	if err := s.Create(ctx, s.id, 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	list := []colabpage.Address{}
	for _, id := range []string{"one", "two", "three"} {
		list = append(list, colabpage.Address{ID: id, Page: s.id, Kind: colabpage.BrowserAddress})
	}
	if err := s.MakeAddresses(ctx, [][32]byte{{1}, {2}, {3}}, list); err != nil {
		t.Fatal(err)
	}
	check := func(id, page, want string) {
		t.Helper()
		ended, err := s.EndAddresses(ctx, id, page, 2)
		if err != nil || strings.Join(ended, ",") != want {
			t.Fatalf("end(%q,%q) returned %v, %v", id, page, ended, err)
		}
	}
	check("one", "other", "")
	check("", "other", "")
	check("", "", "")
	check("missing", s.id, "")
	check("one", s.id, "one")
	check("one", s.id, "")
	if _, err := s.OpenAddress(ctx, "one"); err != colabpage.ErrDenied {
		t.Fatal(err)
	}
	if _, err := s.OpenAddress(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	check("two", "", "two")
	check("", s.id, "three")
	check("", s.id, "")
}

func TestHostedCapacity(t *testing.T) {
	ctx := t.Context()
	const id = "10000000-0000-4000-8000-000000000001"
	s := fixture(t).Store.(*Store)
	parts := map[string][]byte{"meta": []byte("{}"), "html": []byte("\"\""), "a": []byte(strings.Repeat("x", limit-8))}
	if err := s.Create(ctx, id, 1, parts, nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Save(ctx, p, []*colabpage.Step{{Change: colabpage.Change{Revision: 2}, Parts: map[string][]byte{"b": []byte("{}")}}})
	if err != ErrCapacity || p.Revision != 1 {
		t.Fatal(err, p.Revision)
	}
	if got, err := s.Load(ctx, id); err != nil || got.Revision != 1 || got.Parts["b"] != nil {
		t.Fatal(err)
	}
}
