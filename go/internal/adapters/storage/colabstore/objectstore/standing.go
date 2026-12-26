package objectstore

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

func (s *Store) Standing(ctx context.Context, page string) (at colabpage.Standing, err error) {
	at.State = colabpage.None
	err = s.owner(ctx, nil, func(t *tx) error {
		if page != s.id || !t.exists() {
			return nil
		}
		if rows := t.query("SELECT revision FROM page WHERE id=?", page); len(rows) == 1 {
			at = colabpage.Standing{State: colabpage.Live, Revision: t.number(rows[0][0])}
			if t.frozen() {
				at.State = colabpage.Frozen
			}
		} else if len(t.query("SELECT 1 FROM retired WHERE id=?", page)) == 1 {
			at.State = colabpage.Retired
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
		t.query("INSERT OR IGNORE INTO frozen SELECT id,revision FROM page")
		for _, r := range t.query("SELECT revision FROM frozen") {
			revision = t.number(r[0])
		}
		return nil
	})
	return revision, err
}

func (t *tx) frozen() bool { return len(t.query("SELECT 1 FROM frozen")) != 0 }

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
