package serve

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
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
	}
	_, err = tx.ExecContext(t.Context(), "UPDATE owner_state SET revision=?,hash=?", fmt.Sprintf("%020d", head.Revision), head.Hash[:])
	must(t, err)
	must(t, tx.Commit())
}

func (f *fixture) counts(t *testing.T) (live, known int, revision string) {
	t.Helper()
	c, err := f.Catalog(t.Context())
	must(t, err)
	return len(c.Pages), len(c.All), c.Revision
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

	// What one list reads stays bounded, and creation stops there too.
	f.seedPages(t, 1<<21, 4000-1101)
	if _, known, _ := f.counts(t); known != 4000 {
		t.Fatal(known)
	}
	// At both limits: deleting cannot be undone and would not help, so no advice to do it.
	if err := f.tryCreate(t, 2); !errors.Is(err, colabstore.ErrSpaceUsedUp) || errors.Is(err, colabstore.ErrSpaceFull) {
		t.Fatal(err)
	}
	f.managePage(t, id(1<<20), "page.delete", object{"pageId": id(1 << 20)})
	f.seedPages(t, 1<<22, 1)
	if _, err := f.Catalog(t.Context()); !errors.Is(err, colabstore.ErrCapacity) {
		t.Fatal(fmt.Errorf("a list past its bound: %w", err))
	}
	if err := f.owner.Store.AdmitPages(t.Context(), f.owner.Key, 1); !errors.Is(err, colabstore.ErrSpaceUsedUp) {
		t.Fatal(err)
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

// Deleting pages makes no room once a space has had as many as a list may read,
// so the refusal must not advise it.
func TestSpaceThatHasHadItsLastPageSaysSo(t *testing.T) {
	for _, target := range []error{colabstore.ErrSpaceUsedUp, colabstore.ErrSpaceFull} {
		if !errors.Is(target, colabstore.ErrCapacity) || contentCode(target) == "COLAB_CAPACITY" {
			t.Fatal(target, contentCode(target))
		}
	}
	f := start(t)
	f.create(t)
	f.managePage(t, id(2), "page.create", object{"pageId": id(2), "title": "Short", "source": ""})
	f.managePage(t, id(2), "page.delete", object{"pageId": id(2)})
	f.seedPages(t, 1<<20, 3998)
	f.deleteSeeded(t, 1<<20, 3000)
	err := f.tryCreate(t, 3)
	if !errors.Is(err, colabstore.ErrSpaceUsedUp) || errors.Is(err, colabstore.ErrSpaceFull) {
		t.Fatal(err)
	}
}
