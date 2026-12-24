package serve

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// seedPages adds pages that hold nothing, as rows alone: a thousand real ones
// take minutes to sign.
func (f *fixture) seedPages(t *testing.T, from, count int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)
	defer tx.Rollback()
	for i := range count {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO pages(page,epoch) VALUES (?,'1')", id(from+i))
		must(t, err)
		_, err = tx.ExecContext(t.Context(), "INSERT INTO epoch_secrets VALUES (?,?,?)", id(from+i), fmt.Sprintf("%020d", 1), make([]byte, 32))
		must(t, err)
	}
	must(t, tx.Commit())
}

// deleteSeeded signs the deletion of seeded pages straight into the log.
func (f *fixture) deleteSeeded(t *testing.T, from, count int) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), "SELECT envelope FROM membership_log ORDER BY revision")
	must(t, err)
	defer rows.Close()
	var log [][]byte
	for rows.Next() {
		var raw []byte
		must(t, rows.Scan(&raw))
		log = append(log, raw)
	}
	must(t, rows.Err())
	member, err := f.owner.Key.ManagementMember()
	must(t, err)
	verified, err := colabmodel.VerifyLog(f.Space(), f.owner.Key.OwnerPublic(), member, log)
	must(t, err)
	head := verified.Head()
	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)
	defer tx.Rollback()
	for i := range count {
		statement, err := f.owner.Key.SignStatement(&head, "page.delete", wire(t, object{"pageId": id(from + i)}))
		must(t, err)
		next, err := statement.VerifyNext(f.Space(), f.owner.Key.OwnerPublic(), &head)
		must(t, err)
		head = next.Head
		raw, err := statement.JSON()
		must(t, err)
		_, err = tx.ExecContext(t.Context(), "INSERT INTO membership_log VALUES (?,?,?)", fmt.Sprintf("%020d", head.Revision), head.Hash[:], raw)
		must(t, err)
		_, err = tx.ExecContext(t.Context(), "INSERT INTO page_deletions VALUES (?,?,1,'device',NULL)", id(from+i), head.Revision)
		must(t, err)
	}
	_, err = tx.ExecContext(t.Context(), "UPDATE owner_state SET revision=?,hash=?", fmt.Sprintf("%020d", head.Revision), head.Hash[:])
	must(t, err)
	must(t, tx.Commit())
}

// counts are the pages the list names and those the space has had.
func (f *fixture) counts(t *testing.T) (live, known int, revision string) {
	t.Helper()
	c, err := f.Catalog(t.Context())
	must(t, err)
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM pages").Scan(&known))
	return len(c.Pages), known, c.Revision
}

// tryCreate asks for a page as the command does and returns its refusal.
func (f *fixture) tryCreate(t *testing.T, page int) error {
	t.Helper()
	payload := encode(wire(t, Create{Page: id(page), Title: "One more", Source: "<p>x</p>"}))
	_, _, err := Manage(t.Context(), f.root, f.exe, Management{Page: id(page), ID: newTestID(t), Operation: "page.create", Payload: payload})
	return err
}

func (f *fixture) mustRefuse(t *testing.T, page int, says string) {
	t.Helper()
	live, known, revision := f.counts(t)
	if err := f.tryCreate(t, page); !errors.Is(err, colabstore.ErrSpaceFull) || !strings.Contains(err.Error(), says) {
		t.Fatalf("page %d with %d live and %d known: %v", page, live, known, err)
	}
	if l, k, r := f.counts(t); l != live || k != known || r != revision {
		t.Fatalf("a refused page was written: %d %d %s, was %d %d %s", l, k, r, live, known, revision)
	}
}

func TestFullSpaceRefusesPagesBeforeWritingAndDeletionMakesRoom(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	for _, n := range []int{2, 3} {
		f.managePage(t, id(n), "page.create", object{"pageId": id(n), "title": "Short", "source": ""})
	}
	f.managePage(t, id(2), "page.delete", object{"pageId": id(2)})
	f.seedPages(t, 1<<20, 996)

	// 998 live pages: a batch of three is refused whole, one of two fits.
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	batch := func(n int, titles ...string) object {
		t.Helper()
		f.send(t, c, "work", object{"operationId": id(n), "action": "subpage.createBatch", "body": object{"titles": titles}})
		return receive(t, c, "workresult")
	}
	_, before, _ := f.counts(t)
	refused := batch(81, "One", "Two", "Three")
	if refused["state"] != "rejected" || refused["code"] != "COLAB_SPACE_FULL" || refused["nextIndex"] != float64(0) || !strings.Contains(refused["message"].(string), "1,000 pages") {
		t.Fatal(refused)
	}
	if _, known, _ := f.counts(t); known != before {
		t.Fatalf("a refused batch made %d pages", known-before)
	}
	f.send(t, c, "work", object{"operationId": id(82), "action": "subpage.createBatch", "body": object{"titles": []string{"One", "Two"}}})
	receive(t, c, "broadcast")
	if made := receive(t, c, "workresult"); made["state"] != "committed" || made["nextIndex"] != float64(2) {
		t.Fatal(made)
	}
	// 1,000 live pages and one deleted: the list opens and every way in is shut.
	if live, known, _ := f.counts(t); live != 1000 || known != 1001 {
		t.Fatal(live, known)
	}
	f.request(t, "GET", "/api/pages", nil, device(t, 4), 200)
	f.mustRefuse(t, 5, "Delete pages you no longer need")
	f.send(t, c, "work", object{"operationId": id(83), "action": "subpage.create", "body": object{"title": "Three"}})
	if single := receive(t, c, "workresult"); single["state"] != "rejected" || single["code"] != "COLAB_SPACE_FULL" {
		t.Fatal(single)
	}
	f.managePage(t, id(3), "page.delete", object{"pageId": id(3)})
	must(t, f.tryCreate(t, 5))
	f.mustRefuse(t, 6, "1,000 pages")
}

