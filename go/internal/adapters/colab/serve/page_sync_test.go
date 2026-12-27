package serve

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// openTab is a browser tab on the first page, with the page store on.
type openTab struct {
	page string
	*fixture
	t        *testing.T
	c        *websocket.Conn
	epoch    string
	writer   string
	number   uint64
	revision uint64
	frames   chan []byte // what readsAlways took in
}

const typedBlock = 11

func typedFixture(t *testing.T) *fixture {
	t.Helper()
	withPageStore(t)
	f := start(t)
	f.register(t, 4)
	must(t, f.owner.Create(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Typed", "pageType": "blocks"}, "blocks": object{}}))
	f.command(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})
	return f
}

// command is a block edit of the command line beside the serve.
func (f *fixture) command(t *testing.T, op object) {
	t.Helper()
	f.writes(t, id(1), op)
}

func (f *fixture) writes(t *testing.T, on string, op object) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(t.Context(), f.root, exe, on, colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}}, nil
	})
	must(t, err)
}

// put sends one frame about the tab's page.
func (tab *openTab) put(kind string, fields object) {
	tab.t.Helper()
	fields["version"], fields["space"], fields["page"], fields["epoch"], fields["type"] = 1, tab.Space(), tab.page, tab.epoch, kind
	must(tab.t, tab.c.Write(tab.t.Context(), websocket.MessageText, wire(tab.t, fields)))
}

func (f *fixture) openTab(t *testing.T, c *websocket.Conn, device string) *openTab {
	t.Helper()
	return f.openTabOn(t, c, device, id(1))
}

func (f *fixture) openTabOn(t *testing.T, c *websocket.Conn, device, page string) *openTab {
	t.Helper()
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, page)
	must(t, err)
	tab := &openTab{fixture: f, t: t, c: c, page: page, epoch: number(snap.Authority.Policy.Epoch)}
	tab.put("hello", object{"device": device, "membershipRevision": "0", "cursors": []any{}})
	for more := true; more; {
		out := receive(t, c, "catchup")
		tab.put("ack", object{"cursors": []any{}})
		more = out["more"] != false
	}
	tab.put("subscribe", object{"cursors": []any{}})
	return tab
}

func (tab *openTab) join(writer string, fresh bool) pageJoined {
	tab.t.Helper()
	tab.writer = writer
	tab.put("page-join", object{"writer": writer, "fresh": fresh, "from": number(tab.revision)})
	var joined pageJoined
	tab.whole("page-joined", &joined)
	if joined.Stored {
		tab.revision, tab.number = joined.Revision, joined.Last
	}
	return joined
}

// next reads the next frame of a kind, past what today's tabs get.
// readsAlways takes in and confirms what the serve sends also while the test
// does something else, as a browser does: a serve gives up on a tab that takes
// nothing for a second.
func (tab *openTab) readsAlways() {
	tab.frames = make(chan []byte, 4096)
	ack := wire(tab.t, object{"version": 1, "space": tab.Space(), "page": tab.page, "epoch": tab.epoch, "type": "ack", "cursors": []any{}})
	ctx, cancel := context.WithCancel(tab.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(tab.frames)
		for {
			_, raw, err := tab.c.Read(ctx)
			if err != nil || tab.c.Write(ctx, websocket.MessageText, ack) != nil {
				return
			}
			select {
			case tab.frames <- raw:
			case <-ctx.Done():
				return
			}
		}
	}()
	tab.t.Cleanup(func() { cancel(); <-done })
}

func (tab *openTab) read() []byte {
	tab.t.Helper()
	if tab.frames == nil {
		ctx, cancel := context.WithTimeout(tab.t.Context(), receiveWait)
		defer cancel()
		_, raw, err := tab.c.Read(ctx)
		must(tab.t, err)
		tab.put("ack", object{"cursors": []any{}})
		return raw
	}
	select {
	case raw, open := <-tab.frames:
		if !open {
			tab.t.Fatal("the connection ended")
		}
		return raw
	case <-time.After(receiveWait):
		tab.t.Fatal("nothing came")
	}
	return nil
}

func (tab *openTab) next(kind string) object {
	tab.t.Helper()
	for {
		raw := tab.read()
		var f object
		must(tab.t, json.Unmarshal(raw, &f))
		switch f["type"] {
		case kind:
			return f
		case "broadcast", "checkpoint", "chunk":
		default:
			tab.t.Fatalf("wanted %s, got %.320s", kind, raw)
		}
	}
}

