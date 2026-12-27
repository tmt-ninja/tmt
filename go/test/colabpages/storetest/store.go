// Package storetest exercises the contract shared by pageowner stores.
package storetest

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

const page, now = "10000000-0000-4000-8000-000000000001", uint64(1_900_000_000_000)

// Fixture opens an isolated store and arranges failures at its storage boundary.
// Reopen returns the same data after Close. The factory owns cleanup.
type Fixture struct {
	pageowner.Store
	Reopen func() pageowner.Store
	Full   func() (restore func())
	IsFull func(error) bool
	// Invite returns an editor's guest and device IDs. End queues revocation
	// ahead of the supplied writes and releases them only once all are waiting.
	Invite func(page string) (guest, device string)
	End    func(guest string, writes ...func() error) []error
	// Older leaves the store as a build did that knew no state of a page. It is nil
	// where such a page is refused.
	Older func()
}

// Run checks an implementation with a fresh store for each case.
func Run(t *testing.T, fresh func(*testing.T) Fixture) {
	t.Run("NothingComesBackAfterItsTime", func(t *testing.T) { checkNothingComesBackAfterItsTime(t, fresh(t).Store) })
	t.Run("TypingKeepsOneVersionForAWhile", func(t *testing.T) { checkTypingKeepsOneVersionForAWhile(t, fresh(t).Store) })
	t.Run("VersionsHaveALimit", func(t *testing.T) { checkVersionsHaveALimit(t, fresh(t).Store) })
	t.Run("TheOldestVersionsGoFirst", func(t *testing.T) { checkTheOldestVersionsGoFirst(t, fresh(t)) })
	t.Run("AFormerOwnerAndARemovedDeviceCannotSave", func(t *testing.T) { checkAFormerOwnerAndARemovedDeviceCannotSave(t, fresh(t).Store) })

	t.Run("Create", func(t *testing.T) { checkCreate(t, fresh(t)) })
	t.Run("Batch", func(t *testing.T) { checkBatch(t, fresh(t)) })
	t.Run("Guest", func(t *testing.T) { checkGuest(t, fresh(t)) })
	t.Run("UnnamedGuest", func(t *testing.T) { checkUnnamedGuest(t, fresh(t)) })
	t.Run("Ownership", func(t *testing.T) { checkOwnership(t, fresh(t).Store, fresh(t).Store) })
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t testing.TB, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("got %v, want %v", err, target)
	}
}

func block(s string) []byte {
	return fmt.Appendf(nil, `{"type":"paragraph","parent":"root","pos":"V","props":{},"text":{"s":%q,"marks":[]}}`, s)
}

func parts(texts ...string) map[string][]byte {
	out := map[string][]byte{"html": []byte(`""`), "meta": []byte(`{"title":"Secret title"}`)}
	for i, s := range texts {
		out[fmt.Sprint("block-", i)] = block(s)
	}
	return out
}

func load(t testing.TB, s pageowner.Store, id string) *pagerecord.Page {
	t.Helper()
	p, err := s.Load(t.Context(), id)
	must(t, err)
	return p
}

// store saves one step that nobody in particular made.
func store(t testing.TB, s pageowner.Store, p *pagerecord.Page, at uint64, step pagerecord.Step) {
	t.Helper()
	step.Change.Revision, step.Change.At = p.Revision+1, at
	must(t, s.Save(t.Context(), p, []*pagerecord.Step{&step}))
}

func trash(root string, until uint64, text string) *pagerecord.Trashed {
	return &pagerecord.Trashed{HiddenBlock: pageschema.HiddenBlock{Root: root, Until: until}, Value: block(text)}
}

func checkNothingComesBackAfterItsTime(t *testing.T, s pageowner.Store) {
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*pagerecord.Trashed{"gone": trash("gone", now+pagerecord.KeptFor, "Gone")}))
	p := load(t, s, page)
	store(t, s, p, now, pagerecord.Step{Versions: []pagerecord.Version{{ID: "block-0", Value: block("Old")}}})
	for at, want := range map[uint64]int{now + pagerecord.KeptFor: 1, now + pagerecord.KeptFor + 1: 0} {
		rows, err := s.Trash(t.Context(), p, at)
		must(t, err)
		versions, err := s.Versions(t.Context(), p, "block-0", at)
		must(t, err)
		if len(rows) != want || len(versions) != want {
			t.Errorf("at %d: %d deleted blocks and %d versions, want %d", at-now, len(rows), len(versions), want)
		}
	}
}

