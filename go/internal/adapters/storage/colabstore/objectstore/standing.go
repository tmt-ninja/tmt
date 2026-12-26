package objectstore

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

func (s *Store) Standing(ctx context.Context, page string) (at colabpage.Standing, err error) {
	at.State = colabpage.None
	err = s.owner(ctx, nil, func(t *tx) error {
		if page == s.id {
			at = t.standing()
		}
		return nil
	})
	return at, err
}

func (t *tx) standing() (at colabpage.Standing) {
	at.State = colabpage.None
	if !t.exists() {
		return at
	}
	if len(t.query("SELECT 1 FROM retired")) != 0 {
		at.State = colabpage.Retired
		return at
	}
	for _, r := range t.query("SELECT receipt FROM standing") {
		at.State, at.Receipt = colabpage.Staged, r[0]
	}
	for _, r := range t.query("SELECT revision FROM page") {
		at.State, at.Revision = colabpage.Live, t.number(r[0])
		if t.frozen() {
			at.State = colabpage.Frozen
		}
	}
	return at
}

// Stage notes a page that will come. See pageowner.Beside.
func (s *Store) Stage(ctx context.Context, page, receipt string) (at colabpage.Standing, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if page != s.id || receipt == "" {
			return colabpage.ErrDenied
		}
		if at = t.standing(); at.State == colabpage.None {
			t.query(schema)
			t.query("INSERT INTO standing VALUES(?,?,NULL)", page, receipt)
			at = colabpage.Standing{State: colabpage.Staged, Receipt: receipt}
		}
		if at.Receipt != receipt {
			return colabpage.ErrPageTaken
		}
		return nil
	})
	return at, err
}

// Freeze stops every change by a guest. See pageowner.Beside.
func (s *Store) Freeze(ctx context.Context, page string) (revision uint64, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if page != s.id || !t.exists() || len(t.query("SELECT 1 FROM page WHERE id=?", page)) != 1 {
			return colabpage.ErrNoPage
		}
		// A page from before it had a state has no row, and no receipt.
		t.query("INSERT INTO standing SELECT id,'',revision FROM page WHERE true ON CONFLICT(id) DO UPDATE SET frozen=coalesce(frozen,excluded.frozen)")
		for _, r := range t.query("SELECT frozen FROM standing") {
			revision = t.number(r[0])
		}
		return nil
	})
	return revision, err
}

func (t *tx) frozen() bool {
	return len(t.query("SELECT 1 FROM standing WHERE frozen IS NOT NULL")) != 0
}

// guestMay refuses a guest who may not change the page now, and says so if it
// is only because the page is frozen.
func (t *tx) guestMay(device, guest string) error {
	if !t.may(device, guest) {
		return colabpage.ErrDenied
	}
	if guest != "" && t.frozen() {
		return colabpage.ErrFrozen
	}
	return nil
}