func (tab *openTab) whole(kind string, into any) {
	tab.t.Helper()
	var raw []byte
	for {
		f := tab.next(kind)
		part, ok := colabmodel.Binary(f["bytes"].(string), chunkSize)
		if !ok {
			tab.t.Fatal(f)
		}
		raw = append(raw, part...)
		if f["index"].(float64)+1 == f["count"].(float64) {
			break
		}
	}
	must(tab.t, json.Unmarshal(raw, into))
}

func (tab *openTab) send(ops ...colabschema.PageOp) {
	tab.t.Helper()
	tab.number++
	tab.put("page-change", object{"change": colabschema.PageChange{Number: tab.number, Base: tab.revision, Ops: ops}})
}

func (tab *openTab) changed() colabschema.AppliedChange {
	tab.t.Helper()
	var c colabschema.AppliedChange
	tab.whole("page-changed", &c)
	tab.revision = c.Revision
	return c
}

func typing(text string) colabschema.PageOp {
	return colabschema.PageOp{ID: id(typedBlock), Text: colabschema.Delta{{Insert: text}}}
}

func textOf(page *colabschema.PageState) string {
	return page.Blocks[id(typedBlock)].(object)["text"].(object)["s"].(string)
}

// asks for what left the page: the texts of a block, or with none the deleted blocks.
func (tab *openTab) asks(block string) (out struct {
	Number  string
	Texts   []pageowner.EarlierText
	Removed []pageowner.Removed
}) {
	tab.t.Helper()
	tab.put("page-earlier", object{"number": "7", "block": block})
	tab.whole("page-earlier", &out)
	if out.Number != "7" {
		tab.t.Fatal(out)
	}
	return out
}

// local is the first block as a command beside the serve reads it.
func (f *fixture) reads(t *testing.T, root string) (text string) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	must(t, ReadLocal(t.Context(), root, exe, func(o *page.Owner) error {
		v, err := o.Read(t.Context(), id(1))
		if err == nil {
			text = v.Content["blocks"].(object)[id(typedBlock)].(object)["text"].(object)["s"].(string)
		}
		return err
	}))
	return text
}

// Two people press Enter in one paragraph at the same moment, and a tab from
// before splits types behind both places (#9263).
func TestTwoTabsSplitOneBlockAtOnce(t *testing.T) {
	for _, first := range []string{"later place", "earlier place"} {
		t.Run(first+" first", func(t *testing.T) {
			f := typedFixture(t) // "Start."
			a, b, old := f.openTab(t, f.dial(t, 4), id(4)), f.openTab(t, f.dial(t, 4), id(4)), f.openTab(t, f.dial(t, 4), id(4))
			for _, tab := range []*openTab{a, b, old} {
				if joined := tab.join(colabmodel.NewGeneratedID(), true); !joined.Splits {
					t.Fatal("the serve does not say that it takes splits")
				}
			}
			split := func(tab *openTab, at int, new string) {
				tab.number++
				tab.put("page-change", object{"change": colabschema.PageChange{Number: tab.number, Base: tab.revision, Follows: true,
					Ops: []colabschema.PageOp{{ID: id(typedBlock), Split: &colabschema.TextSplit{At: at, New: new}}}}})
			}
			at := [2]int{4, 2}
			if first == "earlier place" {
				at = [2]int{2, 4}
			}
			split(a, at[0], id(41))
			a.changed()
			split(b, at[1], id(42))
			a.changed()
			old.send(colabschema.PageOp{ID: id(typedBlock), Text: colabschema.Delta{{Keep: 5}, {Insert: "!"}}})
			a.changed()
			a.revision = 0 // it asks for the whole page
			page := a.join(colabmodel.NewGeneratedID(), true).Page
			var blocks []object
			for _, one := range []string{id(typedBlock), id(41), id(42)} {
				blocks = append(blocks, page.Blocks[one].(object))
			}
			slices.SortFunc(blocks, func(x, y object) int { return strings.Compare(x["pos"].(string), y["pos"].(string)) })
			got := ""
			for _, one := range blocks {
				got += one["text"].(object)["s"].(string) + "|"
			}
			if got != "St!|ar|t.|" {
				t.Fatal(got)
			}
			if text := f.reads(t, f.root); text != "St!" {
				t.Fatal("a command reads " + text)
			}
		})
	}
}