func checkTypingKeepsOneVersionForAWhile(t *testing.T, s pageowner.Store) {
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	p := load(t, s, page)
	for n, v := range []struct {
		at     uint64
		person string
		kept   bool
	}{{0, "a", true}, {1, "a", false}, {2, "b", true}, {3, "", true}, {4, "", true}, {pagerecord.TypingVersion - 1, "a", false}, {pagerecord.TypingVersion, "a", true}, {pagerecord.TypingVersion + 1, "a", false}} {
		before, err := s.Versions(t.Context(), p, "block-0", now)
		must(t, err)
		store(t, s, p, now+v.at, pagerecord.Step{Versions: []pagerecord.Version{{ID: "block-0", Person: v.person, Value: block("Old")}}})
		after, err := s.Versions(t.Context(), p, "block-0", now)
		must(t, err)
		if (len(after) > len(before)) != v.kept {
			t.Errorf("edit %d: kept %v, want %v", n, !v.kept, v.kept)
		}
	}
}

// The oldest versions go when there are too many. Deleted blocks never do.
func checkVersionsHaveALimit(t *testing.T, s pageowner.Store) {
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*pagerecord.Trashed{"gone": trash("gone", now+pagerecord.KeptFor, strings.Repeat("g", 1<<20))}))
	p := load(t, s, page)
	big := block(strings.Repeat("v", 1<<20))
	for range 10 {
		store(t, s, p, now, pagerecord.Step{Versions: []pagerecord.Version{{ID: "block-0", Value: big}}})
	}
	versions, err := s.Versions(t.Context(), p, "block-0", now)
	must(t, err)
	if len(versions) != 7 || versions[0].Revision != 11 {
		t.Fatal("wrong version history", len(versions))
	}
	if rows, err := s.Trash(t.Context(), p, now); err != nil || len(rows) != 1 {
		t.Fatal("a deleted block went for the versions", err)
	}
}

func checkAFormerOwnerAndARemovedDeviceCannotSave(t *testing.T, s pageowner.Store) {
	ctx := t.Context()
	must(t, s.Create(ctx, page, now, parts("One"), nil))
	former := load(t, s, page)
	p := load(t, s, page)
	step := func(p *pagerecord.Page, number uint64) error {
		return s.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: p.Revision + 1, At: now}, Writer: "tab", From: pagerecord.Writer{Device: "laptop", Number: number, Hash: []byte{1}}, Parts: map[string][]byte{"block-0": block("Two")}}})
	}
	if err := s.Know(ctx, p, "tab", "laptop", "", now); !errors.Is(err, pagerecord.ErrDenied) {
		t.Fatal("a device that was never let in", err)
	}
	must(t, s.Admit(ctx, p, "laptop", true))
	if err := s.Know(ctx, former, "tab", "laptop", "", now); !errors.Is(err, pagerecord.ErrDenied) {
		t.Fatal("a former owner notes a writer", err)
	}
	must(t, s.Know(ctx, p, "tab", "laptop", "", now))
	must(t, step(p, 1))
	if err := step(former, 2); !errors.Is(err, pagerecord.ErrNotOwner) {
		t.Fatal("a former owner saved", err)
	}
	if err := step(p, 3); !errors.Is(err, pagerecord.ErrDenied) {
		t.Fatal("a number was left out", err)
	}
	must(t, s.Admit(ctx, p, "laptop", false))
	if err := step(p, 2); !errors.Is(err, pagerecord.ErrDenied) {
		t.Fatal("a removed device saved", err)
	}
	if again := load(t, s, page); again.Revision != 2 || again.Writers["tab"].Number != 1 {
		t.Fatalf("a refused save left something: %+v", again)
	}
}

func absent(t *testing.T, s pageowner.Store) {
	t.Helper()
	_, err := s.Load(t.Context(), page)
	want(t, err, pagerecord.ErrNoPage)
	pages, err := s.Pages(t.Context())
	must(t, err)
	if len(pages) != 0 {
		t.Fatal("unexpected pages", pages)
	}
}

