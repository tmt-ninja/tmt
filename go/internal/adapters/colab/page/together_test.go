package page

import (
	"errors"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// reader opens the fixture's space a second time, as a command beside a serve.
func (f *fixture) reader(t *testing.T) *Owner {
	t.Helper()
	store, err := colabstore.Read(t.Context(), f.root)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	return &Owner{Store: store, Key: f.Key, Decoder: f.restarted(t).Decoder}
}

func (f *fixture) page(t *testing.T, n int, text string) {
	t.Helper()
	check(t, f.Create(t.Context(), id(n), f.other, Object{"html": text, "meta": Object{"title": text, "originalAuthor": "creator", "publisherAgent": "creator"}}))
}

func (f *fixture) edit(t *testing.T, page, operation int, text string) {
	t.Helper()
	v, err := f.Read(t.Context(), id(page))
	check(t, err)
	p, err := f.PrepareContent(t.Context(), v, f.local, id(operation), colabdecoder.ContentEdit{Source: text})
	check(t, err)
	f.commit(t, p, colabstore.New)
}

// Every page and the list are of one moment, although a page read earlier and
// one read later both change on the way.
func TestPagesReadTogetherAreOfOneMoment(t *testing.T) {
	f := setup(t)
	f.page(t, 3, "second")
	got := map[string]*View{}
	calls := 0
	measured := ""
	c, err := f.reader(t).ReadTogether(t.Context(), func(*colabstore.Catalog) ([]string, error) {
		return []string{id(1), id(3)}, nil
	}, func(page string, v *View, err error) error {
		if err != nil {
			return err
		}
		if calls++; calls == 1 {
			f.edit(t, 1, 20, "first, later")
			f.edit(t, 3, 21, "second, later")
		}
		got[page] = v
		return nil
	}, func(r *colabstore.Reading, c *colabstore.Catalog) error {
		p, err := r.Snapshot(t.Context(), id(1))
		if err == nil {
			measured = p.Revision
		}
		return err
	})
	check(t, err)
	for _, row := range c.Pages {
		if v := got[row.ID]; v == nil || v.Revision != row.Revision {
			t.Errorf("%s is of another moment than the list", row.ID)
		}
	}
	if got[id(1)].Content["html"] != "first, later" || got[id(3)].Content["html"] != "second, later" || measured != got[id(1)].Revision {
		t.Error("a page is older than the list")
	}
	if calls != 3 { // both pages, and again the one that changed after its read
		t.Errorf("%d page reads", calls)
	}
}

func TestReadingTogetherFollowsALinkAddedMeanwhile(t *testing.T) {
	f := setup(t)
	f.page(t, 3, "second")
	var got []string
	_, err := f.reader(t).ReadTogether(t.Context(), func(*colabstore.Catalog) ([]string, error) {
		if len(got) == 0 {
			return []string{id(1)}, nil
		}
		return []string{id(1), id(3)}, nil
	}, func(page string, _ *View, err error) error {
		got = append(got, page)
		return err
	}, nil)
	check(t, err)
	if !slices.Equal(got, []string{id(1), id(3)}) {
		t.Fatal(got)
	}
}

func TestReadingTogetherEndsWhileAPageChangesAfterEveryRead(t *testing.T) {
	f := setup(t)
	reads := 0
	_, err := f.reader(t).ReadTogether(t.Context(), func(*colabstore.Catalog) ([]string, error) {
		return []string{id(1)}, nil
	}, func(_ string, _ *View, err error) error {
		reads++
		f.edit(t, 1, 20+reads, string(rune('a'+reads)))
		return err
	}, nil)
	check(t, err)
	if reads != 2 {
		t.Fatalf("%d reads", reads)
	}
}

func TestReadingTogetherGivesUpWhenEveryReadNamesAnotherPage(t *testing.T) {
	f := setup(t)
	named := []string{id(1)}
	_, err := f.reader(t).ReadTogether(t.Context(), func(*colabstore.Catalog) ([]string, error) {
		return named, nil
	}, func(string, *View, error) error {
		named = append(named, id(100+len(named)))
		return nil
	}, nil)
	if !errors.Is(err, ErrMoving) {
		t.Fatal(err)
	}
}

func TestReadingTogetherReportsDamageAtOnce(t *testing.T) {
	f := setup(t)
	db := f.database(t)
	if _, err := db.Exec("UPDATE receipts SET payload=x'00' WHERE page=?", id(1)); err != nil {
		t.Fatal(err)
	}
	reads := 0
	_, err := f.reader(t).ReadTogether(t.Context(), func(*colabstore.Catalog) ([]string, error) {
		return []string{id(1)}, nil
	}, func(_ string, _ *View, err error) error {
		reads++
		return err
	}, nil)
	if !errors.Is(err, colabstore.ErrInvalid) || errors.Is(err, ErrMoving) || reads != 1 {
		t.Fatal(reads, err)
	}
}