func TestTabsTypeTogetherAndCommandsSeeItAtOnce(t *testing.T) {
	f := typedFixture(t)
	a, b := f.openTab(t, f.dial(t, 4), id(4)), f.openTab(t, f.dial(t, 4), id(4))
	if joined := a.join(colabmodel.NewGeneratedID(), true); !joined.Stored || !joined.Known || textOf(joined.Page) != "Start." {
		t.Fatal(joined)
	}
	b.join(colabmodel.NewGeneratedID(), true)
	// Both type on the same revision. Each hears both changes, in one order.
	a.send(typing("A"))
	b.send(typing("B"))
	first, second := a.changed(), a.changed()
	if b.changed().Writer != first.Writer || b.changed().Writer != second.Writer || first.Writer == second.Writer {
		t.Fatal("the tabs heard another order")
	}
	want := map[bool]string{true: "ABStart.", false: "BAStart."}[a.writer < b.writer]
	if got := f.reads(t, f.root); got != want {
		t.Fatal(got, want)
	}
	// A command's edit comes after what was typed, and reaches the tabs.
	a.send(typing("C"))
	a.changed()
	b.changed()
	f.command(t, object{"op": "insert", "id": id(12), "type": "paragraph", "text": "From a command."})
	if c := b.changed(); len(c.Ops) != 1 || c.Writer != "" || c.Ops[0].ID != id(12) {
		t.Fatalf("%s", wire(t, c))
	}
	a.changed()
	// A change that is not valid is refused alone, and its number is free.
	a.send(colabschema.PageOp{ID: id(99), Text: colabschema.Delta{{Insert: "x"}}})
	if refused := a.next("page-refused"); refused["code"] != "COLAB_BLOCK_NOT_FOUND" || refused["number"] != number(a.number) {
		t.Fatal(refused)
	}
	a.number--
	a.send(typing("D"))
	if c := a.changed(); c.Number != a.number {
		t.Fatal(c)
	}
}

// A title or an icon does not wait for a revision that only typing moved.
func TestAButtonWorksWhileSomeoneTypes(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	revision, err := f.owner.Store.PageRevision(t.Context(), f.owner.Key, id(1))
	must(t, err)
	for n, title := range []string{"First", "Second"} {
		tab.send(typing("x"))
		tab.changed()
		if n == 1 { // also when it was written back since the tab last looked
			must(t, f.owner.WriteBack(t.Context(), id(1)))
		}
		tab.put("metadata", object{"operationId": colabmodel.NewGeneratedID(), "action": "page.title", "body": object{"title": title}, "expectedRevision": revision})
		result := tab.next("metadataresult")
		if result["state"] != "committed" {
			t.Fatal(result)
		}
		if c := tab.changed(); c.Ops[0].ID != "meta" {
			t.Fatal(c)
		}
		revision = result["revision"].(string)
	}
}

func TestAReaderGetsThePageAndChangesNothing(t *testing.T) {
	f := typedFixture(t)
	link := f.addLink(t, id(50), [32]byte{5})
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	granted := f.session(t, link, 200)
	reader := f.openTab(t, f.dialReader(t, granted["token"].(string)), granted["principal"].(string))
	writer := f.openTab(t, f.dial(t, 4), id(4))
	writer.join(colabmodel.NewGeneratedID(), true)
	if joined := reader.join("", false); !joined.Stored || textOf(joined.Page) != "Start." {
		t.Fatal(joined)
	}
	writer.send(typing("Seen. "))
	if c := reader.changed(); c.Ops[0].Text[0].Insert != "Seen. " {
		t.Fatal(c)
	}
	reader.send(typing("Never. "))
	if refused := receive(t, reader.c, "error"); refused["code"] != "DENIED" {
		t.Fatal(refused)
	}
	if got := f.reads(t, f.root); got != "Seen. Start." {
		t.Fatal(got)
	}
}