// checkCreate forces a full disk during creation. SQLite uses one transaction
// for the page and its rows. A process kill needs a separate recovery test.
func checkCreate(t *testing.T, f Fixture) {
	ctx := t.Context()
	initial := parts(strings.Repeat("a", 128<<10))
	create := func() error { return f.Create(ctx, page, now, initial, nil) }
	restore := f.Full()
	err := create()
	restore()
	if !f.IsFull(err) {
		t.Fatal("create did not return the capacity error", err)
	}
	absent(t, f)
	must(t, create())
	if err := f.Create(ctx, page, now, parts("replacement"), nil); err == nil {
		t.Fatal("duplicate create succeeded")
	}
	pages, err := f.Pages(ctx)
	must(t, err)
	if !slices.Equal(pages, []string{page}) || !reflect.DeepEqual(load(t, f, page).Parts, initial) {
		t.Fatal("original page was not preserved", pages)
	}
	must(t, f.Delete(ctx, page))
	must(t, f.Close())
	absent(t, f.Reopen())
}

func checkOwnership(t *testing.T, s, other pageowner.Store) {
	ctx := t.Context()
	for _, db := range []pageowner.Store{s, other} {
		must(t, db.Create(ctx, page, now, parts("One"), nil))
	}
	old := load(t, s, page)
	load(t, other, page)
	partsBefore, err := s.Reread(ctx, old)
	must(t, err)
	if !reflect.DeepEqual(partsBefore, old.Parts) {
		t.Fatal("current handle read different parts")
	}
	refuse := func(db pageowner.Store) {
		t.Helper()
		_, err := db.Reread(ctx, old)
		want(t, err, pagerecord.ErrNotOwner)
		_, err = db.Trash(ctx, old, now)
		want(t, err, pagerecord.ErrNotOwner)
		_, err = db.InTrash(ctx, old, []string{"a"})
		want(t, err, pagerecord.ErrNotOwner)
		_, err = db.Versions(ctx, old, "a", now)
		want(t, err, pagerecord.ErrNotOwner)
		_, err = db.AllVersions(ctx, old, now)
		want(t, err, pagerecord.ErrNotOwner)
		_, err = db.Recount(ctx, old)
		want(t, err, pagerecord.ErrNotOwner)
		want(t, db.Admit(ctx, old, "device", true), pagerecord.ErrNotOwner)
		want(t, db.Know(ctx, old, "tab", "device", "", now), pagerecord.ErrDenied)
		want(t, db.Save(ctx, old, []*pagerecord.Step{{Change: pagerecord.Change{Revision: 2, At: now}}}), pagerecord.ErrNotOwner)
	}
	refuse(other)
	load(t, s, page)
	refuse(s)
	// The first load after recreation can have the same owner number.
	must(t, s.Delete(ctx, page))
	must(t, s.Create(ctx, page, now, parts("New"), nil))
	current := load(t, s, page)
	refuse(s)
	got, err := s.Reread(ctx, current)
	must(t, err)
	if !reflect.DeepEqual(got, parts("New")) {
		t.Fatal("the new page changed")
	}
}

