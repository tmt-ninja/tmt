package serve

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const displayQuestion = "10000000-0000-4000-8000-0000000000f1"

// displayPages makes one page of every kind a list row tells apart. The rows of
// a format in testdata come from these pages, so change them only with it.
func (f *fixture) displayPages(t *testing.T) {
	t.Helper()
	text := func(s string) object { return object{"s": s, "marks": []any{}} }
	create := func(n int, meta, content object) {
		t.Helper()
		content["meta"] = meta
		if content["html"] == nil {
			content["html"] = ""
		}
		if err := f.owner.CreateIn(t.Context(), id(n), f.local, content, ""); err != nil {
			t.Fatal("page", n, err)
		}
	}
	create(1, object{"title": "Board", "pageType": "blocks", "pageState": "in-progress", "icon": "🐈", "team": "planning",
		"owner": object{"id": id(200), "name": "writer"}, "creator": object{"agent": object{"id": id(201), "name": "maker"}, "attribution": object{"writerId": f.local.ID, "timeMs": json.Number("5")}}}, object{"blocks": object{
		id(10): object{"type": "todo", "parent": "root", "pos": "a1", "props": object{"checked": true}, "text": text("Done <one>")},
		id(11): object{"type": "todo", "parent": "root", "pos": "a2", "props": object{"assignee": "writer", "due": "2026-12-24"}, "text": text("Open one")},
		id(12): object{"type": "paragraph", "parent": "root", "pos": "a3", "props": object{}, "text": text("Body")},
	}})
	create(2, object{"title": "Survey", "pageType": "blocks"}, object{"blocks": object{}})
	f.blocks(t, 2, 70, object{"op": "insert", "id": displayQuestion, "type": "question", "text": "Ready?", "props": object{"kind": "short", "state": "waiting", "description": "Decide."}})
	create(3, object{"title": "Tasks", "layout": "column"}, object{"html": `<h2>Prepare</h2><input type=checkbox checked><input type="checkbox"><h2>Ship</h2><input type=checkbox checked><h2>Notes</h2>`})
	create(4, object{"title": "Review", "layout": "column"}, object{"html": `<h1>Review</h1><tmt-question data-id="10000000-0000-4000-8000-0000000000f4" data-kind="short" data-agent="writer"><p data-question>First choice?</p></tmt-question><tmt-review data-id="10000000-0000-4000-8000-0000000000f6" data-agent="writer"><h2>Plan</h2><p>Text</p></tmt-review>`})
	create(5, object{"title": "", "layout": "column"}, object{"html": "<p>No title</p>"})
	create(6, object{"title": "Child", "pageType": "blocks", "pageState": "done"}, object{"blocks": object{}})
	f.structured(t, 1, 71, object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": id(6)}})
	f.say(t, 6, 310, object{"body": "On a passage", "anchor": object{"exact": "Child", "prefix": "", "suffix": ""}})
}

// structured commits one edit as the local writer, outside any request.
func (f *fixture) structured(t *testing.T, n, operation int, edit object) {
	t.Helper()
	attribute(edit, f.local.ID)
	f.write(t, n, operation, colabdecoder.ContentEdit{Structured: edit})
}

func (f *fixture) blocks(t *testing.T, n, operation int, ops ...any) {
	t.Helper()
	edit, err := structuredEdit(frame{Type: "blocks", Ops: wire(t, ops)})
	must(t, err)
	attribute(edit.Structured, f.local.ID)
	edit.Receipt = &colabschema.BlockReceipt{}
	f.write(t, n, operation, edit)
}

func (f *fixture) write(t *testing.T, n, operation int, edit colabdecoder.ContentEdit) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	v, err := f.owner.Read(t.Context(), id(n))
	must(t, err)
	pub, err := f.owner.PrepareContent(t.Context(), v, f.local, id(operation), edit)
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), pub)
	must(t, err)
}

