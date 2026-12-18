package serve

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A save that arrives while the list reads many pages commits before the list
// is done. The list still answers, and never mixes two revisions of a page.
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
		var c colabstore.Catalog
		must(t, json.Unmarshal(f.request(t, "GET", "/api/pages", nil, device(t, 4), 200), &c))
		rows := map[string]colabstore.CatalogPage{}
		for _, row := range c.Pages {
			rows[row.ID] = row
		}
		return rows
	}
	kept := func() int {
		f.activity.mu.Lock()
		defer f.activity.mu.Unlock()
		return len(f.activity.pages)
	}
	before := kept()
	listed := make(chan map[string]colabstore.CatalogPage, 1)
	go func() { listed <- list() }()
	for kept() == before && len(listed) == 0 {
		time.Sleep(time.Millisecond)
	}
	// The list reads the page that changed last first: pick one from its end.
	saved := made[0].(object)["childPage"].(string)
	f.writer.Lock()
	view, err := f.owner.Read(t.Context(), saved)
	must(t, err)
	pub, err := f.owner.PrepareContent(t.Context(), view, f.local, id(60), colabdecoder.ContentEdit{Source: "<h1>Saved</h1>"})
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), pub)
	f.writer.Unlock()
	must(t, err)
	select {
	case <-listed:
		// In a race build the list's 500 ms are over before it has read a few pages.
		if colabdecoder.RaceScale == 1 {
			t.Fatal("the save waited until the list was done")
		}
	default:
		rows := <-listed
		if len(rows) != count+1 {
			t.Fatalf("the list names %d pages", len(rows))
		}
		for key, row := range rows {
			if row.Title == "" && len(row.Summary) > 0 || row.Revision == "" {
				t.Errorf("%s: %+v", key, row)
			}
		}
		if row := rows[saved]; row.Revision == view.Revision && strings.Contains(string(row.Summary), "Saved") {
			t.Errorf("the row from before the save shows the saved text: %s", row.Summary)
		}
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
