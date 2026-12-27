package page

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// rows is every row of the space's database, by its table.
func (f *fixture) rows(t *testing.T) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?mode=ro")
	check(t, err)
	defer db.Close()
	list := func(query string) (out []string) {
		found, err := db.Query(query)
		check(t, err)
		defer found.Close()
		columns, err := found.Columns()
		check(t, err)
		for found.Next() {
			row, to := make([]any, len(columns)), make([]any, len(columns))
			for i := range row {
				to[i] = &row[i]
			}
			check(t, found.Scan(to...))
			for i, value := range row {
				if raw, ok := value.([]byte); ok {
					row[i] = string(raw)
				}
			}
			out = append(out, fmt.Sprintf("%q", row))
		}
		check(t, found.Err())
		slices.Sort(out)
		return
	}
	tables := map[string][]string{}
	for _, quoted := range list("SELECT name FROM sqlite_master WHERE type='table'") {
		name := strings.Trim(quoted, `[]"`)
		tables[name] = list(`SELECT * FROM "` + name + `"`)
	}
	return tables
}

// changed names the tables with other rows than before: "+" for each new row, "-" for each lost one.
func changed(before, after map[string][]string) map[string]string {
	out := map[string]string{}
	for name := range after {
		for _, row := range after[name] {
			if !slices.Contains(before[name], row) {
				out[name] += "+"
			}
		}
		for _, row := range before[name] {
			if !slices.Contains(after[name], row) {
				out[name] += "-"
			}
		}
	}
	return out
}

// Without an edit of another page, a change of policy writes its statement, its
// receipt and what is the page's own. Another page is there and has no part in it.
func TestATransitionAloneWritesOnlyItsOwnRows(t *testing.T) {
	b := newBoard(t)
	b.read(t)
	b.fixture.read(t)
	// The space's head moves with each statement.
	statement := map[string]string{"membership_log": "+", "owner_state": "+-", "owner_operations": "+"}
	for _, step := range []struct {
		action string
		body   Object
		more   map[string]string
	}{
		{"page.archive", nil, nil},
		{"page.unarchive", nil, nil},
		{"retention.set", Object{"days": 3}, nil},
		{"page.delete", nil, map[string]string{"page_deletions": "+", "page_views": "-"}},
	} {
		var by *colabstore.DeleteActor
		if step.action == "page.delete" {
			by = &colabstore.DeleteActor{Kind: "cli"}
		}
		v, before := b.read(t), b.rows(t)
		_, err := b.Transition(t.Context(), v, b.next(), step.action, step.body, by)
		check(t, err)
		want := maps.Clone(statement)
		maps.Copy(want, step.more)
		after := b.rows(t)
		if got := changed(before, after); !maps.Equal(got, want) {
			t.Errorf("%s changed %v, not %v", step.action, got, want)
		}
		for _, row := range before["page_views"] {
			if !slices.Contains(after["page_views"], row) && !strings.Contains(row, b.page) {
				t.Errorf("%s dropped another page's copy", step.action)
			}
		}
	}
}

func TestADeletionIsUndoneWithTheEditThatIsRefused(t *testing.T) {
	b := newBoard(t)
	remove := func(with ...*Publication) error {
		_, err := b.Transition(t.Context(), b.read(t), b.next(), "page.delete", nil, &colabstore.DeleteActor{Kind: "cli"}, with...)
		return err
	}
	prepare := func(text string) *Publication {
		t.Helper()
		p, err := b.PrepareContent(t.Context(), b.fixture.read(t), b.local, b.next(), colabdecoder.ContentEdit{Source: text})
		check(t, err)
		return p
	}
	good, late := prepare("good"), prepare("late")
	b.write(t, b.local, 900, "in between", nil)
	b.read(t)
	b.fixture.read(t)
	before := b.rows(t)
	if err := remove(late); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal(err)
	}
	fresh := prepare("fresh")
	// A good edit before the refused one is undone with it.
	if err := remove(fresh, good); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal(err)
	}
	if got := changed(before, b.rows(t)); len(got) != 0 {
		t.Fatal("a refused deletion changed ", got)
	}
	if _, err := b.Transition(t.Context(), b.read(t), b.next(), "page.archive", nil, nil, fresh); !errors.Is(err, ErrInvalid) {
		t.Fatal("only a deletion takes edits with it", err)
	}
	check(t, remove(fresh))
	if html := b.fixture.read(t).Content["html"]; html != "fresh" {
		t.Fatal(html)
	}
	if _, err := b.Read(t.Context(), b.page); err == nil {
		t.Fatal("the page is still there")
	}
}
