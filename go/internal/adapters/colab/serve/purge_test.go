package serve

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// An open tab gets the removal as an ordinary change before the checkpoints
// that replace it. A device that stopped before the purge starts over from
// the checkpoint instead of keeping the purged block.
func TestPurgeReachesOpenTabsAndResyncsAnOldDevice(t *testing.T) {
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
	f.register(t, 2)
	tab := f.dial(t, 2)
	old := f.hello(t, tab, 2)

	var report struct{ PurgedBlocks int }
	must(t, json.Unmarshal(f.request(t, "POST", local+"page-compact", wire(t, object{"version": 1, "page": id(1)}), nil, 200), &report))
	if report.PurgedBlocks != 1 {
		t.Fatal("purged", report.PurgedBlocks)
	}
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
}
