//go:build !wasm

package objectstore

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
	"github.com/tmt-ninja/tmt/go/test/colabpages/storetest"
)

// local runs the same statements on a temporary SQLite database. A separate
// runtime test crosses the JavaScript boundary on the object itself.
type local struct {
	db     *sql.DB
	tx     *sql.Tx
	before func()
	fail   int // the statement that fails, counted from 1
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
	if l.fail > 0 {
		if l.fail--; l.fail == 0 {
			return nil, errors.New("cut")
		}
	}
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
		IsFull: spacestore.DiskRefuses,
		Invite: func(id string) (string, string) {
			if id != "" {
				must(s.MakeAddresses(t.Context(), [][32]byte{{1}}, []pagerecord.Address{{ID: "visitor", Page: id, Kind: pagerecord.BrowserAddress, Edit: true, Made: 1}}))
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
	if err := db.QueryRow(tables).Scan(&names); err != nil || names != "addresses,changes,comments,devices,packs,page,retired,standing,threads,trash,versions,writers" {
		t.Fatal(names, err)
	}
	var column string
	const index = "SELECT name FROM pragma_index_info('comment_id') WHERE EXISTS (SELECT 1 FROM pragma_index_list('comments') WHERE name='comment_id' AND [unique]=1)"
	if err := db.QueryRow(index).Scan(&column); err != nil || column != "id" {
		t.Fatal("missing unique comment ID index", column, err)
	}
}

// A page of an earlier build is brought up to date in one step, wherever that was
// cut before, and keeps all that it had.
func TestAPageOfAnEarlierBuildIsBroughtUpToDate(t *testing.T) {
	const old = "DROP INDEX version_age; DROP INDEX version_person; ALTER TABLE page DROP COLUMN version_bytes; DROP TABLE standing;" +
		"WITH RECURSIVE c(i) AS (SELECT 100 UNION ALL SELECT i+1 FROM c WHERE i<5000) INSERT INTO changes SELECT i,3,'{}' FROM c"
	t.Run("without indexes", func(t *testing.T) { broughtUpToDate(t, old, keptChanges) })
	t.Run("one row for each block", func(t *testing.T) { broughtUpToDate(t, "", 2) })
}

func broughtUpToDate(t *testing.T, old string, changesLeft int) {
	ctx, f := t.Context(), fixture(t)
	s := f.Store.(*Store)
	upgrade := func() error { return s.Upgrade(ctx) }
	schemaOf := func() (names string) {
		t.Helper()
		if err := s.db.(*local).db.QueryRow("SELECT coalesce(group_concat(name||coalesce(sql,''),char(10)),'') FROM (SELECT name,sql FROM sqlite_schema ORDER BY name)").Scan(&names); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := upgrade(); err != nil || schemaOf() != "" {
		t.Fatal("an object without a page got tables", err)
	}
	want := map[string][]byte{"meta": []byte("{}"), "html": []byte(`""`), "large": []byte(strings.Repeat("ü", ownRow))}
	for i := range 300 {
		want[fmt.Sprint("block-", i)] = fmt.Appendf(nil, `{"text":"12 34 ü %d"}`, i)
	}
	trash := map[string]*pagerecord.Trashed{}
	for i := range 5 {
		trash[fmt.Sprint("gone-", i)] = &pagerecord.Trashed{HiddenBlock: pageschema.HiddenBlock{Until: uint64(i / 2)}, Value: []byte("{}")}
	}
	if err := s.Create(ctx, s.id, 1, want, trash); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	save := func(at uint64, value string) {
		t.Helper()
		step := &pagerecord.Step{Change: pagerecord.Change{Revision: p.Revision + 1, At: at, Value: []byte("{}")}, KeepFrom: 1,
			Versions: []pagerecord.Version{{ID: "block", Person: "robin", Value: []byte(value)}}}
		if err := s.Save(ctx, p, []*pagerecord.Step{step}); err != nil {
			t.Fatal(err)
		}
	}
	save(2, "first")
	save(2+2*pagerecord.TypingVersion, "second")
	present, size := schemaOf(), sizeOf(t, s)
	l := s.db.(*local)
	if _, err := l.db.Exec("ALTER TABLE page DROP COLUMN trash_count; ALTER TABLE page DROP COLUMN trash_bytes; ALTER TABLE page DROP COLUMN trash_held; DROP TABLE packs; CREATE TABLE parts(id TEXT PRIMARY KEY, value TEXT NOT NULL, size INTEGER NOT NULL) WITHOUT ROWID"); err != nil {
		t.Fatal(err)
	}
	for id, raw := range want {
		if _, err := l.db.Exec("INSERT INTO parts VALUES(?,?,1)", id, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.db.Exec(old); err != nil {
		t.Fatal(err)
	}
	earlier := schemaOf()
	var seed string
	if err := l.db.QueryRow("SELECT seed FROM page").Scan(&seed); err != nil {
		t.Fatal(err)
	}
	for _, damaged := range []string{"", seed[2:], seed + "00", seed[1:], "x" + seed[1:]} {
		if _, err := l.db.Exec("UPDATE page SET seed=?", damaged); err != nil {
			t.Fatal(err)
		}
		if err := upgrade(); err == nil || schemaOf() != earlier {
			t.Fatal("a page with a damaged key was changed:", len(damaged), err)
		}
		var rows int
		if err := l.db.QueryRow("SELECT count(*) FROM parts").Scan(&rows); err != nil || rows != len(want) {
			t.Fatal(rows, err)
		}
	}
	if _, err := l.db.Exec("UPDATE page SET seed=?", seed); err != nil {
		t.Fatal(err)
	}
	cuts := 0
	for ; ; cuts++ {
		l.fail = cuts + 1
		err := upgrade()
		if l.fail != 0 { // it came to its end before
			l.fail = 0
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		if err == nil || schemaOf() != earlier {
			t.Fatal("a cut upgrade left something:", cuts, err)
		}
	}
	if cuts < 60 {
		t.Fatal("cuts:", cuts)
	}
	if got := sizeOf(t, s); got != size {
		t.Fatal("the size changed:", got, size)
	}
	checkTrash(t, s, 5, 2)
	if got := schemaOf(); strings.Count(got, "\n") != strings.Count(present, "\n") || !strings.Contains(got, "version_person") {
		t.Fatal(got)
	}
	var bytes, changes int
	if err := l.db.QueryRow("SELECT version_bytes,(SELECT count(*) FROM changes) FROM page").Scan(&bytes, &changes); err != nil || bytes != len("firstsecond") || changes != changesLeft {
		t.Fatal(bytes, changes, err)
	}
	if err := upgrade(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.Exec("DELETE FROM changes"); err != nil {
		t.Fatal(err)
	}
	if p, err = s.Load(ctx, s.id); err != nil || !maps.EqualFunc(p.Parts, want, slices.Equal) {
		t.Fatal("the page is another one", len(p.Parts), err)
	}
	save(3+2*pagerecord.TypingVersion, "too soon")
	save(4+4*pagerecord.TypingVersion, "third")
	list, err := s.Versions(ctx, p, "block", 0)
	if err != nil || len(list) != 3 || string(list[0].Value) != "third" || string(list[2].Value) != "first" {
		t.Fatal(list, err)
	}
}

// One large change does not have to remove all that is too much then.
func TestOneChangeRemovesOnlySoManyVersions(t *testing.T) {
	ctx, f := t.Context(), fixture(t)
	s := f.Store.(*Store)
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	db := s.db.(*local).db
	const small = 80000
	if _, err := db.Exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?1) INSERT INTO versions SELECT 'block-'||(i%60),i,i,'',104,'{}' FROM c; UPDATE page SET version_bytes=104*?1", small); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	count := func() (n, bytes int) {
		if err := db.QueryRow("SELECT count(*),(SELECT version_bytes FROM page) FROM versions").Scan(&n, &bytes); err != nil {
			t.Fatal(err)
		}
		return
	}
	step := &pagerecord.Step{Change: pagerecord.Change{Revision: 2, At: small + 1}, Versions: []pagerecord.Version{{ID: "large", Value: []byte(strings.Repeat("v", 100000))}}}
	if err := s.Save(ctx, p, []*pagerecord.Step{step}); err != nil {
		t.Fatal(err)
	}
	if n, bytes := count(); n != small+1-mostGone || bytes <= pagerecord.VersionBytes {
		t.Fatal(n, bytes)
	}
	if err := s.Expire(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if n, bytes := count(); bytes > pagerecord.VersionBytes || bytes != 104*(n-1)+100000 {
		t.Fatal(n, bytes)
	}
}

// Large changes one after the other stay below the most, and the cleanup comes to
// its end in bounded steps, wherever one is cut.
func TestTheCleanupGoesOnUntilItIsDone(t *testing.T) {
	ctx, f := t.Context(), fixture(t)
	s := f.Store.(*Store)
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	l := s.db.(*local)
	if _, err := l.db.Exec("WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<80000) INSERT INTO versions SELECT 'block-'||(i%60),i,i,'',104,'{}' FROM c; UPDATE page SET version_bytes=80000*104"); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	count := func() (n, bytes int) {
		t.Helper()
		var sum int
		if err := l.db.QueryRow("SELECT count(*),sum(size),(SELECT version_bytes FROM page) FROM versions").Scan(&n, &sum, &bytes); err != nil || sum != bytes {
			t.Fatal(sum, bytes, err)
		}
		return
	}
	most := 0
	for n := range 20 {
		step := &pagerecord.Step{Change: pagerecord.Change{Revision: p.Revision + 1, At: uint64(100000 + n)}}
		for i := range 10 {
			step.Versions = append(step.Versions, pagerecord.Version{ID: fmt.Sprint("large-", i), Value: make([]byte, 100000)})
		}
		if err := s.Save(ctx, p, []*pagerecord.Step{step}); err != nil || !s.Over() {
			t.Fatal(n, err)
		}
		_, bytes := count()
		most = max(most, bytes)
	}
	if most > mostHeld || most < mostHeld-200000 {
		t.Fatal("the versions took", most)
	}
	steps := 0
	for more := true; more; steps++ {
		before, _ := count()
		l.fail = 7 // between two removals
		if _, err := s.Clean(ctx, 1); err == nil {
			t.Fatal("the step was not cut")
		}
		if n, _ := count(); n != before {
			t.Fatal("a cut step left something")
		}
		s = New(l, s.id)
		if more, err = s.Clean(ctx, 1); err != nil {
			t.Fatal(err)
		}
		if n, _ := count(); before-n > cleaned {
			t.Fatal("one step removed", before-n)
		}
		if n, bytes := count(); !more && (bytes > pagerecord.VersionBytes || bytes+100000 < pagerecord.VersionBytes) {
			t.Fatal(n, bytes)
		} else if steps == 1000 {
			t.Fatal("no end of the steps")
		}
	}
	if steps < 100 {
		t.Fatal("steps:", steps)
	}
}

// Every turn reads the kept changes, so many small ones may not pile up.
func TestSmallChangesDoNotPileUp(t *testing.T) {
	ctx, f := t.Context(), fixture(t)
	s := f.Store.(*Store)
	if err := s.Create(ctx, s.id, 1, map[string][]byte{"meta": []byte("{}")}, nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.Load(ctx, s.id)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 * keptChanges {
		step := &pagerecord.Step{Change: pagerecord.Change{Revision: p.Revision + 1, At: 2, Value: []byte("{}")}, KeepFrom: 1}
		if err = s.Save(ctx, p, []*pagerecord.Step{step}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err = s.Load(ctx, s.id); err != nil || len(p.Changes) != keptChanges || p.Changes[keptChanges-1].Revision != p.Revision {
		t.Fatal(len(p.Changes), err)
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
	if _, err = wrong.Load(ctx, id); err != pagerecord.ErrDenied {
		t.Fatal(err)
	}
	const guest = "10000000-0000-4000-8000-000000000009"
	if err = s.MakeAddresses(ctx, [][32]byte{{9}}, []pagerecord.Address{{ID: guest, Page: id, Edit: true, Kind: pagerecord.PersonAddress, Name: "Robin"}}); err != nil {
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
	if err = right.Delete(ctx, id); err != pagerecord.ErrDenied {
		t.Fatal(err)
	}
	if _, err = right.EndAddresses(ctx, guest, "", 2); err != pagerecord.ErrDenied {
		t.Fatal(err)
	}
	if _, err = s.EndAddresses(ctx, guest, "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err = right.Reread(ctx, p); err != pagerecord.ErrDenied {
		t.Fatal(err)
	}
}

func TestEndAddresses(t *testing.T) {
	ctx := t.Context()
	s := fixture(t).Store.(*Store)
	if err := s.Create(ctx, s.id, 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	list := []pagerecord.Address{}
	for _, id := range []string{"one", "two", "three"} {
		list = append(list, pagerecord.Address{ID: id, Page: s.id, Kind: pagerecord.BrowserAddress})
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
	if _, err := s.OpenAddress(ctx, "one"); err != pagerecord.ErrDenied {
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
	err = s.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: 2}, Parts: map[string][]byte{"b": []byte("{}")}}})
	if err != ErrCapacity || p.Revision != 1 {
		t.Fatal(err, p.Revision)
	}
	if got, err := s.Load(ctx, id); err != nil || got.Revision != 1 || got.Parts["b"] != nil {
		t.Fatal(err)
	}
}