func checkBatch(t *testing.T, f Fixture) {
	ctx := t.Context()
	must(t, f.Create(ctx, page, now, parts("One"), nil))
	p := load(t, f, page)
	must(t, f.Admit(ctx, p, "laptop", true))
	must(t, f.Know(ctx, p, "tab", "laptop", "", now))
	step := func(n uint64, text string) *pagerecord.Step {
		return &pagerecord.Step{Change: pagerecord.Change{Revision: n + 1, At: now, Value: block(text)}, Writer: "tab", From: pagerecord.Writer{Device: "laptop", Number: n, Revision: n + 1, Hash: p.Hash(block(text))}, Parts: parts(text)}
	}
	first, last := step(1, "Two"), step(2, "Three")
	first.Versions = []pagerecord.Version{{ID: "block-0", Value: block("One")}}
	first.Trash = map[string]*pagerecord.Trashed{"gone": trash("gone", now+pagerecord.KeptFor, "Gone")}
	last.KeepFrom = 3
	restore := f.Full()
	err := f.Save(ctx, p, []*pagerecord.Step{first, step(2, strings.Repeat("x", 128<<10))})
	restore()
	if !f.IsFull(err) {
		t.Fatal("save did not return the capacity error", err)
	}
	bad := *last
	bad.From.Number++
	want(t, f.Save(ctx, p, []*pagerecord.Step{first, &bad}), pagerecord.ErrDenied)
	if p.Revision != 1 || p.Left.Blocks != 0 {
		t.Fatal("failed batch advanced its handle")
	}
	p = load(t, f, page)
	if p.Revision != 1 || p.Left.Blocks != 0 || len(p.Changes) != 0 || p.Writers["tab"].Number != 0 || !reflect.DeepEqual(p.Parts, parts("One")) {
		t.Fatal("partial save")
	}
	must(t, f.Save(ctx, p, []*pagerecord.Step{first, last}))
	if p.Revision != 3 || p.Left.Blocks != 1 {
		t.Fatal("successful batch did not advance its handle")
	}
	must(t, f.Close())
	s := f.Reopen()
	p = load(t, s, page)
	if p.Revision != 3 || !reflect.DeepEqual(p.Parts, last.Parts) || !reflect.DeepEqual(p.Changes, []pagerecord.Change{last.Change}) || !reflect.DeepEqual(p.Writers["tab"], last.From) || !bytes.Equal(p.Hash(block("Three")), last.From.Hash) {
		t.Fatal("stored changes or receipt differ after reopening")
	}
	found, err := s.InTrash(ctx, p, []string{"gone"})
	must(t, err)
	versions, err := s.AllVersions(ctx, p, now)
	must(t, err)
	if !found || len(versions) != 1 || versions[0].Revision != 2 || !bytes.Equal(versions[0].Value, block("One")) {
		t.Fatal("history after reopen", found, versions)
	}
	again := *last
	again.Change.Revision++
	want(t, s.Save(ctx, p, []*pagerecord.Step{&again}), pagerecord.ErrDenied)
	must(t, s.Expire(ctx, now+pagerecord.WriterKeptFor+1))
	writers, err := s.Recount(ctx, p)
	must(t, err)
	if len(writers) != 0 || p.Left.Blocks != 0 {
		t.Fatal("counts after expiry", writers, p.Left)
	}
	p = load(t, s, page)
	if p.Revision != 3 || len(p.Changes) != 0 || !reflect.DeepEqual(p.Parts, last.Parts) {
		t.Fatal("unexpected state after expiry")
	}
}

func checkUnnamedGuest(t *testing.T, f Fixture) {
	ctx := t.Context()
	must(t, f.Create(ctx, page, now, parts("One"), nil))
	p := load(t, f, page)
	guest, device := f.Invite(page)
	must(t, f.Know(ctx, p, "tab", device, guest, now))
	who := pagerecord.Who{Guest: "20000000-0000-4000-8000-000000000007"}
	removed := trash("block-0", now+pagerecord.KeptFor, "One")
	removed.Who = who
	store(t, f, p, now, pagerecord.Step{
		Writer: "tab", Guest: guest,
		From:  pagerecord.Writer{Device: device, Number: 1, Revision: 2, Hash: p.Hash(block("One"))},
		Parts: map[string][]byte{"block-0": nil},
		Trash: map[string]*pagerecord.Trashed{"block-0": removed},
	})
	must(t, f.Close())
	again := f.Reopen()
	rows, err := again.Trash(ctx, load(t, again, page), now)
	must(t, err)
	if got := rows["block-0"]; got == nil || got.Who != who {
		t.Fatalf("deleted block after reopening: %+v, want visitor %+v", got, who)
	}
}

func checkGuest(t *testing.T, f Fixture) {
	ctx := t.Context()
	must(t, f.Create(ctx, page, now, parts("One"), nil))
	p := load(t, f, page)
	guest, device := f.Invite(page)
	know := func(tab string) error { return f.Know(ctx, p, tab, device, guest, now) }
	must(t, know("first"))
	save := func(n uint64) error {
		return f.Save(ctx, p, []*pagerecord.Step{{Change: pagerecord.Change{Revision: n + 1, At: now}, Writer: "first", Guest: guest, From: pagerecord.Writer{Device: device, Number: n, Hash: []byte{1}}, Parts: parts(fmt.Sprint(n))}})
	}
	must(t, save(1))
	errs := f.End(guest, func() error { return know("second") }, func() error { return save(2) })
	if len(errs) != 2 {
		t.Fatal("missing write result")
	}
	for _, err := range errs {
		want(t, err, pagerecord.ErrDenied)
	}
	p = load(t, f, page)
	if p.Revision != 2 || len(p.Writers) != 1 || p.Writers["first"].Number != 1 || !reflect.DeepEqual(p.Parts, parts("1")) {
		t.Fatal("a refused writer changed the page")
	}
}
