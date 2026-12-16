package page

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestDiscardHistoryKeepsTheCurrentPageAndFreesItsHistory(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	// Content another writer wrote cannot be rebuilt away.
	if err := f.DiscardHistory(ctx, f.read(t), f.local, 1); err == nil {
		t.Fatal("discarded another writer's content")
	}
	page := id(5)
	check(t, f.Create(ctx, page, f.local, Object{"html": "first", "meta": Object{"title": "Mine"}}))
	read := func() *View {
		v, err := f.Read(ctx, page)
		check(t, err)
		return v
	}
	for i := range 6 {
		job, err := f.PrepareContent(ctx, read(), f.local, id(100+i), colabdecoder.ContentEdit{Source: strings.Repeat(string(rune('a'+i)), 40_000)})
		check(t, err)
		f.commit(t, job, colabstore.New)
	}
	before := read()
	used, err := before.Usage(f.local.ID)
	check(t, err)
	candidate, err := f.Decoder.RebuildContent(before.streams[f.local.ID][colabstore.Content], nil)
	check(t, err)
	check(t, f.DiscardHistory(ctx, before, f.local, 1_700_000_000_000))
	after := read()
	if parts := after.streams[f.local.ID][colabstore.Content]; len(parts) != 1 || !bytes.Equal(parts[0], candidate.Merged) {
		t.Fatal("stored checkpoint differs from the clock-preserving candidate")
	}
	if after.Content["html"] != before.Content["html"] || !equalMeta(after, before) {
		t.Fatal("content changed")
	}
	freed, err := after.Usage(f.local.ID)
	check(t, err)
	if freed.Updates != 0 || freed.StateBytes >= used.StateBytes {
		t.Fatalf("history kept: before %+v after %+v", used, freed)
	}
	c, err := f.Store.Catalog(ctx, f.Key)
	check(t, err)
	for _, p := range c.Pages {
		if p.ID == page && (p.Reclaimed == nil || *p.Reclaimed != 1_700_000_000_000) {
			t.Fatal("no audit", p.Reclaimed)
		}
	}
	// The next edit lands on the rebuilt checkpoint.
	job, err := f.PrepareContent(ctx, after, f.local, id(120), colabdecoder.ContentEdit{Source: "after"})
	check(t, err)
	f.commit(t, job, colabstore.New)
	if read().Content["html"] != "after" {
		t.Fatal("edit after discard")
	}
	// A stale view is refused.
	if err := f.DiscardHistory(ctx, after, f.local, 1); err == nil {
		t.Fatal("discarded from a stale view")
	}
}

func equalMeta(a, b *View) bool {
	return object(a.Content["meta"])["title"] == object(b.Content["meta"])["title"]
}

func TestDiscardHistoryKeepsAPageOfBlocks(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	page := id(6)
	check(t, f.Create(ctx, page, f.local, Object{"html": "", "meta": Object{"title": "Blocks", "pageType": "blocks"}, "blocks": Object{}}))
	read := func() *View {
		v, err := f.Read(ctx, page)
		check(t, err)
		return v
	}
	for i := range 4 {
		edit := colabdecoder.ContentEdit{Structured: Object{"kind": "blocks", "action": "block.batch", "attribution": Object{"writerId": f.local.ID, "timeMs": json.Number("1700000000000")}, "body": Object{"ops": []any{
			Object{"op": "insert", "id": id(200 + i), "type": "paragraph", "text": strings.Repeat("x", 9000+i)},
		}}}}
		job, err := f.PrepareContent(ctx, read(), f.local, id(150+i), edit)
		check(t, err)
		f.commit(t, job, colabstore.New)
	}
	before := read()
	check(t, f.DiscardHistory(ctx, before, f.local, 1))
	after := read()
	if len(object(after.Content["blocks"])) != 4 || after.Revision == before.Revision {
		t.Fatal("blocks changed or revision kept", len(object(after.Content["blocks"])))
	}
}

func TestCombineOwnTailWaitsForItsTriggerAndKeepsThePage(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	page := id(7)
	check(t, f.Create(ctx, page, f.local, Object{"html": "start", "meta": Object{"title": "Tail"}}))
	read := func() *View {
		v, err := f.Read(ctx, page)
		check(t, err)
		return v
	}
	edit := func(i int) {
		job, err := f.PrepareContent(ctx, read(), f.local, id(400+i), colabdecoder.ContentEdit{Source: strings.Repeat(string(rune('p'+i)), 600_000)})
		check(t, err)
		f.commit(t, job, colabstore.New)
	}
	edit(0)
	if combined, err := f.CombineOwnTail(ctx, read(), f.local); err != nil || combined {
		t.Fatal("combined below the trigger", combined, err)
	}
	edit(1)
	before := read()
	combined, err := f.CombineOwnTail(ctx, before, f.local)
	if err != nil || !combined {
		t.Fatal("past 1 MiB not combined", err)
	}
	after := read()
	used, err := after.Usage(f.local.ID)
	check(t, err)
	if after.Content["html"] != before.Content["html"] || used.Updates != 0 {
		t.Fatal("combine changed the page or kept the tail", used)
	}
}
