package serve

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// readingSpace is a stopped space with two pages.
func readingSpace(t *testing.T) (root, exe string, exec func(string, ...any)) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "cr-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(root)) })
	exe, err = os.Executable()
	must(t, err)
	for n := 1; n <= 2; n++ {
		_, _, err = Manage(t.Context(), root, exe, Management{Page: id(n), ID: id(30 + n), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(n), Title: "Page", Source: "first"}))})
		must(t, err)
	}
	return root, exe, func(query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(root, "colab", "space.db")+"?mode=rw")
		must(t, err)
		_, err = db.Exec(query, args...)
		must(t, errors.Join(err, db.Close()))
	}
}

// touch is a commit of another connection that changes one page's revision.
const touch = "INSERT INTO streams(page,epoch,stream) VALUES (?,'1',?)"

func TestReadSpaceStartsAgainOnlyForAChange(t *testing.T) {
	root, exe, exec := readingSpace(t)
	rounds := 0
	must(t, ReadSpace(t.Context(), root, exe, func(r *Reading) error {
		rounds++
		first, err := r.Read(t.Context(), id(1))
		if err != nil {
			return err
		}
		exec(touch, id(2), id(40+rounds))
		// The page read too late for the first catalog fits the second, so a
		// change in every round does not keep the read from ending.
		second, err := r.Read(t.Context(), id(2))
		if (err != nil) != (rounds == 1) || r.Moved() != (err != nil) {
			t.Fatal(rounds, r.Moved(), err)
		}
		if err != nil {
			return err
		}
		for _, row := range r.Catalog.Pages {
			if v := map[string]*page.View{id(1): first, id(2): second}[row.ID]; v.Revision != row.Revision {
				t.Fatal("a page beside a catalog of another state")
			}
		}
		return nil
	}))
	if rounds != 2 {
		t.Fatal(rounds)
	}

	// A new page moves the membership head, and no page that is read here.
	rounds = 0
	must(t, ReadSpace(t.Context(), root, exe, func(r *Reading) error {
		if rounds++; rounds == 1 {
			_, _, err := Manage(t.Context(), root, exe, Management{Page: id(3), ID: id(33), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(3), Title: "Page", Source: "first"}))})
			must(t, err)
		}
		v, err := r.Read(t.Context(), id(1))
		must(t, err)
		_, head := v.ReadHead()
		if (head.Revision == r.Catalog.Revision) != (rounds == 2) {
			t.Fatal(rounds, head, r.Catalog.Revision)
		}
		if rounds == 1 {
			return r.Again(t.Context(), id(1))
		}
		return nil
	}))

	// The page is gone: the next round says so.
	rounds = 0
	err := ReadSpace(t.Context(), root, exe, func(r *Reading) error {
		if rounds++; rounds == 1 {
			_, _, err := Manage(t.Context(), root, exe, Management{Page: id(2), ID: id(50), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(2)}))})
			must(t, err)
		}
		_, err := r.Read(t.Context(), id(2))
		return err
	})
	if !errors.Is(err, errPageDeleted) || rounds != 2 {
		t.Fatal(rounds, err)
	}
}

func TestReadSpaceEndsUnderConstantWriting(t *testing.T) {
	root, exe, exec := readingSpace(t)
	budget := readBudget
	defer func() { readBudget = budget }()
	readBudget = 0
	rounds := 0
	err := ReadSpace(t.Context(), root, exe, func(r *Reading) error {
		rounds++
		exec(touch, id(1), id(40+rounds))
		_, err := r.Read(t.Context(), id(1))
		return err
	})
	if !errors.Is(err, ErrSpaceMoving) || errors.Is(err, colabstore.ErrConflict) || rounds != 1 {
		t.Fatal(rounds, err)
	}
}

func TestReadSpaceReportsDamageAtOnce(t *testing.T) {
	root, exe, exec := readingSpace(t)
	read := func() (err error, rounds int) {
		err = ReadSpace(t.Context(), root, exe, func(r *Reading) error {
			rounds++
			exec(touch, id(2), id(60+rounds)) // another page never hides it
			_, err := r.Read(t.Context(), id(1))
			return err
		})
		exec("DELETE FROM streams WHERE page=? AND stream=?", id(2), id(61))
		return err, rounds
	}
	exec("UPDATE streams SET frozen=1 WHERE page=?", id(1))
	if err, rounds := read(); err != nil || rounds != 1 {
		t.Fatal("a frozen page still reads", rounds, err)
	}
	exec("UPDATE streams SET frozen=0 WHERE page=?", id(1))
	exec("UPDATE receipts SET digest=zeroblob(32), hash=zeroblob(32) WHERE page=?", id(1))
	exec("UPDATE checkpoints SET digest=zeroblob(32), hash=zeroblob(32) WHERE page=?", id(1))
	if err, rounds := read(); !errors.Is(err, colabstore.ErrInvalid) || rounds != 1 {
		t.Fatal("damage", rounds, err)
	}
}
