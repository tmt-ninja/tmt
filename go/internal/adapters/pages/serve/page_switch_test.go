package serve

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

// switchSpace is a space whose page store is on or off as its settings say.
type switchSpace struct {
	t         *testing.T
	root, exe string
	s         *Server
}

func newSwitchSpace(t *testing.T) *switchSpace {
	t.Helper()
	was := pageowner.ForTests
	pageowner.ForTests = nil
	t.Cleanup(func() { pageowner.ForTests = was })
	w := &switchSpace{t: t}
	w.root, w.exe = privateRoot(t)
	w.restart()
	t.Cleanup(w.stop)
	return w
}

func (w *switchSpace) stop() {
	w.t.Helper()
	if w.s != nil {
		must(w.t, w.s.release())
		w.s = nil
	}
}

func (w *switchSpace) restart() {
	w.t.Helper()
	w.stop()
	var err error
	w.s, err = openOwner(w.t.Context(), w.root, w.exe, false)
	must(w.t, err)
}

// turn reproduces the previous release's new-pages-only setting.
func (w *switchSpace) turn(on bool) {
	w.t.Helper()
	settings := []byte(`{}`)
	if on {
		_, err := PreparePageStore(w.root)
		must(w.t, err)
		settings = fmt.Appendf(nil, `{"pageStore":%d}`, time.Now().UnixMilli())
	}
	must(w.t, os.WriteFile(filepath.Join(w.root, "colab", "settings.json"), settings, 0o600))
}

func (w *switchSpace) page(n int) string {
	w.t.Helper()
	blocks := object{id(500 + n): object{"type": "paragraph", "parent": "root", "pos": "V", "props": object{}, "text": object{"s": fmt.Sprint("Words ", n), "marks": []any{}}}}
	must(w.t, w.s.owner.Create(w.t.Context(), id(n), w.s.local, object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}))
	w.read(n)
	return id(n)
}

func (w *switchSpace) read(n int) {
	w.t.Helper()
	if text := words(w.t, w.s.owner, id(n)); !strings.Contains(text, fmt.Sprint("Words ", n)) {
		w.t.Fatal(text)
	}
}

func (w *switchSpace) holds(want ...int) {
	w.t.Helper()
	have, err := w.s.owner.Pages.Pages(w.t.Context())
	must(w.t, err)
	ids := []string{}
	for _, n := range want {
		ids = append(ids, id(n))
	}
	if !slices.Equal(have, ids) {
		w.t.Fatalf("the page store has %v and not %v", have, ids)
	}
}

func (w *switchSpace) file(name string) bool {
	_, err := os.Stat(filepath.Join(w.root, "colab", name))
	return !errors.Is(err, os.ErrNotExist)
}

func TestDryRunClassifiesEveryPageWithoutWritingOrPrintingContent(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.page(2)
	must(t, w.s.owner.Create(t.Context(), id(3), w.s.local, object{"html": "secret body", "meta": object{"title": "Private title"}}))
	check := func() *PageCheck {
		t.Helper()
		r, err := CheckPages(t.Context(), w.root, w.exe)
		must(t, err)
		if w.file("pages.db") || w.file("settings.json") || w.file(pageStateName) || r.Pages != 3 {
			t.Fatal("dry run changed state or missed a page", r)
		}
		for _, word := range []string{"Words", "secret body", "Private title", id(1), id(2), id(3)} {
			if strings.Contains(string(wire(t, r)), word) {
				t.Fatal("private page details in report")
			}
		}
		return r
	}
	if r := check(); !r.Ready || r.Kinds["blocks"].Active != 2 || r.Kinds["html"].Active != 1 || len(r.ContentHash) != 64 {
		t.Fatal(r)
	}
	db, err := sql.Open("sqlite", filepath.Join(w.root, "colab", "space.db")+"?mode=rw")
	must(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), "UPDATE receipts SET payload=zeroblob(length(payload)) WHERE page=? AND payload IS NOT NULL", id(1))
	must(t, err)
	if r := check(); r.Ready || r.Kinds["unknown"].Active != 1 || r.Kinds["blocks"].Active != 1 || r.Kinds["html"].Active != 1 || r.Failures["invalid-store-value"].Active != 1 || r.ContentHash != "" {
		t.Fatal(r)
	}
}

func TestAnExistingTrialStaysLimitedUntilTheOwnerOptsIn(t *testing.T) {
	w := newSwitchSpace(t)
	w.page(1)
	w.turn(true)
	w.restart()
	w.read(1)
	w.page(2)
	w.holds(2)
	w.restart() // the page from before stays out, however often it starts
	w.read(1)
	w.read(2)
	w.page(3)
	w.holds(2, 3)

	w.turn(false)
	w.restart()
	if w.s.owner.Pages != nil || !w.file("pages.db") {
		t.Fatal("off, and still open, or its file is gone at once")
	}
	for n := range 3 {
		w.read(n + 1)
	}
	w.page(4)
	w.turn(true) // within the week: what it had comes back
	w.restart()
	w.read(4)
	w.page(5)
	w.holds(2, 3, 5)
}

