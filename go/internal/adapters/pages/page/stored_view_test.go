package page

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (f *fixture) database(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	check(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// storedView is the page's sealed copy, or nil.
func storedView(t *testing.T, db *sql.DB, page string) (sealed []byte) {
	t.Helper()
	err := db.QueryRowContext(t.Context(), "SELECT sealed FROM page_views WHERE page=?", page).Scan(&sealed)
	if !errors.Is(err, sql.ErrNoRows) {
		check(t, err)
	}
	return sealed
}

func putView(t *testing.T, db *sql.DB, page string, sealed []byte) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), "INSERT OR REPLACE INTO page_views VALUES(?,?)", page, sealed)
	check(t, err)
}

func TestAReadAfterARestartNeedsNoChild(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	cold := func(when string) {
		t.Helper()
		f.restarted(t).read(t) // decodes and stores
		again := f.restarted(t)
		again.childless(t, func() { f.sameAsDecoded(t, again.read(t), when) })
	}
	cold("a new page")
	f.write(t, f.local, 20, "second", nil)
	f.write(t, f.other, 21, "second and third", nil)
	stale := storedView(t, db, id(1))
	f.sameAsDecoded(t, f.restarted(t).read(t), "with a copy of an older state")
	if bytes.Equal(storedView(t, db, id(1)), stale) {
		t.Fatal("the older copy was kept")
	}
	cold("two writers")
	_, err := f.AdvanceEpoch(t.Context(), f.read(t), id(22), rotatedAt)
	check(t, err)
	cold("a new epoch, which also proves its baseline")
	f.write(t, f.local, 23, "after the new epoch", nil)
	cold("an edit in the new epoch")
	// Neither another page nor an answer here changes what this content shows.
	copied := storedView(t, db, id(1))
	check(t, f.Create(t.Context(), id(5), f.local, Object{"html": "another page", "meta": Object{"title": "Other"}}))
	again := f.restarted(t)
	again.childless(t, func() { f.sameAsDecoded(t, again.read(t), "another page was created") })
	if !bytes.Equal(storedView(t, db, id(1)), copied) {
		t.Fatal("another page replaced the copy")
	}
	var rows int
	check(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM page_views").Scan(&rows))
	if rows != 1 {
		t.Fatalf("%d copies of one page", rows)
	}
}

// Anything but this page's copy, of this state, made by this program, is
// ignored, and the read stores a right one over it.
func TestOnlyThePagesOwnCurrentCopyIsUsed(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	check(t, f.Create(t.Context(), id(5), f.local, Object{"html": "another page", "meta": Object{"title": "Other"}}))
	_, err := f.Read(t.Context(), id(5))
	check(t, err)
	f.restarted(t).read(t)
	older := storedView(t, db, id(1))
	f.write(t, f.local, 20, "second", nil)
	f.restarted(t).read(t)
	right := storedView(t, db, id(1))
	another := func() []byte { return storedView(t, db, id(5)) }
	for name, change := range map[string]func([]byte) []byte{
		"first byte":   func(b []byte) []byte { b[0] ^= 1; return b },
		"last byte":    func(b []byte) []byte { b[len(b)-1] ^= 1; return b },
		"length":       func(b []byte) []byte { return b[:20] },
		"older state":  func([]byte) []byte { return older },
		"another page": func([]byte) []byte { return another() },
	} {
		putView(t, db, id(1), change(bytes.Clone(right)))
		again := f.restarted(t)
		if again.answersWithoutAChild(t) {
			t.Errorf("%s: the copy was used", name)
		}
		f.sameAsDecoded(t, again.read(t), name)
		after := f.restarted(t)
		after.childless(t, func() { f.sameAsDecoded(t, after.read(t), name+", replaced") })
	}
}

func (f *fixture) answersWithoutAChild(t *testing.T) (used bool) {
	t.Helper()
	f.childless(t, func() {
		_, err := f.Read(t.Context(), id(1))
		used = err == nil
	})
	return used
}

// A copy holds text its page may have dropped since, so whatever removes
// history, changes the key or deletes the page removes the copy with it.
func TestNoStoredCopyOutlivesWhatItWasMadeFrom(t *testing.T) {
	for name, act := range map[string]func(*testing.T, *board){
		"purge": func(t *testing.T, b *board) {
			if !b.clean(t, 2*week) {
				t.Fatal("nothing was purged")
			}
		},
		"compaction": func(t *testing.T, b *board) {
			_, err := b.Compact(t.Context(), b.read(t), b.local, b.local.ID)
			check(t, err)
		},
		"history discard": func(t *testing.T, b *board) {
			check(t, b.DiscardHistory(t.Context(), b.read(t), b.local, rotatedAt))
		},
		"epoch change": func(t *testing.T, b *board) {
			_, err := b.AdvanceEpoch(t.Context(), b.read(t), b.next(), rotatedAt)
			check(t, err)
		},
		"page deletion": func(t *testing.T, b *board) {
			_, err := b.Transition(t.Context(), b.read(t), b.next(), "page.delete", nil, &colabstore.DeleteActor{Kind: "device", ID: &b.local.ID})
			check(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBoard(t)
			for i := range 8 {
				b.edit(t, 1, insert(100+i, "a paragraph that will be deleted"))
			}
			b.edit(t, 1, remove(100), remove(101))
			db := b.database(t)
			_, err := b.restarted(t).Read(t.Context(), b.page)
			check(t, err)
			_, err = b.restarted(t).Read(t.Context(), id(1))
			check(t, err)
			made := storedView(t, db, b.page)
			if made == nil {
				t.Fatal("no copy to remove")
			}
			b.read(t) // the action itself starts from memory and stores nothing
			act(t, b)
			if left := storedView(t, db, b.page); bytes.Equal(left, made) {
				t.Error("the copy outlived it")
			}
			if storedView(t, db, id(1)) == nil {
				t.Error("it removed another page's copy")
			}
		})
	}
}

// The operations above drop updates and checkpoints together. Either alone
// takes the copy too.
func TestDroppingAnyPartOfTheHistoryRemovesTheCopy(t *testing.T) {
	b := newBoard(t)
	db := b.database(t)
	b.edit(t, 1, insert(100, "one"))
	_, err := b.Compact(t.Context(), b.read(t), b.local, b.local.ID)
	check(t, err)
	b.edit(t, 1, insert(101, "two"))
	for _, table := range []string{"receipts", "checkpoints"} {
		putView(t, db, b.page, []byte("copy"))
		putView(t, db, id(1), []byte("copy"))
		result, err := db.ExecContext(t.Context(), "UPDATE "+table+" SET payload=NULL WHERE page=? AND payload IS NOT NULL", b.page)
		check(t, err)
		if n, _ := result.RowsAffected(); n == 0 || storedView(t, db, b.page) != nil || storedView(t, db, id(1)) == nil {
			t.Errorf("%s: %d dropped", table, n)
		}
	}
}

// A view made while the page moved on may show text that is already purged.
func TestACopyOfAPageThatMovedOnIsNotStored(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	before := f.read(t)
	_, err := db.ExecContext(t.Context(), "DELETE FROM page_views")
	check(t, err)
	f.write(t, f.local, 20, "second", nil)
	_, err = db.ExecContext(t.Context(), "DELETE FROM page_views")
	check(t, err)
	check(t, f.Store.RecordPageView(t.Context(), f.Key, before.snapshot, "name", []byte("old")))
	if storedView(t, db, id(1)) != nil {
		t.Fatal("stored a copy of a past state")
	}
	check(t, f.Store.RecordPageView(t.Context(), f.Key, f.read(t).snapshot, "name", []byte("now")))
	if storedView(t, db, id(1)) == nil {
		t.Fatal("the current state was not stored")
	}
}

func TestAReadOnlyOwnerReadsWithAndWithoutACopy(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	store, err := colabstore.Read(t.Context(), f.root)
	check(t, err)
	defer store.Close()
	reader := func() *fixture {
		r := f.restarted(t)
		r.Store = store
		return r
	}
	f.sameAsDecoded(t, reader().read(t), "without a copy")
	if storedView(t, db, id(1)) != nil {
		t.Fatal("a read-only owner stored a copy")
	}
	f.restarted(t).read(t)
	r := reader()
	r.childless(t, func() { f.sameAsDecoded(t, r.read(t), "with a copy") })
}

// The owner signs a baseline's text, title and state together. One whose state
// does not show that text and title is refused, whoever signed it.
func TestABaselineShowsTheTextAndTitleItNames(t *testing.T) {
	f := setup(t)
	_, err := f.AdvanceEpoch(t.Context(), f.read(t), id(12), rotatedAt)
	check(t, err)
	seed := [32]byte{77}
	fold := func(change func(source, title *string)) error {
		p, err := f.Store.Snapshot(t.Context(), f.Key, id(1))
		check(t, err)
		base, err := baseline(p)
		check(t, err)
		desc, err := colabmodel.DecodeBaseline(p.Descriptor)
		check(t, err)
		source, title := base.source, base.title
		change(&source, &title)
		digest, commitment := sha256.Sum256([]byte(source)), colabdecoder.Commitment([]byte(source), base.update)
		body, err := json.Marshal(baselineBody{source, binary(base.update)})
		check(t, err)
		a := p.Authority
		sealed, err := colabmodel.SealObject(colabmodel.ObjectContext{Space: a.Space, Page: a.Page, Epoch: number(a.Policy.Epoch), Kind: "html", Namespace: "content", AuthorDevice: a.Head.OwnerMember.ID, MembershipRevision: desc.MembershipRevision, StreamSeq: "0"}, p.Secret, seed, body)
		check(t, err)
		hash, err := sealed.Hash()
		check(t, err)
		desc.SourceDigest, desc.BaselineCommitment, desc.ObjectEnvelopeHash, desc.Title = binary(digest[:]), binary(commitment[:]), binary(hash[:]), &title
		p.Descriptor, err = json.Marshal(desc)
		check(t, err)
		p.Baseline, a.Policy.Baseline, a.Head.OwnerMember.SigningKey = sealed.Bytes(), &desc, colabmodel.SigningPublicKey(seed)
		_, err = f.foldSnapshot(t.Context(), p)
		return err
	}
	check(t, fold(func(*string, *string) {}))
	if err := fold(func(source, _ *string) { *source += "!" }); !errors.Is(err, ErrInvalid) {
		t.Error("other text was admitted", err)
	}
	if err := fold(func(_, title *string) { *title += "!" }); !errors.Is(err, ErrInvalid) {
		t.Error("another title was admitted", err)
	}
}

// Another build of the program may decode the same bytes differently.
// Two releases can have the same size, and a restored file its old time.
func TestACopyMadeByAnotherProgramIsNotUsed(t *testing.T) {
	f := setup(t)
	exe, err := os.Executable()
	check(t, err)
	dir := t.TempDir()
	program := func(name, build string) string {
		path := filepath.Join(dir, name)
		check(t, os.WriteFile(path, []byte("#!/bin/sh\nexec '"+exe+"' \"$@\" # "+build+"\n"), 0o700))
		check(t, os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)))
		return path
	}
	started := func(path string) *fixture {
		other := f.restarted(t)
		other.Decoder, err = colabdecoder.NewOwner(path)
		check(t, err)
		return other
	}
	one, two := program("one", "681"), program("two", "682")
	started(one).read(t)
	if !started(one).answersWithoutAChild(t) {
		t.Fatal("the same program did not use its copy")
	}
	if !started(program("moved", "681")).answersWithoutAChild(t) {
		t.Error("the same program at another place did not use its copy")
	}
	other := started(two)
	if other.answersWithoutAChild(t) {
		t.Error("another program's copy was used")
	}
	f.sameAsDecoded(t, other.read(t), "another program")
}