// say adds a message of the owner's device to a page's discussion.
func (f *fixture) say(t *testing.T, n, message int, fields object) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	v, err := f.owner.Read(t.Context(), id(n))
	must(t, err)
	epoch, _ := v.ReadHead()
	value := object{"version": 1, "kind": "comment", "spaceId": f.Space(), "pageId": id(n), "epoch": epoch, "senderDevice": f.local.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "2", "messageId": id(message), "thread": object{"writer": f.local.ID, "id": f.local.ID}}
	for key, field := range fields {
		value[key] = field
	}
	var decoded object
	must(t, json.Unmarshal(wire(t, value), &decoded))
	records := []page.Record{{Root: "messages", Key: id(message) + ":1", Value: decoded}}
	if anchor, ok := fields["anchor"]; ok {
		thread := maps.Clone(decoded)
		for _, key := range []string{"messageId", "thread", "body", "anchor"} {
			delete(thread, key)
			if key == "anchor" {
				delete(decoded, key)
			}
		}
		thread["kind"], thread["threadId"], thread["anchor"], thread["resolved"] = "thread", f.local.ID, anchor, false
		records = append(records, page.Record{Root: "threads", Key: f.local.ID + ":1", Value: thread})
	}
	pub, err := f.owner.PrepareOwn(t.Context(), v, f.local, id(message+100), records)
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), pub)
	must(t, err)
}

// settledList lists until every page has its row, and returns the last reply.
func (f *fixture) settledList(t *testing.T) *colabstore.Catalog {
	t.Helper()
	return settle(func() *colabstore.Catalog {
		c, err := f.listed(t.Context())
		must(t, err)
		return c
	}, func(c *colabstore.Catalog) bool {
		f.activity.mu.Lock()
		defer f.activity.mu.Unlock()
		for _, p := range c.Pages {
			if row := f.activity.pages[p.ID]; !p.Archived && (row.revision != p.Revision || !row.kept) {
				return false
			}
		}
		return true
	})
}

func (f *fixture) database(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func (f *fixture) forgetDisplays() {
	f.activity.mu.Lock()
	defer f.activity.mu.Unlock()
	f.activity.pages = nil
	f.links = nil
}

// The rows of a format never change. A change of the summary code that this
// test finds must raise displayFormat, or spaces keep the old rows for good.
func TestARowOfAFormatNeverChanges(t *testing.T) {
	f := start(t)
	f.displayPages(t)
	c := f.settledList(t)
	got := map[string]json.RawMessage{}
	for key, body := range f.owner.Store.Displays(t.Context(), f.owner.Key, displayFormat, c.Pages) {
		got[key] = body
	}
	raw, err := json.MarshalIndent(got, "", "  ")
	must(t, err)
	path := filepath.Join("testdata", "display-"+displayFormat+".json")
	want, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		must(t, os.WriteFile(path, append(raw, '\n'), 0o644))
		t.Fatalf("wrote %s for the new format: review it and run again", path)
	}
	must(t, err)
	if string(want) != string(raw)+"\n" {
		t.Fatalf("the rows of format %s changed: raise displayFormat, never edit %s\n%s", displayFormat, path, raw)
	}
}

// Everything a row holds moves the page's revision: after any write the old
// row does not open, and a row that opens equals what the page itself says.
func TestAnyWriteLeavesNoOldRow(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.displayPages(t)
	question := "Answer to “Ready?”: Yes\nPage: Survey"
	for _, c := range []struct {
		name  string
		page  int
		write func()
	}{
		{"title", 1, func() {
			f.structured(t, 1, 80, object{"kind": "title", "action": "page.title", "body": object{"title": "Renamed"}})
		}},
		{"to-do checked", 1, func() { f.blocks(t, 1, 81, object{"op": "props", "id": id(11), "set": object{"checked": true}}) }},
		{"to-do added", 1, func() { f.blocks(t, 1, 82, object{"op": "insert", "id": id(13), "type": "todo", "text": "New"}) }},
		{"state", 1, func() {
			f.structured(t, 1, 83, object{"kind": "pagestate", "action": "page.state", "body": object{"state": "done"}})
		}},
		{"fields", 1, func() {
			f.structured(t, 1, 84, object{"kind": "workfields", "action": "page.set", "body": object{"team": "other"}})
		}},
		{"comment", 1, func() {
			f.say(t, 1, 300, object{"body": "hello", "anchor": object{"exact": "Body", "prefix": "", "suffix": ""}})
		}},
		{"answer", 2, func() { f.say(t, 2, 301, object{"body": question, "questionId": displayQuestion}) }},
		{"question asked again", 2, func() {
			f.blocks(t, 2, 85, object{"op": "text", "id": displayQuestion, "base": "Ready?", "set": "Ready now?"})
		}},
		{"sub-page detached", 1, func() {
			f.structured(t, 1, 86, object{"kind": "work", "action": "subpage.detach", "body": object{"pageId": id(6)}})
		}},
		{"archived", 3, func() { f.managePage(t, id(3), "page.archive", object{"pageId": id(3)}) }},
		{"unarchived", 3, func() { f.managePage(t, id(3), "page.unarchive", object{"pageId": id(3)}) }},
		{"device revoked", 4, func() { f.revoke(t, 4) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.settledList(t)
			before, err := f.Catalog(t.Context())
			must(t, err)
			row := func(c *colabstore.Catalog, key string) (colabstore.CatalogPage, []byte) {
				for _, p := range c.Pages {
					if p.ID == key {
						return p, f.owner.Store.Displays(t.Context(), f.owner.Key, displayFormat, []colabstore.CatalogPage{p})[key]
					}
				}
				t.Fatal("no page", key)
				return colabstore.CatalogPage{}, nil
			}
			old, held := row(before, id(c.page))
			if held == nil && !old.Archived {
				t.Fatal("no row before the write")
			}
			c.write()
			after, err := f.Catalog(t.Context())
			must(t, err)
			if now, held := row(after, id(c.page)); now.Revision == old.Revision || held != nil {
				t.Fatalf("the old row answers for the changed page: %s", held)
			}
			f.settledList(t)
			f.sameAsRead(t)
		})
	}
}

