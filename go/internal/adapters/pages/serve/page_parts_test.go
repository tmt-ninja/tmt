package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const pastedLine = "Some ordinary words of a pasted document, with a comma. "

// pastedBlocks are the operations of one paste of kb thousand characters.
func pastedBlocks(kb, blocks int) (ops []any) {
	for n := range blocks {
		ops = append(ops, object{"op": "insert", "id": id(6000 + n), "type": "paragraph", "text": strings.Repeat(pastedLine, kb*1000/blocks/len(pastedLine))})
	}
	return ops
}

func blockEdit(ops []any) colabschema.PageOp {
	return colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}
}

// partsOf cuts a change as a tab does.
func partsOf(t *testing.T, c colabschema.PageChange) (parts []object) {
	raw := wire(t, c)
	count := (len(raw) + chunkSize - 1) / chunkSize
	for i := range count {
		parts = append(parts, object{"index": i, "count": count, "bytes": encode(raw[i*chunkSize : min(len(raw), (i+1)*chunkSize)])})
	}
	return parts
}

// browserTab takes frames as large as a browser does.
func (f *fixture) browserTab(t *testing.T) *openTab {
	t.Helper()
	c := f.dial(t, 4)
	c.SetReadLimit(frameLimit)
	return f.openTab(t, c, id(4))
}

// blocksRead counts a page's pasted blocks as a command beside the serve reads
// them, and their text.
func (f *fixture) blocksRead(t *testing.T) (blocks, text int) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	must(t, ReadLocal(WithDecodeTime(t.Context(), batchWait), f.root, exe, func(o *page.Owner) error {
		v, err := o.Read(t.Context(), id(1))
		if err != nil {
			return err
		}
		for name, block := range v.Content["blocks"].(object) {
			if name != id(typedBlock) {
				blocks, text = blocks+1, text+len(block.(object)["text"].(object)["s"].(string))
			}
		}
		return nil
	}))
	return blocks, text
}

func TestALargeChangeIsStoredWholeWhileSomeoneTypes(t *testing.T) {
	for _, size := range []struct{ kb, blocks int }{{70, 14}, {120, 24}, {600, 120}, {3900, 195}} {
		t.Run(fmt.Sprint(size.kb, " KB"), func(t *testing.T) {
			f := typedFixture(t)
			a, b := f.browserTab(t), f.browserTab(t)
			a.readsAlways()
			b.readsAlways()
			if joined := a.join(colabmodel.NewGeneratedID(), true); joined.ChangeBytes != changeBytes {
				t.Fatal(joined.ChangeBytes)
			}
			b.join(colabmodel.NewGeneratedID(), true)
			ops := pastedBlocks(size.kb, size.blocks)
			change := colabschema.PageChange{Number: 1, Base: a.revision, Ops: []colabschema.PageOp{blockEdit(ops)}}
			parts := partsOf(t, change)

			// The connection ends in the middle: nothing of it is stored.
			for _, part := range parts[:len(parts)/2] {
				a.put("page-change", part)
			}
			a.c.CloseNow()
			b.send(typing("One. "))
			b.changed()
			if blocks, _ := f.blocksRead(t); blocks != 0 {
				t.Fatal("half a change was stored", blocks)
			}
			// The tab comes back and sends it again, while the other one types.
			again := f.browserTab(t)
			again.readsAlways()
			again.revision = a.revision
			if joined := again.join(a.writer, false); joined.Last != 0 || len(joined.Missed) != 1 {
				t.Fatal(joined.Last, len(joined.Missed))
			}
			for n, part := range parts {
				if n == len(parts)/2 {
					b.send(typing("Two. "))
					b.changed()
				}
				again.put("page-change", part)
			}
			for _, tab := range []*openTab{again, b} {
				for c := tab.changed(); c.Number != 1 || c.Writer != a.writer; c = tab.changed() {
				}
			}
			b.send(typing("Three. "))
			b.changed()
			again.changed()
			if blocks, text := f.blocksRead(t); blocks != size.blocks || text != size.blocks*(size.kb*1000/size.blocks/len(pastedLine)*len(pastedLine)) {
				t.Fatal(blocks, text)
			}
			if got := f.reads(t, f.root); got != "Three. Two. One. Start." {
				t.Fatal(got)
			}
			// It was stored, so sending it once more changes nothing.
			if joined := again.join(a.writer, false); joined.Last != 1 {
				t.Fatal(joined.Last)
			}
			// One change takes all of it back.
			again.number = 1
			var gone []any
			for _, op := range ops {
				gone = append(gone, object{"op": "delete", "id": op.(object)["id"]})
			}
			again.send(blockEdit(gone))
			for c := again.changed(); c.Number != 2; c = again.changed() {
			}
			owner, err := f.owner.Pages.Open(t.Context(), id(1), time.Now())
			must(t, err)
			if view, _ := owner.View(); len(view.Blocks) != 1 {
				t.Fatal(len(view.Blocks))
			}
		})
	}
}