func TestAnUnusedPageStoreIsRemoved(t *testing.T) {
	w := newSwitchSpace(t)
	w.turn(true)
	w.restart()
	w.page(1)
	w.s.tendPages(t.Context(), time.Now())
	w.turn(false)
	w.restart()
	soon, late := time.Now().Add(keptAfterOff-time.Hour), time.Now().Add(keptAfterOff+time.Hour)
	w.s.endPageStore(t.Context(), soon)
	if !w.file("pages.db") {
		t.Fatal("removed too early")
	}
	// What differed is for the owner to see first.
	w.s.noteState(t.Context(), func(n *PageStoreState) { n.Stopped = &PageStop{AtMS: 1} })
	w.s.endPageStore(t.Context(), late)
	if !w.file("pages.db") {
		t.Fatal("removed although a page differed")
	}
	w.s.noteState(t.Context(), func(n *PageStoreState) { n.Stopped = nil })
	w.s.endPageStore(t.Context(), late)
	if w.file("pages.db") || w.file("pages.db-wal") || w.file(pageStateName) {
		t.Fatal("the unused page store is still there")
	}
	w.read(1)
}

// One page that differs stops new ones at once, and each other page is
// compared. The good ones go on.
func TestADifferenceStopsNewPages(t *testing.T) {
	w := newSwitchSpace(t)
	w.turn(true)
	w.restart()
	for n := range 3 {
		w.page(n + 1)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(w.root, "colab", pagestore.DatabaseName)+"?mode=rw&_pragma=busy_timeout(5000)")
	must(t, err)
	for _, n := range []int{1, 2} {
		_, err = db.ExecContext(t.Context(), "DELETE FROM parts WHERE page=? AND id=?", id(n), id(500+n))
		must(t, err)
	}
	must(t, db.Close())
	if w.s.pageStoreStopped() {
		t.Fatal("stopped before anything was wrong")
	}
	w.read(1) // answered from space.db
	if !w.s.pageStoreStopped() {
		t.Fatal("open tabs do not hear of it")
	}
	w.page(4)
	w.s.compareDue(t.Context())
	stop := ReadPageStoreState(w.root).Stopped
	if stop == nil || !slices.Equal(stop.Differs, []string{id(1), id(2)}) || len(stop.Waiting) > 0 || !stop.Compared {
		t.Fatalf("%+v", stop)
	}
	w.holds(1, 2, 3)
	w.restart()
	for n := range 4 {
		w.read(n + 1)
	}
	w.page(5)
	if p, err := w.s.owner.Pages.Open(t.Context(), id(3), time.Now()); err != nil || p == nil {
		t.Fatal("a good page was stopped too", err)
	}
	if _, err := w.s.owner.Pages.Open(t.Context(), id(1), time.Now()); !errors.Is(err, pageowner.ErrStopped) {
		t.Fatal("the page that differed is in use", err)
	}

	time.Sleep(2 * time.Millisecond) // the switch is a later time than the stop
	w.turn(true)
	w.restart()
	w.page(6)
	for n := range 6 {
		w.read(n + 1)
	}
	w.holds(1, 2, 3, 6)
	if state := ReadPageStoreState(w.root); state.Stopped != nil {
		t.Fatalf("%+v", state.Stopped)
	}
}

// On, and its key is gone: Colab goes on with space.db and says so.
func TestAPageStoreThatDoesNotOpenSaysSo(t *testing.T) {
	w := newSwitchSpace(t)
	w.turn(true)
	w.restart()
	w.page(1)
	key, err := PageStoreKey(w.root)
	must(t, err)
	must(t, os.Rename(key.Path, key.Path+".away"))
	w.restart()
	w.read(1)
	if state := ReadPageStoreState(w.root); !strings.Contains(state.Problem, "is missing") || !w.s.pageStoreStopped() || w.s.owner.Pages != nil {
		t.Fatalf("%+v", state)
	}
	must(t, os.Rename(key.Path+".away", key.Path))
	w.restart()
	w.read(1)
	if state := ReadPageStoreState(w.root); state.Problem != "" || w.s.pageStoreStopped() {
		t.Fatalf("%+v", state)
	}
	w.holds(1)
}

// Text that cannot be written back stops new pages too, and stays readable.
func TestAWriteBackThatFailsStopsNewPages(t *testing.T) {
	w := newSwitchSpace(t)
	w.turn(true)
	w.restart()
	w.page(1)
	w.s.pageProblem(&pageowner.Problem{Page: id(1), Err: context.DeadlineExceeded})
	if state := ReadPageStoreState(w.root); state.Stopped != nil {
		t.Fatal("stopped for something that passes")
	}
	w.s.pageProblem(&pageowner.Problem{Page: id(1), Err: fmt.Errorf("%w: %w", page.ErrNotWrittenBack, pageowner.ErrDiffers)})
	stop := ReadPageStoreState(w.root).Stopped
	if stop == nil || len(stop.Differs) > 0 || !slices.Equal(stop.Waiting, []string{id(1)}) {
		t.Fatalf("%+v", stop)
	}
	w.page(2)
	w.holds(1)
	w.restart()
	if _, err := w.s.owner.Pages.Open(t.Context(), id(1), time.Now()); err != nil {
		t.Fatal("the only copy of the newest text is not in use", err)
	}
}
