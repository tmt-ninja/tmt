package page

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	// A second discard would free nothing: it is refused and stores nothing.
	if err := f.DiscardHistory(ctx, after, f.local, 1); !errors.Is(err, ErrNoHistory) || read().Revision != after.Revision {
		t.Fatal("discarded an already current page", err)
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

func TestCombiningWaitsForItsTriggerAndKeepsThePage(t *testing.T) {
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
	if due := read().DueTails(f.local); len(due) > 0 {
		t.Fatal("due below the trigger", due)
	}
	edit(1)
	before := read()
	combined := 0
	_, err := f.CombineTails(ctx, before, f.local, before.DueTails(f.local), func(string, int, *View) { combined++ })
	if err != nil || combined != 1 {
		t.Fatal("past 1 MiB not combined", combined, err)
	}
	after := read()
	used, err := after.Usage(f.local.ID)
	check(t, err)
	if after.Content["html"] != before.Content["html"] || used.Updates != 0 {
		t.Fatal("combine changed the page or kept the tail", used)
	}
}

// A small edit to a large page writes what changed, so the recent tail and
// every checkpoint after it stay near the page's size (nightly stress, #5891).
func TestSmallEditsOfALargePageWriteOnlyTheChange(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	page := id(8)
	var lines strings.Builder
	for i := 0; lines.Len() < 600_000; i++ {
		lines.WriteString("<p id=\"p" + strings.Repeat("x", i%7) + "\">lorem ipsum dolor sit amet</p>\n")
	}
	source := lines.String()
	check(t, f.Create(ctx, page, f.local, Object{"html": source, "meta": Object{"title": "Large"}}))
	read := func() *View {
		v, err := f.Read(ctx, page)
		check(t, err)
		return v
	}
	usage := func() Usage {
		u, err := read().Usage(f.local.ID)
		check(t, err)
		return u
	}
	edit := func(i int, next string) {
		job, err := f.PrepareContent(ctx, read(), f.local, id(500+i), colabdecoder.ContentEdit{Source: next})
		check(t, err)
		f.commit(t, job, colabstore.New)
		if read().Content["html"] != next {
			t.Fatal("edit", i, "did not read back")
		}
	}
	created := usage()
	// One change near the end, then two far-apart regions in one edit.
	source = source[:len(source)-4] + "<i>1</i>" + source[len(source)-4:]
	edit(0, source)
	source = "<h1>top</h1>" + source[:300_000] + "<b>mid</b>" + source[300_000:]
	edit(1, source)
	if grown := usage().TailBytes - created.TailBytes; grown > 4096 {
		t.Fatalf("two small edits added %d bytes to the tail", grown)
	}
	// Combining writes an empty own checkpoint beside the content one. A
	// later combine merges the content checkpoint and the new update only.
	if _, err := f.Compact(ctx, read(), f.local, f.local.ID); err != nil {
		t.Fatal(err)
	}
	edit(2, source+"<p>end</p>\n")
	report, err := f.CompactPage(ctx, read(), f.local, nil)
	if err != nil || report["mergedObjects"] != 2 || report["compacted"] != true {
		t.Fatalf("compaction report %v, %v", report, err)
	}
	if u := usage(); u.Updates != 0 || u.StateBytes > created.StateBytes+8192 {
		t.Fatalf("after compaction %+v, created %+v", u, created)
	}
}

func TestAPageIsTheSameWithoutTheBlocksDeletedLongAgo(t *testing.T) {
	page := func(blocks Object) Object { return Object{"html": "", "blocks": blocks} }
	text, gone := Object{"text": "a"}, Object{"text": "b", "deleted": Object{}}
	before := page(Object{"1": text, "2": gone})
	for name, c := range map[string]struct {
		after Object
		same  bool
	}{
		"combined":            {page(Object{"1": text, "2": gone}), true},
		"purged":              {page(Object{"1": text}), true},
		"a shown block gone":  {page(Object{"2": gone}), false},
		"a block added":       {page(Object{"1": text, "3": text}), false},
		"a block edited also": {page(Object{"1": gone}), false},
	} {
		if sameButPurged(before, c.after) != c.same {
			t.Error(name)
		}
	}
	if len(before["blocks"].(Object)) != 2 {
		t.Error("changed the page it compared")
	}
}

// When the changes cannot be combined, a write is refused with what to do.
func TestAFullPageThatCannotBeCombinedNamesTheCommand(t *testing.T) {
	f := setup(t)
	f.Room = func(context.Context, string) error { return colabstore.ErrCapacity }
	half := strings.Repeat("a", 2<<20)
	f.write(t, f.local, 60, half, nil)
	before := f.read(t)
	_, err := f.PrepareContent(t.Context(), before, f.local, id(61), colabdecoder.ContentEdit{Source: strings.Repeat("z", len(half))})
	if !errors.Is(err, colabstore.ErrCapacity) || !strings.Contains(err.Error(), "4 MiB") || !strings.Contains(err.Error(), "tmt colab page compact "+id(1)) || !strings.Contains(err.Error(), "tmt colab export "+id(1)) {
		t.Fatal(err)
	}
	if f.read(t).Revision != before.Revision {
		t.Fatal("a refused write changed the page")
	}
}
