package serve

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func sharedBoardWithDeletion(t *testing.T) (*fixture, linkReader) {
	t.Helper()
	f := start(t)
	text := func(s string) object { return object{"s": s, "marks": []any{}} }
	must(t, f.owner.CreateIn(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Board", "pageType": "blocks"}, "blocks": object{
		id(50): object{"type": "paragraph", "parent": "root", "pos": "a1", "props": object{}, "text": text("kept")},
		id(51): object{"type": "paragraph", "parent": "root", "pos": "a2", "props": object{}, "text": text("gone")},
	}}, ""))
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	p, err := f.owner.PrepareContent(t.Context(), v, f.local, id(60), colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "delete", "id": id(51)}}}, "attribution": object{"writerId": f.local.ID, "timeMs": json.Number("5")}}})
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), p)
	must(t, err)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	return f, f.addLink(t, id(80), [32]byte{80})
}

func compactSharedBoard(t *testing.T, f *fixture) {
	t.Helper()
	var report struct{ PurgedBlocks int }
	must(t, json.Unmarshal(f.request(t, "POST", local+"page-compact", wire(t, object{"version": 1, "page": id(1)}), nil, 200), &report))
	if report.PurgedBlocks != 1 {
		t.Fatal("purged", report.PurgedBlocks)
	}
}

// An open tab gets the removal as an ordinary change before the checkpoints
// that replace it. A device that stopped before the purge starts over from
// the checkpoint instead of keeping the purged block.
func TestPurgeReachesOpenTabsAndResyncsAnOldDevice(t *testing.T) {
	f, reader := sharedBoardWithDeletion(t)
	f.register(t, 2)
	tab := f.dial(t, 2)
	old := f.hello(t, tab, 2)

	compactSharedBoard(t, f)
	update := receive(t, tab, "broadcast")
	for range 2 {
		if got := receive(t, tab, "checkpoint"); got["streamId"] != f.local.ID {
			t.Fatal(got)
		}
	}
	if update["streamId"] != f.local.ID {
		t.Fatal(update)
	}
	after, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if blocks := after.Content["blocks"].(page.Object); len(blocks) != 1 || blocks[id(50)] == nil {
		t.Fatal(blocks)
	}

	last := old[len(old)-1]
	f.register(t, 4)
	late := f.dial(t, 4)
	f.send(t, late, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{object{"streamId": f.local.ID, "namespace": string(colabstore.Content), "seq": last["seq"], "envelopeHash": last["envelopeHash"]}}})
	if got := receive(t, late, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal(got)
	}
	fresh := f.dial(t, 4)
	if tail := f.hello(t, fresh, 4); len(tail) != 0 {
		t.Fatal("a fresh device still receives the purged updates", len(tail))
	}

	// The original link still opens and delivers the collected signed pair.
	granted := f.session(t, reader, 200)
	link := f.dialReader(t, granted["token"].(string))
	f.send(t, link, "hello", object{"device": granted["principal"], "membershipRevision": "0", "cursors": []any{}})
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	checkpoints := snap.Streams[f.local.ID].Checkpoints
	if len(checkpoints) != 2 {
		t.Fatal("missing checkpoint pair")
	}
	for range 15 {
		out := receive(t, link, "catchup")
		for _, raw := range out["streams"].([]any) {
			stream := raw.(object)
			ns := colabstore.Namespace(stream["namespace"].(string))
			cp, ok := checkpoints[ns]
			if !ok || stream["streamId"] != f.local.ID || len(stream["tail"].([]any)) != 0 || stream["checkpoint"].(object)["envelopeHash"] != encode(cp.Hash[:]) {
				t.Fatal("link did not receive the current checkpoint", ns)
			}
			delete(checkpoints, ns)
		}
		f.send(t, link, "ack", object{"cursors": []any{}})
		if out["more"] == false {
			if len(checkpoints) != 0 {
				t.Fatal("missing link checkpoint")
			}
			return
		}
	}
	t.Fatal("incomplete link catch-up")
}

// Edits made only in the browser never compact as they land (#8101). The
// serve cleans such a page once it has been idle, and leaves one in use alone.
func TestAnIdlePageEditedInTheBrowserIsCleaned(t *testing.T) {
	f := start(t)
	must(t, f.owner.CreateIn(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Board", "pageType": "blocks"}, "blocks": object{}}, ""))
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	f.register(t, 2)
	tab := f.dial(t, 2)
	f.hello(t, tab, 2)
	edit := func(ops ...any) {
		t.Helper()
		f.send(t, tab, "blocks", object{"operationId": newTestID(t), "ops": ops})
		if got := receive(t, tab, "blocksresult"); got["state"] != "committed" {
			t.Fatal(got)
		}
		receive(t, tab, "broadcast")
		f.send(t, tab, "ack", object{"cursors": []any{}})
	}
	edit(object{"op": "insert", "id": id(50), "type": "paragraph", "text": "kept"}, object{"op": "insert", "id": id(51), "type": "paragraph", "text": "gone"})
	edit(object{"op": "delete", "id": id(51)})

	pages := map[string]idlePage{}
	now := time.Now()
	pass := func(at time.Time) string { t.Helper(); return f.idlePass(t.Context(), pages, at) }
	blocks := func() page.Object {
		t.Helper()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v.Content["blocks"].(page.Object)
	}
	if pass(now) != "" || pass(now.Add(idleAfter-time.Second)) != "" {
		t.Fatal("read a page still in use")
	}
	edit(object{"op": "insert", "id": id(52), "type": "paragraph", "text": "more"})
	if pass(now.Add(idleAfter)) != "" {
		t.Fatal("a write did not restart the wait")
	}
	if pass(now.Add(2*idleAfter)) != id(1) || len(blocks()) != 3 {
		t.Fatal("a block still in its retention must stay")
	}
	if pass(now.Add(3*idleAfter)) != "" {
		t.Fatal("read an unchanged page again")
	}
	// With no further write, the page is due when its block is.
	later := now.Add(8 * 24 * time.Hour)
	if pass(later) != id(1) {
		t.Fatal("the due page was not cleaned")
	}
	if left := blocks(); len(left) != 2 || left[id(51)] != nil {
		t.Fatal("still stores the deleted block", left)
	}
	receive(t, tab, "broadcast")
	receive(t, tab, "checkpoint")
	receive(t, tab, "checkpoint")
	usage, err := f.owner.Store.Usage(t.Context(), f.owner.Key, id(1))
	must(t, err)
	if usage.Cleaned == nil || *usage.Cleaned != later.UnixMilli() {
		t.Fatal("no record of the automatic cleanup", usage.Cleaned)
	}
	// Its own write is not a reason to clean again.
	for i := range 4 {
		pass(later.Add(time.Duration(i+1) * idleAfter))
	}
	again, err := f.owner.Store.Usage(t.Context(), f.owner.Key, id(1))
	must(t, err)
	if *again.Cleaned != later.UnixMilli() {
		t.Fatal("cleaned an already clean page")
	}
	edit(object{"op": "text", "id": id(50), "set": "still editable", "base": "kept"})
}
