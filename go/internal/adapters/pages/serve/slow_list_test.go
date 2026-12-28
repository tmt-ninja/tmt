package serve

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
)

// On a computer so slow that no page is read within a list's time, every list
// still gets one page further, whoever waits for it, and a page that cannot be
// read does not keep the others back (#9767).
func TestASlowListGetsFurtherEachTime(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	pages := []string{id(20), id(21), id(22), id(23)}
	for n, page := range pages {
		f.htmlPage(t, page, doneTask, object{})
		f.lastActivity(t, page, 1000+n)
	}
	broken := pages[3] // the list begins with the newest
	f.sql(t, "DELETE FROM epoch_secrets WHERE page=?", broken)
	f.activity.mu.Lock()
	clear(f.activity.pages)
	f.activity.mu.Unlock()
	f.listWithin = time.Nanosecond
	known := func() (n int) {
		f.activity.mu.Lock()
		defer f.activity.mu.Unlock()
		for _, page := range pages {
			if _, ok := f.activity.pages[page]; ok {
				n++
			}
		}
		return n
	}
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	order := []int{}
	for want := range pages { // the first list meets the broken page
		order = order[:0]
		for i, row := range catalog.Pages {
			if row.ID == broken {
				order = append([]int{i}, order...)
			} else if row.ID != id(1) {
				order = append(order, i)
			}
		}
		// The caller is gone before the page is read.
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		f.readDisplays(gone, catalog, order, map[string]pageDisplay{})
		if got := known(); got != want {
			t.Fatalf("list %d: %d pages are known", want+1, got)
		}
	}
	// While another list reads, this one answers with what is there.
	f.activity.reading.Lock()
	list, err := f.listed(t.Context(), "")
	f.activity.reading.Unlock()
	must(t, err)
	shown := 0
	for _, row := range list.Pages {
		if len(row.Summary) > 0 && row.ID != id(1) {
			shown++
		}
	}
	if shown != len(pages)-1 {
		t.Fatalf("the list shows %d pages", shown)
	}
}

// A page whose title shows nothing is read once like any other, and does not
// take the time of the pages after it.
func TestAPageWithoutAVisibleTitleIsReadOnce(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.htmlPage(t, id(20), doneTask, object{})
	must(t, f.owner.Create(t.Context(), id(21), f.local, object{"html": doneTask, "meta": object{"title": "\u200e"}}))
	f.lastActivity(t, id(20), 1000)
	f.lastActivity(t, id(21), 5000)
	f.activity.mu.Lock()
	clear(f.activity.pages)
	f.activity.mu.Unlock()
	f.listWithin = time.Nanosecond
	for want := 1; want <= 2; want++ {
		shown, err := f.listed(t.Context(), "")
		must(t, err)
		read := 0
		for _, row := range shown.Pages {
			if len(row.Summary) > 0 {
				read++
			}
		}
		if read != want {
			t.Fatalf("list %d shows %d pages, want %d", want, read, want)
		}
	}
}

// A page whose read hangs costs one list its time. The lists right after it do
// not read that page again, and a later one does.
func TestAPageThatHangsSlowsDownOneList(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	for _, page := range []string{id(20), id(21)} {
		f.htmlPage(t, page, doneTask, object{})
	}
	f.wholeList(t, id(20), id(21))
	dir := t.TempDir()
	reads, program := filepath.Join(dir, "reads"), filepath.Join(dir, "decoder")
	must(t, os.WriteFile(program, fmt.Appendf(nil, "#!/bin/sh\necho read >> '%s'\nexec /bin/sleep 3600\n", reads), 0700))
	hangs, err := pagedecoder.NewOwner(program)
	must(t, err)
	must(t, hangs.SetDeadline(time.Second))
	f.owner.Decoder = hangs
	f.activity.mu.Lock()
	delete(f.activity.pages, id(20))
	f.activity.mu.Unlock()
	f.listWithin = time.Nanosecond
	list := func(want int) {
		t.Helper()
		shown, err := f.listed(t.Context(), "")
		must(t, err)
		for _, row := range shown.Pages {
			if has := len(row.Summary) > 0; row.ID == id(20) && has || row.ID == id(21) && !has {
				t.Errorf("%s: %s", row.ID, row.Summary)
			}
		}
		raw, err := os.ReadFile(reads)
		must(t, err)
		if got := strings.Count(string(raw), "read"); got != want {
			t.Fatalf("the page was read %d times, want %d", got, want)
		}
	}
	list(1)
	list(1)
	list(1)
	f.activity.reading.Lock()
	f.activity.retry = time.Now()
	f.activity.reading.Unlock()
	list(2)
	list(2)
}

// Without a serve nothing is late. A serve that takes the request and does not
// answer is, and so is one that answers with an error.
func TestServedWorkSaysThatTheServeIsLate(t *testing.T) {
	root, err := os.MkdirTemp("", "tmt")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(root) })
	dir := filepath.Join(root, "colab")
	must(t, os.Mkdir(dir, 0700))
	if got, late := ServedWork(t.Context(), root); len(got) != 0 || late {
		t.Fatalf("without a serve: %v %v", got, late)
	}
	silent, err := net.Listen("unix", filepath.Join(dir, "door.sock"))
	must(t, err)
	defer silent.Close()
	must(t, os.Chmod(filepath.Join(dir, "door.sock"), 0600))
	if got, late := ServedWork(t.Context(), root); len(got) != 0 || !late {
		t.Fatalf("beside a silent serve: %v %v", got, late)
	}
	go func() {
		_ = http.Serve(silent, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	}()
	if got, late := ServedWork(t.Context(), root); len(got) != 0 || !late {
		t.Fatalf("beside a serve that fails: %v %v", got, late)
	}
}