// After an answer the stored content still serves, and only the answer's own
// stream is decoded. The next start needs nothing.
func TestAnAnswerKeepsTheStoredContent(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	f.restarted(t).read(t)
	before := storedView(t, db, id(1))
	raw, err := os.ReadFile(vectors + "discussion-v1.json")
	check(t, err)
	var v struct{ Thread Object }
	check(t, json.Unmarshal(raw, &v))
	v.Thread["spaceId"] = f.Key.SpaceID()
	job, err := f.PrepareOwn(t.Context(), f.read(t), f.other, id(6), []Record{{"threads", id(3) + ":1", v.Thread}})
	check(t, err)
	f.commit(t, job, colabstore.New)
	f.sameAsDecoded(t, f.restarted(t).read(t), "after an answer")
	if bytes.Equal(storedView(t, db, id(1)), before) {
		t.Fatal("the copy still lacks the answer")
	}
	again := f.restarted(t)
	again.childless(t, func() { f.sameAsDecoded(t, again.read(t), "the next start") })
}

// A space whose serve has not added the table yet is read as before.
func TestASpaceWithoutTheCopyTableIsDecoded(t *testing.T) {
	f := setup(t)
	want := f.read(t).Content
	_, err := f.database(t).ExecContext(t.Context(), "DROP TABLE page_views")
	check(t, err)
	if got := f.restarted(t).read(t).Content; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
}