// Earlier versions let a space pass the limit and then opened nothing in it.
func TestSpaceOverThePageLimitStillWorks(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.seedPages(t, 1<<20, 1100)
	f.request(t, "GET", "/api/pages", nil, device(t, 4), 200)
	if v, err := f.owner.Read(t.Context(), id(1)); err != nil || v.Content["html"] == "" {
		t.Fatal(err)
	}
	f.mustRefuse(t, 2, "1,000 pages")
	f.managePage(t, id(1), "page.archive", object{"pageId": id(1)})
	f.managePage(t, id(1), "page.unarchive", object{"pageId": id(1)})
	if report, err := backupOf(t, f.root, filepath.Join(t.TempDir(), "backup")); err != nil || report.Pages != 1101 {
		t.Fatal(report, err)
	}
	f.managePage(t, id(1), "page.delete", object{"pageId": id(1)})
	if live, known, _ := f.counts(t); live != 1100 || known != 1101 {
		t.Fatal(live, known)
	}
}

// Two pages asked for at once with room for one: the check and the write are
// one transaction, so exactly one is made.
func TestTwoPagesAtOnceNeverPassTheLimit(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.seedPages(t, 1<<20, 998)
	content, err := f.owner.NewContent(t.Context(), object{"html": "<p>x</p>", "meta": object{"title": "Last"}})
	must(t, err)
	results := make(chan error, 2)
	for _, n := range []int{2, 3} {
		go func() { results <- f.owner.CreateChecked(t.Context(), id(n), f.local, content) }()
	}
	made := 0
	for range 2 {
		if err := <-results; err == nil {
			made++
		} else if !errors.Is(err, colabstore.ErrSpaceFull) {
			t.Fatal(err)
		}
	}
	if live, _, _ := f.counts(t); made != 1 || live != 1000 {
		t.Fatal(made, live)
	}
}

// A space takes new pages for as long as it holds fewer than the limit, however
// many were deleted before, and its list names none of the deleted ones.
func TestASpaceWithThousandsOfDeletedPagesStillTakesNewOnes(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.managePage(t, id(2), "page.create", object{"pageId": id(2), "title": "Short", "source": ""})
	before := f.request(t, "GET", "/api/pages", nil, device(t, 4), 200)
	const deleted = 4100
	f.seedPages(t, 1<<20, deleted)
	f.deleteSeeded(t, 1<<20, deleted)

	after := f.request(t, "GET", "/api/pages", nil, device(t, 4), 200)
	if live, known, _ := f.counts(t); live != 2 || known != deleted+2 {
		t.Fatal(live, known)
	}
	if grew := len(after) - len(before); grew > 100 || bytes.Contains(after, []byte(id(1<<20))) {
		t.Fatalf("the list grew by %d bytes with deleted pages", grew)
	}
	must(t, f.tryCreate(t, 3))
	f.managePage(t, id(2), "page.delete", object{"pageId": id(2)})
	if live, known, _ := f.counts(t); live != 2 || known != deleted+3 {
		t.Fatal(live, known)
	}
	// The deleted pages are read in bounded parts, each one once.
	gone, parts, from := map[string]bool{}, 0, uint64(0)
	for more := true; more; parts++ {
		part, err := f.owner.Store.DeletedPages(t.Context(), f.owner.Key, from)
		must(t, err)
		if len(part.Deleted) > colabstore.MaxDeletedPages {
			t.Fatal(len(part.Deleted))
		}
		for _, page := range part.Deleted {
			if gone[page.PageID] || page.At == nil {
				t.Fatal(page)
			}
			gone[page.PageID] = true
		}
		from, more = colabmodel.Decimal(part.Next, false)
	}
	if len(gone) != deleted+1 || parts != 5 || !gone[id(2)] {
		t.Fatal(len(gone), parts)
	}
	if report, err := backupOf(t, f.root, filepath.Join(t.TempDir(), "backup")); err != nil || report.Pages != 2 {
		t.Fatal(report, err)
	}
}

