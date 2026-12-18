package page

import (
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// childless gives every decoder child a deadline it cannot meet, so a read
// that still succeeds started none.
func (f *fixture) childless(t *testing.T, run func()) {
	t.Helper()
	check(t, f.Decoder.SetDeadline(time.Nanosecond))
	defer func() { check(t, f.Decoder.SetDeadline(colabdecoder.Deadline)) }()
	run()
}

// restarted is this owner with a decoder that remembers nothing.
func (f *fixture) restarted(t *testing.T) *fixture {
	t.Helper()
	exe, err := os.Executable()
	check(t, err)
	fresh, err := colabdecoder.NewOwner(exe)
	check(t, err)
	return &fixture{&Owner{Store: f.Store, Key: f.Key, Decoder: fresh}, f.root, f.local, f.other}
}

// decoded reads the page from its history alone, with neither the remembered
// projections nor the stored copy.
func (f *fixture) decoded(t *testing.T) *View {
	t.Helper()
	p, err := f.Store.Snapshot(t.Context(), f.Key, id(1))
	check(t, err)
	v, err := f.restarted(t).foldSnapshot(t.Context(), p)
	check(t, err)
	return v
}

func (f *fixture) sameAsDecoded(t *testing.T, got *View, when string) {
	t.Helper()
	want := f.decoded(t)
	if got.Revision != want.Revision || !reflect.DeepEqual(got.Content, want.Content) || !reflect.DeepEqual(got.Own, want.Own) {
		t.Fatalf("%s: the remembered page differs from a fresh decode", when)
	}
}

func TestAReadAfterThisOwnersEditNeedsNoChildAndEqualsAFreshDecode(t *testing.T) {
	f := setup(t)
	rng := rand.New(rand.NewPCG(8101, 1))
	text := "first"
	for i := range 12 {
		at := rng.IntN(len(text) + 1)
		text = text[:at] + strings.Repeat(string(rune('a'+i)), 1+rng.IntN(40)) + text[at:]
		f.write(t, f.local, 20+i, text, nil)
		f.childless(t, func() {
			if f.read(t).Content["html"] != text {
				t.Fatal("wrong text")
			}
		})
	}
	f.sameAsDecoded(t, f.read(t), "after edits")
	if _, err := f.Compact(t.Context(), f.read(t), f.local, f.local.ID); err != nil {
		t.Fatal(err)
	}
	f.sameAsDecoded(t, f.read(t), "after compaction")
	f.write(t, f.other, 60, text+" foreign", nil)
	f.sameAsDecoded(t, f.read(t), "after another writer")
}

func TestARememberedPageIsTheCallersOwnCopy(t *testing.T) {
	f := setup(t)
	first := f.read(t)
	f.childless(t, func() {
		again := f.read(t)
		object(again.Content["meta"])["title"] = "Changed by a caller"
		again.Content["html"] = "Changed by a caller"
		for _, own := range again.Own {
			own["threads"] = nil
		}
		var readers sync.WaitGroup
		for range 4 {
			readers.Go(func() {
				v, err := f.Read(t.Context(), id(1))
				if err != nil || !reflect.DeepEqual(v.Content, first.Content) || !reflect.DeepEqual(v.Own, first.Own) {
					t.Error("a caller changed the remembered page", err)
				}
			})
		}
		readers.Wait()
	})
}

// What was decoded says nothing about who may read it now.
func TestARememberedPageNeverStandsInForItsCurrentAuthority(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	before := f.read(t)
	_, err := f.RevokeRemote(ctx, f.other.ID, 2, rotatedAt)
	check(t, err)
	if after := f.read(t); after.Revision == before.Revision || !after.snapshot.Revoked[f.other.ID] {
		t.Fatal("a revocation was not read")
	}
	_, err = f.AdvanceEpoch(ctx, f.read(t), id(12), rotatedAt)
	check(t, err)
	if after := f.read(t); after.snapshot.Secret == before.snapshot.Secret {
		t.Fatal("the old epoch was read")
	}
	_, err = f.Transition(ctx, f.read(t), id(13), "page.delete", nil, &colabstore.DeleteActor{Kind: "device", ID: &f.local.ID})
	check(t, err)
	if v, err := f.Read(ctx, id(1)); v != nil || err == nil {
		t.Fatal("a deleted page was read")
	}
}
