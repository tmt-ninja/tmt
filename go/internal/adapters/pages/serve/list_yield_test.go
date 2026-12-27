package serve

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A save that arrives while the list reads many pages commits before the list
// is done. The list still answers, and never mixes two revisions of a page.
//
// The save is made on the list's own goroutine, as the list lets go of the
// write lock after its first page. So the list is in progress whatever the
// scheduler does, and a list that kept the lock would have recorded more.
func TestASaveDoesNotWaitForTheList(t *testing.T) {
	f, send := startBatches(t)
	count := 24
	if colabdecoder.RaceScale > 1 {
		count = 4
	}
	titles := make([]string, count)
	for i := range titles {
		titles[i] = fmt.Sprintf("Page %d", i)
	}
	made := send(91, object{"titles": titles, "format": "html"})["entries"].([]any)
	list := func() map[string]colabstore.CatalogPage {
		c, err := f.listed(t.Context(), "")
		must(t, err)
		rows := map[string]colabstore.CatalogPage{}
		for _, row := range c.Pages {
			rows[row.ID] = row
		}
		return rows
	}
	kept := func() map[string]pageDisplay {
		f.activity.mu.Lock()
		defer f.activity.mu.Unlock()
		return maps.Clone(f.activity.pages)
	}
	before, me := len(kept()), goroutine()
	var saved string
	var read *page.View
	save := func(r lockRank, who string) {
		if who != me || r != writeRank || saved != "" {
			return
		}
		done := kept()
		if len(done) == before {
			return // it has not recorded a page yet
		}
		if n := len(done) - before; n != 1 {
			t.Fatalf("the save waited while the list recorded %d pages", n)
		}
		for _, entry := range made {
			key := entry.(object)["childPage"].(string)
			if _, ok := done[key]; !ok {
				saved = key
				break
			}
		}
		f.writer.Lock()
		defer f.writer.Unlock()
		var err error
		read, err = f.owner.Read(t.Context(), saved)
		must(t, err)
		pub, err := f.owner.PrepareContent(t.Context(), read, f.local, id(60), colabdecoder.ContentEdit{Source: "<h1>Saved</h1>"})
		must(t, err)
		_, _, err = f.owner.Commit(t.Context(), pub)
		must(t, err)
	}
	lockReleased.Store(&save)
	defer lockReleased.Store(nil)
	var rows map[string]colabstore.CatalogPage
	// A slow machine can use up a list's 500 ms before its first page.
	for try := 0; saved == "" && try < 200; try++ {
		rows = list()
	}
	lockReleased.Store(nil)
	if saved == "" {
		t.Fatal("no list recorded a page")
	}
	if len(rows) != count+1 {
		t.Fatalf("the list names %d pages", len(rows))
	}
	for key, row := range rows {
		if row.Title == "" && len(row.Summary) > 0 || row.Revision == "" {
			t.Errorf("%s: %+v", key, row)
		}
	}
	if row := rows[saved]; row.Revision == read.Revision && strings.Contains(string(row.Summary), "Saved") {
		t.Errorf("the row from before the save shows the saved text: %s", row.Summary)
	}
	// What was left out is filled in by the next lists.
	for range 200 {
		rows, named := list(), 0
		for i, entry := range made {
			if rows[entry.(object)["childPage"].(string)].Title == titles[i] {
				named++
			}
		}
		if named == count {
			return
		}
	}
	t.Fatal("the titles never arrived")
}

// A save commits after the list has read the page and before the list records
// it. The row the save kept stays, and the list leaves the page out.
func TestTheListKeepsTheRowOfALaterSave(t *testing.T) {
	f, _ := startBatches(t)
	save := func(n int, source string) {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		view, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		pub, err := f.owner.PrepareContent(t.Context(), view, f.local, id(n), colabdecoder.ContentEdit{Source: source})
		must(t, err)
		_, _, err = f.owner.Commit(t.Context(), pub)
		must(t, err)
		if view, err = f.owner.Read(t.Context(), id(1)); err != nil {
			t.Fatal(err)
		}
		f.rememberHTML(id(1), view)
	}
	kept := func() pageDisplay {
		f.activity.mu.Lock()
		defer f.activity.mu.Unlock()
		return f.activity.pages[id(1)]
	}
	save(60, "<h1>Before</h1><p>Before the list.</p>")
	older := kept()
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	listed := catalog.Pages[0]
	// The title is kept already, so only the summary is missing.
	listed.Title = "Page"
	view := f.read(t, id(1))
	save(61, "<h1>After</h1><p>After the list read it.</p>")
	newer := kept()
	if older.revision != listed.Revision || newer.revision == older.revision || len(newer.summary) == 0 {
		t.Fatal("the save kept no row of its own")
	}
	if _, ok := f.recordDisplay(t.Context(), &listed, view); ok {
		t.Error("the list recorded a page that was saved since")
	}
	if len(listed.Summary) != 0 {
		t.Errorf("the list shows the older summary: %s", listed.Summary)
	}
	if got := kept(); got.revision != newer.revision || string(got.summary) != string(newer.summary) {
		t.Error("the older row replaced the one the save kept")
	}
}