// An open list hears that a page is gone, and so does one that was cut off
// while it happened and asks again with the token it had.
func TestAnOpenListDropsAPageDeletedMeanwhile(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.seedPages(t, 1<<20, 1)
	before, err := f.Catalog(t.Context())
	must(t, err)
	named := func(body []byte) (ids []string) {
		var list struct {
			ListToken string
			Pages     []struct{ PageID string }
		}
		must(t, json.Unmarshal(body, &list))
		if list.ListToken == before.Token {
			t.Fatal("the list kept its token")
		}
		for _, p := range list.Pages {
			ids = append(ids, p.PageID)
		}
		return ids
	}
	held := make(chan []byte, 1)
	req, err := http.NewRequestWithContext(t.Context(), "GET", "http://localhost/api/pages/after/"+before.Token, nil)
	must(t, err)
	req.Header = device(t, 4)
	go func() {
		var body bytes.Buffer
		if res, err := f.client.Do(req); err == nil {
			_, _ = body.ReadFrom(res.Body)
			res.Body.Close()
		}
		held <- body.Bytes()
	}()
	settle(func() int { return len(f.holds) }, func(n int) bool { return n == 1 })
	f.managePage(t, id(1), "page.delete", object{"pageId": id(1)})
	if ids := named(<-held); !slices.Equal(ids, []string{id(1 << 20)}) {
		t.Fatal("open", ids)
	}
	if ids := named(f.request(t, "GET", "/api/pages/after/"+before.Token, nil, device(t, 4), 200)); !slices.Equal(ids, []string{id(1 << 20)}) {
		t.Fatal("again", ids)
	}
}

// An app loaded before #8678 refuses a list whose pageIds are not exactly its
// pages, in ID order; its reader could then not be told to reload.
func TestAListStaysReadableForAnAppThatWasOpenBefore(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.seedPages(t, 1<<20, 3)
	f.deleteSeeded(t, 1<<20+1, 1)
	must(t, f.owner.Store.SetPinned(t.Context(), id(1<<20+2), true))
	var list struct {
		Pages   []object `json:"pages"`
		PageIDs []object `json:"pageIds"`
	}
	must(t, json.Unmarshal(f.request(t, "GET", "/api/pages", nil, device(t, 4), 200), &list))
	want := []object{}
	for _, n := range []int{1, 1 << 20, 1<<20 + 2} {
		want = append(want, object{"pageId": id(n), "deleted": false})
	}
	if len(list.Pages) != len(want) || !reflect.DeepEqual(list.PageIDs, want) {
		t.Fatal(list.PageIDs)
	}
}

// A short link of a deleted page never names another page: the list says how
// much of an ID is its own, and a lookup still knows the deleted ones.
func TestAShortLinkOfADeletedPageNeverNamesAnotherPage(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	// Seeded IDs differ only at their end; 5 is deleted between 4 and 6.
	f.seedPages(t, 1<<20, 7)
	f.deleteSeeded(t, 1<<20+5, 1)
	f.seedPages(t, 1<<21, 1)
	c, err := f.Catalog(t.Context())
	must(t, err)
	lengths := map[string]int{}
	for _, p := range c.Pages {
		lengths[p.ID] = p.ShortLength
	}
	if lengths[id(1<<20+4)] != 36 || lengths[id(1<<20+6)] != 36 || c.ShortID(id(1<<20+6)) != id(1<<20+6) {
		t.Fatal(lengths)
	}
	if short := c.ShortID(id(1 << 21)); len(short) >= 36 || !strings.HasPrefix(id(1<<21), short) {
		t.Fatal(short)
	}
	read := func(selector string) (named colabstore.NamedPages) {
		t.Helper()
		must(t, json.Unmarshal(f.request(t, "GET", "/api/pages/named/"+selector, nil, device(t, 4), 200), &named))
		return named
	}
	if n := read(id(1<<20 + 5)); len(n.Pages) != 1 || !n.Pages[0].Deleted || n.More {
		t.Fatal(n)
	}
	common := id(1 << 20)[:35]
	if n := read(common); len(n.Pages) != 7 || !n.Pages[5].Deleted || n.Pages[4].Deleted {
		t.Fatal(n)
	}
	if n := read(c.ShortID(id(1 << 21))); len(n.Pages) != 1 || n.Pages[0].ID != id(1<<21) {
		t.Fatal(n)
	}
	for _, selector := range []string{"0000000", "ffffffff", "W-99", "W-9999999999999999999"} {
		if n := read(selector); len(n.Pages) != 0 {
			t.Fatal(selector, n)
		}
	}
	f.seedPages(t, 1<<22, 30)
	if n := read(id(1)[:8]); len(n.Pages) != colabstore.MaxNamedPages || !n.More {
		t.Fatal(len(n.Pages), n.More)
	}
	// The number of a deleted page stays its own.
	number := read(c.Number(id(1)))
	f.managePage(t, id(1), "page.delete", object{"pageId": id(1)})
	if gone := read(c.Number(id(1))); len(number.Pages) != 1 || len(gone.Pages) != 1 || gone.Pages[0] != (colabstore.NamedPage{ID: id(1), Deleted: true}) {
		t.Fatal(number, gone)
	}
	f.request(t, "GET", "/api/pages/named/"+id(1), nil, nil, 403)
}