// sameAsRead compares every row that opens with one made from the page.
func (f *fixture) sameAsRead(t *testing.T) {
	t.Helper()
	c, err := f.Catalog(t.Context())
	must(t, err)
	stored := storedDisplays(t.Context(), f.owner, c.Pages)
	commands := ListRows(t.Context(), f.owner, c)
	for _, p := range c.Pages {
		kept, ok := stored[p.ID]
		if !ok || p.Archived {
			continue
		}
		v := f.read(t, p.ID)
		p.Title, p.Summary = "", nil
		fresh, ok := f.recordDisplay(t.Context(), &p, v)
		if !ok || !bytes.Equal(wire(t, kept.stored()), wire(t, fresh.stored())) {
			t.Errorf("%s: the row says %s, the page %s", p.ID, wire(t, kept.stored()), wire(t, fresh.stored()))
		}
		if got, want := commands[p.ID].Summary, ListSummary(v); string(got) != string(want) {
			t.Errorf("%s: a command shows %s, the page %s", p.ID, got, want)
		}
	}
}

// After a start the first list is complete and opens no page: here no page can
// be opened at all. Without the table it is the same list, only later.
func TestTheFirstListAfterAStartOpensNoPage(t *testing.T) {
	first := start(t)
	first.displayPages(t)
	first.managePage(t, id(5), "page.archive", object{"pageId": id(5)})
	want := wire(t, first.settledList(t))
	if _, err := first.workGraph(t.Context()); err != nil {
		t.Fatal(err)
	}
	first.Stop()
	must(t, <-first.done)

	f := serveAt(t, first.root, first.exe, "")
	db := f.database(t)
	_, err := db.ExecContext(t.Context(), "DELETE FROM page_views")
	must(t, err)

	must(t, f.owner.Decoder.SetDeadline(time.Nanosecond))
	if _, err := f.owner.Read(t.Context(), id(1)); err == nil {
		t.Fatal("a page opened without the decoder")
	}
	c, err := f.listed(t.Context())
	must(t, err)
	if got := wire(t, c); !bytes.Equal(got, want) {
		t.Fatalf("after the start:\n%s\nbefore it:\n%s", got, want)
	}
	f.links = nil
	graph, err := f.workGraph(t.Context())
	must(t, err)
	if len(graph) != 6 || !graph.canAttach(id(1), id(2), false) || graph.canAttach(id(2), id(6), false) {
		t.Fatal("the attach check without the pages", graph)
	}

	must(t, f.owner.Decoder.SetDeadline(colabdecoder.Deadline))
	_, err = db.ExecContext(t.Context(), "DROP TABLE page_displays")
	must(t, err)
	f.forgetDisplays()
	last := settle(func() []byte {
		c, err := f.listed(t.Context())
		must(t, err)
		return wire(t, c)
	}, func(got []byte) bool { return bytes.Equal(got, want) })
	if !bytes.Equal(last, want) {
		t.Fatalf("without the table:\n%s", last)
	}
}