// What people and agents took away can be read in a tab that may edit the page,
// with the name of who did it.
func TestATabReadsWhatLeftThePage(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	if joined := tab.join(colabmodel.NewGeneratedID(), true); !joined.Earlier {
		t.Fatal(joined)
	}
	exe, err := os.Executable()
	must(t, err)
	_, err = EditAs(t.Context(), f.root, exe, id(1), colabmodel.NewGeneratedID(), func() string { return "builder" }, func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{
			object{"op": "text", "id": id(typedBlock), "replace": object{"find": "Start.", "with": "Built."}},
		}}}}, nil
	})
	must(t, err)
	tab.changed()
	tab.send(colabschema.PageOp{ID: id(typedBlock), Text: colabschema.Delta{{Delete: 6}, {Insert: "Typed."}}})
	tab.changed()
	tab.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "insert", "id": id(77), "type": "paragraph", "text": "Second."}, object{"op": "delete", "id": id(77)}}}}})
	tab.changed()

	texts := tab.asks(id(typedBlock)).Texts
	if got := string(wire(t, texts)); len(texts) != 2 || !strings.Contains(got, `"Built."`) || texts[0].Who.Agent || texts[0].Who.Name == "" ||
		texts[1].Who != (colabpage.Who{Name: "builder", Agent: true}) {
		t.Fatal(got)
	}
	removed := tab.asks("").Removed
	if got := string(wire(t, removed)); len(removed) != 1 || removed[0].ID != id(77) || removed[0].Who.Name == "" || !strings.Contains(got, `"Second."`) {
		t.Fatal(got)
	}
	tab.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "restore", "id": id(77)}}}}})
	tab.changed()
	if removed = tab.asks("").Removed; len(removed) != 0 {
		t.Fatal(removed)
	}

	link := f.addLink(t, id(50), [32]byte{5})
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	granted := f.session(t, link, 200)
	reader := f.openTab(t, f.dialReader(t, granted["token"].(string)), granted["principal"].(string))
	if joined := reader.join("", false); !joined.Stored || joined.Earlier {
		t.Fatal(joined)
	}
	reader.put("page-earlier", object{"number": "1", "block": ""})
	if refused := receive(t, reader.c, "error"); refused["code"] != "DENIED" {
		t.Fatal(refused)
	}
}

func TestATabComesBackUnderItsName(t *testing.T) {
	f := typedFixture(t)
	c := f.dial(t, 4)
	tab := f.openTab(t, c, id(4))
	name := colabmodel.NewGeneratedID()
	tab.join(name, true)
	tab.send(typing("One. "))
	tab.changed()
	tab.send(typing("Two. "))
	must(t, c.Close(websocket.StatusNormalClosure, ""))
	other := f.openTab(t, f.dial(t, 4), id(4))
	other.join(colabmodel.NewGeneratedID(), true)
	other.send(typing("Other. "))
	other.changed()

	back := f.openTab(t, f.dial(t, 4), id(4))
	back.revision = tab.revision
	joined := back.join(name, false)
	if !joined.Stored || !joined.Known || joined.Page != nil || joined.Last < 1 || len(joined.Missed) != int(joined.Last) {
		t.Fatalf("%s", wire(t, joined))
	}
	// A name that the page does not know has to be a fresh one.
	if joined = back.join(colabmodel.NewGeneratedID(), false); joined.Known {
		t.Fatal(joined)
	}
}

func TestARemovedDeviceIsCutOffWhileItTypes(t *testing.T) {
	f := typedFixture(t)
	f.register(t, 6)
	tab := f.openTab(t, f.dial(t, 6), id(6))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(typing("Before. "))
	tab.changed()
	f.revoke(t, 6)
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	for {
		if _, _, err := tab.c.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the connection stayed open")
			}
			break
		}
	}
	p, err := f.owner.Pages.Open(t.Context(), id(1), time.Now())
	must(t, err)
	if _, _, err = p.Join(t.Context(), id(6), "", tab.writer, false, 0, 1); err == nil {
		t.Fatal("a removed device joined")
	}
	if got := f.reads(t, f.root); got != "Before. Start." {
		t.Fatal(got)
	}
}

// crashed copies a space as it is on the disk, as if its serve had ended just
// now.
func (f *fixture) crashed(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("", "cs-")
	must(t, err)
	root := filepath.Join(base, "data")
	t.Cleanup(func() { must(t, os.RemoveAll(base)) })
	must(t, copySpace(f.root, root))
	return root
}

func copySpace(from, to string) error {
	for from, to := range map[string]string{from: to, from + ".keys": to + ".keys"} {
		if err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			target := to + strings.TrimPrefix(path, from)
			if entry.IsDir() {
				return os.MkdirAll(target, 0700)
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, raw, 0600)
		}); err != nil {
			return err
		}
	}
	return nil
}

func formatOf(t *testing.T, root string) int {
	t.Helper()
	store, err := colabstore.Read(t.Context(), root)
	must(t, err)
	defer store.Close()
	pages, err := store.Unwritten(t.Context())
	must(t, err)
	return colabstore.SchemaVersion + len(pages)
}