func TestPartsOfAChange(t *testing.T) {
	full := encode([]byte(strings.Repeat(" ", chunkSize)))
	type step struct {
		whole        string
		index, count int
		bytes        string
	}
	most := (changeBytes + chunkSize - 1) / chunkSize
	for name, steps := range map[string][]step{
		"declared larger than a change may be": {{"", 0, most + 1, full}},
		"not from its start":                   {{"", 1, 2, full}},
		"one left out":                         {{"", 0, 3, full}, {"", 2, 3, full}},
		"one twice":                            {{"", 0, 3, full}, {"", 0, 3, full}},
		"another count":                        {{"", 0, 3, full}, {"", 1, 2, full}},
		"a short part before the last":         {{"", 0, 2, encode([]byte("{"))}},
		"an empty part":                        {{"", 0, 1, ""}},
		"a negative count":                     {{"", 0, -1, full}},
		"a whole change in the middle":         {{"", 0, 2, full}, {`{"number":1}`, 0, 0, ""}},
		"a key twice":                          {{"", 0, 1, encode([]byte(`{"number":1,"number":2}`))}},
	} {
		t.Run(name, func(t *testing.T) {
			var parts changeParts
			for n, s := range steps {
				var whole json.RawMessage
				if s.whole != "" {
					whole = json.RawMessage(s.whole)
				}
				out, err := parts.take(whole, s.index, s.count, s.bytes, func() {})
				if last := n == len(steps)-1; (err != nil) != last || out != nil {
					t.Fatal(n, string(out), err)
				}
			}
			if parts.raw != nil || parts.count != 0 {
				t.Fatal("something of it is still kept")
			}
		})
	}
	var parts changeParts
	for index := range most {
		_, err := parts.take(nil, index, most, full, func() {})
		if index+1 < most && err != nil {
			t.Fatal("the largest change is not taken", index, err)
		}
	}
}

func TestAnUnfinishedChangeEndsItsConnection(t *testing.T) {
	saved := partWait
	partWait = 50 * time.Millisecond
	t.Cleanup(func() { partWait = saved })
	f := typedFixture(t)
	tab := f.browserTab(t)
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.put("page-change", partsOf(t, colabschema.PageChange{Number: 1, Base: tab.revision, Ops: []colabschema.PageOp{blockEdit(pastedBlocks(120, 24))}})[0])
	for {
		if _, _, err := tab.c.Read(t.Context()); err != nil {
			return
		}
	}
}

func TestALargeChangeInPartsOnBothPages(t *testing.T) {
	f := hubFixture(t)
	g := f.guestTab(t)
	if joined := g.join(); joined.ChangeBytes != changeBytes {
		t.Fatal(joined.ChangeBytes)
	}
	for _, part := range partsOf(t, colabschema.PageChange{Number: 1, Base: g.revision, Ops: []colabschema.PageOp{blockEdit(pastedBlocks(600, 120))}}) {
		part["type"] = "page-change"
		g.put(part)
	}
	var c colabschema.AppliedChange
	if g.next("page-changed", &c); c.Number != 1 || len(c.Ops) != 120 {
		t.Fatal(c.Number, len(c.Ops))
	}
}

// Whoever may not change the page is refused at the first part, before the
// frame reaches what keeps parts.
func TestAPartFromSomeoneWhoOnlyReadsIsNotKept(t *testing.T) {
	part := frame{Type: "page-change", Count: 2, Bytes: encode([]byte(strings.Repeat(" ", chunkSize)))}
	p := &peer{}
	if err := p.changePage(t.Context(), part); err == nil || p.parts.raw != nil {
		t.Fatal(err, len(p.parts.raw))
	}
	g := &guestPeer{who: visitor{view: true}}
	if err := g.change(t.Context(), guestFrame{Count: 2, Bytes: part.Bytes}); err == nil || g.parts.raw != nil {
		t.Fatal(err, len(g.parts.raw))
	}
}

// batchWait is how long a large batch, and each decode for it, may take where
// other tests need the processors too. What a decode may take as shipped has
// tests of its own.
const batchWait = colabdecoder.RaceScale * 30 * time.Second

// batch is a batch of blocks from the command line beside the serve.
func (f *fixture) batch(t *testing.T, ops []any) error {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	must(t, f.owner.Decoder.SetDeadline(batchWait))
	_, err = Edit(WithDecodeTime(t.Context(), batchWait), f.root, exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
	})
	return err
}

func TestALargeBatchOfACommandIsStoredWhole(t *testing.T) {
	for _, size := range []struct{ kb, blocks int }{{250, 50}, {260, 52}, {455, 10}, {3900, 195}, {300, 257}, {600, 1000}} {
		t.Run(fmt.Sprint(size.kb, " KB"), func(t *testing.T) {
			f := typedFixture(t)
			tab := f.browserTab(t)
			tab.readsAlways()
			tab.join(colabmodel.NewGeneratedID(), true)
			// The tab reads meanwhile, as a browser does.
			done := make(chan error, 1)
			time.AfterFunc(0, func() { done <- f.batch(t, pastedBlocks(size.kb, size.blocks)) })
			// The command says why it failed; the tab could only say that nothing came.
			select {
			case err := <-done:
				must(t, err)
			case <-time.After(batchWait):
				t.Fatal("the command did not end")
			}
			// The page store takes it as one change, so a tab never shows a part of it.
			if c := tab.changed(); len(c.Ops) != size.blocks {
				t.Fatal(len(c.Ops))
			}
			if blocks, _ := f.blocksRead(t); blocks != size.blocks {
				t.Fatal(blocks)
			}
		})
	}
	f := typedFixture(t)
	for want, ops := range map[string][]any{
		"larger than 4 MiB":                     pastedBlocks(4400, 200),
		"8193 operations and the limit is 8192": pastedBlocks(500, 8193),
	} {
		var refused *colabschema.BlockRefused
		if err := f.batch(t, ops); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" || !strings.Contains(refused.Error(), want) {
			t.Fatal(err)
		}
	}
	if blocks, _ := f.blocksRead(t); blocks != 0 {
		t.Fatal(blocks)
	}
}
