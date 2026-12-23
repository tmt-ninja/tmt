package page

import (
	"context"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// ErrMoving reports a read which found another page to include every time.
var ErrMoving = errors.New("The space kept changing while it was read. Nothing was changed, and it is safe to run the command again.")

// togetherRounds is how often ReadTogether follows pages that others name.
// Each round after the first needs a link that somebody added during the last.
const togetherRounds = 8

// Frozen reports a page with conflicting originals in one of its streams.
func (v *View) Frozen() bool { return v.snapshot.Frozen }

// moment tells two states of a page apart. The page's revision leaves out
// statements about other pages, but a view also names the head of the log.
type moment struct{ revision, head string }

// ReadTogether reads a list and pages of it as they were at one moment, while
// others go on writing. pages names what to read, and may use what keep was
// given before. keep takes each page or the reason it cannot be read; its last
// call for a page is the one that counts. within, if any, reads more of the
// same moment, and its last call counts too.
//
// Pages are decoded outside the transaction that fixes the moment, first one
// by one. That transaction then reads only those that changed since. The pages
// come from the signed store: write edits of a page store back before.
func (o *Owner) ReadTogether(ctx context.Context, pages func(*colabstore.Catalog) ([]string, error), keep func(string, *View, error) error, within func(*colabstore.Reading, *colabstore.Catalog) error) (*colabstore.Catalog, error) {
	held := map[string]moment{} // what keep has of each page
	missing := func(c *colabstore.Catalog) (ids []string, listed map[string]moment, err error) {
		ids, err = pages(c)
		listed = make(map[string]moment, len(c.Pages))
		for _, row := range c.Pages {
			listed[row.ID] = moment{row.Revision, c.Revision}
		}
		ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
			at, ok := held[id]
			return ok && at == listed[id]
		})
		return ids, listed, err
	}
	c, err := o.Store.Catalog(ctx, o.Key)
	if err != nil {
		return nil, err
	}
	for tried := map[string]bool{}; ; {
		ids, _, err := missing(c)
		if err != nil {
			return nil, err
		}
		ids = slices.DeleteFunc(ids, func(id string) bool { return tried[id] })
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			tried[id] = true
			v, err := o.readStored(ctx, id)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				continue // it may be gone since; the transaction below decides
			}
			if err := keep(id, v, nil); err != nil {
				return nil, err
			}
			_, head := v.ReadHead()
			held[id] = moment{v.Revision, head.Revision}
		}
	}
	type found struct {
		id       string
		snapshot *colabstore.PageSnapshot
		err      error
	}
	for range togetherRounds {
		var changed []found
		var listed map[string]moment
		err := o.Store.Together(ctx, o.Key, func(r *colabstore.Reading) error {
			var err error
			if c, err = r.Catalog(ctx); err != nil {
				return err
			}
			var ids []string
			if ids, listed, err = missing(c); err != nil {
				return err
			}
			for _, id := range ids {
				p, err := r.Snapshot(ctx, id)
				changed = append(changed, found{id, p, err})
			}
			if within != nil {
				return within(r, c)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		for _, f := range changed {
			var v *View
			if f.err == nil {
				v, f.err = o.foldStored(ctx, f.snapshot)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err := keep(f.id, v, f.err); err != nil {
				return nil, err
			}
			held[f.id] = listed[f.id]
		}
		if ids, _, err := missing(c); err != nil || len(ids) == 0 {
			return c, err
		}
	}
	return nil, ErrMoving
}