// A serve ended without writing back. Whoever opens the space next finishes
// that first, as a step of its own.
func TestWhatACrashLeftIsWrittenBackByWhoeverComesNext(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(typing("Typed. "))
	tab.changed()
	exe, err := os.Executable()
	must(t, err)
	// Freeze the crash once. The live serve can finish its idle write-back
	// while earlier cases run (#8428). Force that ordering without a timer.
	frozen := &fixture{root: f.crashed(t)}
	must(t, f.settle(t.Context(), ""))
	if formatOf(t, f.root) != colabstore.SchemaVersion {
		t.Fatal("live write-back did not finish")
	}
	copyCrash := func(t *testing.T) string {
		t.Helper()
		root := frozen.crashed(t)
		if formatOf(t, root) != colabstore.SchemaVersion+1 {
			t.Fatal("the copy has nothing to write back")
		}
		return root
	}
	t.Run("a reading command", func(t *testing.T) {
		root := copyCrash(t)
		if got := f.reads(t, root); got != "Typed. Start." || formatOf(t, root) != colabstore.SchemaVersion {
			t.Fatal(got)
		}
	})
	t.Run("a writing command", func(t *testing.T) {
		root := copyCrash(t)
		(&fixture{root: root}).command(t, object{"op": "text", "id": id(typedBlock), "base": "Typed. Start.", "set": "Typed. Start. End."})
		if got := f.reads(t, root); got != "Typed. Start. End." {
			t.Fatal(got)
		}
	})
	t.Run("a command whose own edit fails", func(t *testing.T) {
		root := copyCrash(t)
		_, err := Edit(t.Context(), root, exe, id(1), colabmodel.NewGeneratedID(), func(v *page.View) (colabdecoder.ContentEdit, error) {
			if v.Content["meta"].(object)["publisherAgent"] != nil {
				t.Error("the recovered text got an author")
			}
			return colabdecoder.ContentEdit{}, errors.New("no")
		})
		if err == nil || err.Error() != "no" || formatOf(t, root) != colabstore.SchemaVersion {
			t.Fatal(err)
		}
		if got := f.reads(t, root); got != "Typed. Start." {
			t.Fatal(got)
		}
	})
	t.Run("without the key", func(t *testing.T) {
		root := copyCrash(t)
		must(t, colabpages.RemoveAll(filepath.Join(root+".keys")))
		before := formatOf(t, root)
		_, err := openOwner(t.Context(), root, exe, false)
		if err == nil || !strings.Contains(err.Error(), ".key") || !strings.Contains(err.Error(), "missing") || formatOf(t, root) != before {
			t.Fatal(err)
		}
	})
	t.Run("the next serve, also with the store off", func(t *testing.T) {
		root := copyCrash(t)
		s, err := openOwner(t.Context(), root, exe, false)
		must(t, err)
		must(t, s.release())
		if got := f.reads(t, root); got != "Typed. Start." {
			t.Fatal(got)
		}
	})
	t.Run("while another process has the space", func(t *testing.T) {
		root := copyCrash(t)
		lock, err := colabstore.AcquireServeLock(root)
		must(t, err)
		defer lock.Close()
		if err = ReadLocal(t.Context(), root, exe, func(*page.Owner) error { return nil }); !errors.Is(err, ErrUnavailable) {
			t.Fatal(err)
		}
		if formatOf(t, root) != colabstore.SchemaVersion+1 {
			t.Fatal("blocked read cleared the pending write")
		}
	})
}

// A number of an edit stays as it was written, as in a batch of today's path.
func TestATabTurnsTextIntoAHeading(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4, pageStoreProtocol), id(4))
	if ready := tab.next("page-ready"); ready["on"] != true {
		t.Fatal(ready)
	}
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "retype", "id": id(typedBlock), "type": "heading", "level": 2}}}}})
	if b := tab.changed().Ops[0].Put.(object); b["type"] != "heading" || b["props"].(object)["level"] != 2.0 {
		t.Fatal(b)
	}
}

// Archiving is no deletion: the page comes back with its trash, and the tabs
// with their names.
func TestAnArchivedPageKeepsItsTrash(t *testing.T) {
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "delete", "id": id(typedBlock)}}}}})
	tab.changed()
	f.reads(t, f.root)
	f.manage(t, "page.archive", object{"pageId": id(1)})
	f.tendPages(t.Context(), time.Now().Add(2*time.Hour))
	f.manage(t, "page.unarchive", object{"pageId": id(1)})
	back := f.openTab(t, f.dial(t, 4), id(4))
	back.revision = tab.revision
	if joined := back.join(tab.writer, false); !joined.Known || joined.Page != nil {
		t.Fatalf("%s", wire(t, joined))
	}
	back.number = tab.number
	back.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "restore", "id": id(typedBlock)}}}}})
	if c := back.changed(); c.Ops[0].Put == nil {
		t.Fatalf("%s", wire(t, c))
	}
}