// A row that is damaged, foreign or of another format is a miss, and a page
// that moved keeps nothing.
func TestOnlyAPagesOwnCurrentRowOpens(t *testing.T) {
	f := start(t)
	f.displayPages(t)
	c := f.settledList(t)
	db := f.database(t)
	open := func(format string) int {
		return len(f.owner.Store.Displays(t.Context(), f.owner.Key, format, c.Pages))
	}
	if n := open(displayFormat); n != 6 {
		t.Fatal(n, "rows")
	}
	if n := open(displayFormat + "0"); n != 0 {
		t.Error(n, "rows of another format opened")
	}
	for _, change := range []string{
		"UPDATE page_displays SET sealed=(SELECT sealed FROM page_displays WHERE page='" + id(2) + "') WHERE page='" + id(1) + "'",
		"UPDATE page_displays SET sealed=x'00' WHERE page='" + id(3) + "'",
	} {
		before := open(displayFormat)
		_, err := db.ExecContext(t.Context(), change)
		must(t, err)
		if n := open(displayFormat); n != before-1 {
			t.Error(n, "rows opened after", change)
		}
	}

	var old colabstore.CatalogPage
	for _, p := range c.Pages {
		if p.ID == id(4) {
			old = p
		}
	}
	keep := func(revision string, size int) []string {
		t.Helper()
		settled, err := f.owner.Store.KeepDisplays(t.Context(), f.owner.Key, displayFormat, []colabstore.PageDisplay{{Page: id(4), Revision: revision, Body: bytes.Repeat([]byte("x"), size)}})
		must(t, err)
		return settled
	}
	stored := func() (sealed []byte) {
		must(t, db.QueryRowContext(t.Context(), "SELECT sealed FROM page_displays WHERE page=?", id(4)).Scan(&sealed))
		return sealed
	}
	before := stored()
	f.keepDisplays(t.Context(), map[string]pageDisplay{id(4): {revision: old.Revision, partial: true}})
	if !bytes.Equal(stored(), before) {
		t.Error("a row that ran out of time was stored for good")
	}
	if got := keep(old.Revision, 65<<10); len(got) != 1 || !bytes.Equal(stored(), before) {
		t.Error("an oversized row was stored or is tried again", got)
	}
	f.write(t, 4, 90, colabdecoder.ContentEdit{Source: "<h1>Later</h1>"})
	if got := keep(old.Revision, 10); len(got) != 0 || !bytes.Equal(stored(), before) {
		t.Error("a reader that lost the race wrote its row", got)
	}
}

// Child IDs are page content. One that names no page of the space counts for
// nothing, from a stored row as from the page.
func TestTheListCountsOnlyPagesOfTheSpace(t *testing.T) {
	f := start(t)
	f.displayPages(t)
	c := f.settledList(t)
	owners := map[string]pageDisplay{id(1): {links: workLinks{children: []any{id(6), id(999)}}}, id(6): {links: workLinks{state: "done"}}}
	f.addListLinks(t.Context(), c, owners)
	for _, p := range c.Pages {
		var row struct{ Work struct{ Total, Done int } }
		if p.ID == id(1) && (json.Unmarshal(p.Summary, &row) != nil || row.Work.Total != 1 || row.Work.Done != 1) {
			t.Fatal(string(p.Summary))
		}
	}
}

// One list writes a bounded number of rows; the next ones write the rest.
func TestOneListWritesABoundedNumberOfRows(t *testing.T) {
	f := start(t)
	f.displayPages(t)
	c := f.settledList(t)
	var revision string
	for _, p := range c.Pages {
		if p.ID == id(1) {
			revision = p.Revision
		}
	}
	rows := make([]colabstore.PageDisplay, 300)
	for i := range rows {
		rows[i] = colabstore.PageDisplay{Page: id(1), Revision: revision, Body: fmt.Append(nil, i)}
	}
	settled, err := f.owner.Store.KeepDisplays(t.Context(), f.owner.Key, displayFormat, rows)
	must(t, err)
	if len(settled) == 0 || len(settled) > 256 {
		t.Fatal(len(settled), "rows in one transaction")
	}
}

// A save keeps its row while a list is reading the stored ones.
func TestAStoredRowDoesNotReplaceTheRowOfALaterSave(t *testing.T) {
	f := start(t)
	saved := pageDisplay{revision: "v1:saved"}
	f.rememberDisplay(id(1), saved)
	rows := map[string]pageDisplay{id(1): {revision: "v1:stored"}, id(2): {revision: "v1:stored"}}
	f.rememberStored(rows, map[string]string{id(1): "", id(2): ""})
	if f.activity.pages[id(1)].revision != saved.revision || f.activity.pages[id(2)].revision != "v1:stored" {
		t.Fatal(f.activity.pages)
	}
}
