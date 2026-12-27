package objectstore

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

func (s *Store) Standing(ctx context.Context, page string) (at pagerecord.Standing, err error) {
	at.State = pagerecord.None
	err = s.owner(ctx, nil, func(t *tx) error {
		if page == s.id {
			at = t.standing()
		}
		return nil
	})
	return at, err
}

func (t *tx) standing() (at pagerecord.Standing) {
	at.State = pagerecord.None
	if !t.exists() {
		return at
	}
	if len(t.query("SELECT 1 FROM retired")) != 0 {
		at.State = pagerecord.Retired
		return at
	}
	for _, r := range t.query("SELECT receipt FROM standing") {
		at.State, at.Receipt = pagerecord.Staged, r[0]
	}
	for _, r := range t.query("SELECT revision FROM page") {
		at.State, at.Revision = pagerecord.Live, t.number(r[0])
		if t.frozen() {
			at.State = pagerecord.Frozen
		}
	}
	return at
}

// Stage notes a page that will come. See pageowner.Beside.
func (s *Store) Stage(ctx context.Context, page, receipt string) (at pagerecord.Standing, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if page != s.id || receipt == "" {
			return pagerecord.ErrDenied
		}
		if at = t.standing(); at.State == pagerecord.None {
			t.query(schema)
			t.query("INSERT INTO standing VALUES(?,?,NULL)", page, receipt)
			at = pagerecord.Standing{State: pagerecord.Staged, Receipt: receipt}
		}
		if at.Receipt != receipt {
			return pagerecord.ErrPageTaken
		}
		return nil
	})
	return at, err
}

// Freeze stops every change by a guest. See pageowner.Beside.
func (s *Store) Freeze(ctx context.Context, page string) (revision uint64, err error) {
	err = s.owner(ctx, nil, func(t *tx) error {
		if page != s.id || !t.exists() || len(t.query("SELECT 1 FROM page WHERE id=?", page)) != 1 {
			return pagerecord.ErrNoPage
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
		return pagerecord.ErrDenied
	}
	if guest != "" && t.frozen() {
		return pagerecord.ErrFrozen
	}
	return nil
}
