package page

import (
	"context"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// undecodable replaces the decoder with one that cannot run, so every read
// that still succeeds used a retained fold.
func (f *fixture) undecodable(t *testing.T, run func()) {
	t.Helper()
	working := f.Decoder
	broken, err := colabdecoder.NewOwner(filepath.Join(t.TempDir(), "missing"))
	check(t, err)
	f.Decoder = broken
	defer func() { f.Decoder = working }()
	run()
}

func (f *fixture) mustFold(t *testing.T, why string) {
	t.Helper()
	f.undecodable(t, func() {
		if _, err := f.Read(t.Context(), id(1)); err == nil {
			t.Fatal(why)
		}
		if v, err := f.Folded(t.Context(), id(1)); v != nil || err != nil {
			t.Fatal(why, err)
		}
	})
	f.read(t)
}

func TestAnUnchangedPageIsFoldedOnceAndEveryChangeFoldsItAgain(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	first := f.read(t)
	f.undecodable(t, func() {
		again := f.read(t)
		if !reflect.DeepEqual(again.Content, first.Content) || again.Revision != first.Revision || again.snapshot == first.snapshot || len(again.snapshot.Streams) == 0 {
			t.Fatal("the retained fold is not the page's current view")
		}
		// A caller's view is its own.
		object(again.Content["meta"])["title"] = "Changed by a caller"
		again.Content["html"] = "Changed by a caller"
		again.Own["x"] = Object{}
		var readers sync.WaitGroup
		for range 4 {
			readers.Go(func() {
				v, err := f.Folded(ctx, id(1))
				if err != nil || v == nil || !reflect.DeepEqual(v.Content, first.Content) || !reflect.DeepEqual(v.Own, first.Own) {
					t.Error("a caller changed the retained fold", err)
				}
			})
		}
		readers.Wait()
	})

	// A retained fold writes as a fresh one does.
	f.write(t, f.local, 8, "second", nil)
	f.mustFold(t, "a write kept the old fold")
	f.write(t, f.local, 9, "third", nil)
	f.read(t)
	if _, err := f.Compact(ctx, f.read(t), f.local, f.local.ID); err != nil {
		t.Fatal(err)
	}
	f.mustFold(t, "a compaction kept the old fold")
	_, err := f.AdvanceEpoch(ctx, f.read(t), id(12), rotatedAt)
	check(t, err)
	f.mustFold(t, "a new epoch kept the old fold")
	_, err = f.RevokeRemote(ctx, f.other.ID, 2, rotatedAt)
	check(t, err)
	f.mustFold(t, "a revocation kept the old fold")
	if f.read(t).Content["html"] != "third" {
		t.Fatal("wrong content")
	}
	_, err = f.Transition(ctx, f.read(t), id(13), "page.delete", nil, &colabstore.DeleteActor{Kind: "device", ID: &f.local.ID})
	check(t, err)
	for _, read := range []func(context.Context, string) (*View, error){f.Read, f.Folded} {
		if v, err := read(ctx, id(1)); v != nil || err == nil {
			t.Fatal("a deleted page was read")
		}
	}
	if len(f.views.held) != 0 {
		t.Fatal("a deleted page is still retained")
	}
}

func TestRetainedFoldsStayWithinTheirBounds(t *testing.T) {
	f := setup(t)
	v := f.read(t)
	as := func(page, size int) *View {
		out, snap, authority := *v, *v.snapshot, *v.snapshot.Authority
		authority.Page, snap.Authority, out.snapshot = id(page), &authority, &snap
		out.batch.Baseline = make([]byte, size)
		return &out
	}
	pages := func() (ids []string) {
		for _, r := range f.views.held {
			ids = append(ids, r.page)
		}
		return ids
	}
	for n := range retainedPages {
		f.views.retain(as(10+n, 0))
	}
	if f.views.at(as(10, 0).snapshot) == nil || f.views.at(as(11, 0).snapshot) == nil {
		t.Fatal("a page within the bound was not retained")
	}
	f.views.retain(as(30, 0))
	if got := pages(); len(got) != retainedPages || got[0] != id(13) || got[len(got)-1] != id(30) {
		t.Fatal("the least recently used page was not the one released", got)
	}
	f.views.retain(as(31, retainedBytes/2))
	f.views.retain(as(32, retainedBytes/2))
	if got := pages(); len(got) != 1 || got[0] != id(32) {
		t.Fatal("the byte bound was not kept", got)
	}
	f.views.retain(as(32, retainedBytes))
	if len(f.views.held) != 0 {
		t.Fatal("a page past the bound was retained, or its old fold was")
	}
}
