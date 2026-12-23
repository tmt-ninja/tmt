package serve

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// readBudget is how long a read may start again. A round that has begun is
// never cut short.
var readBudget = 10 * time.Second

// ErrSpaceMoving ends a read that found no moment to read one state in.
var ErrSpaceMoving = errors.New("The space kept changing while this command read it. Nothing was changed. Run the same command again.")

var (
	errMoved       = errors.New("the space changed during this read")
	errPageDeleted = errors.New("COLAB_PAGE_DELETED")
)

// Reading is one state of the space: a catalog and the pages it lists, each at
// the revision the catalog names. No store transaction stays open between
// them, so a slow read holds up no writer.
type Reading struct {
	*page.Owner
	Catalog *colabstore.Catalog
	// next is the newer catalog, once this one no longer holds.
	next  *colabstore.Catalog
	pages map[string]listedPage
	views map[string]*page.View
	usage map[string]*colabstore.Usage
}

// listedPage is what a catalog says of a page. A page with a frozen stream has
// no revision.
type listedPage struct {
	known, deleted bool
	revision       string
}

func listedPages(c *colabstore.Catalog) map[string]listedPage {
	pages := make(map[string]listedPage, len(c.All))
	for _, p := range c.All {
		pages[p.ID] = listedPage{known: true, deleted: p.Deleted}
	}
	for _, p := range c.Pages {
		pages[p.ID] = listedPage{known: true, revision: p.Revision}
	}
	return pages
}

// ReadSpace runs read on one state of the space. If a page changed before read
// reached it, read runs again on a newer catalog and only what changed is read
// again. So read must return the error of a Reading once Moved reports true,
// start its result anew each time, and print only after its last read.
func ReadSpace(ctx context.Context, root, exe string, read func(*Reading) error) error {
	return ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		r := &Reading{Owner: o, Catalog: catalog, pages: listedPages(catalog), views: map[string]*page.View{}, usage: map[string]*colabstore.Usage{}}
		for start := time.Now(); ; {
			err := read(r)
			if r.next == nil {
				return err
			}
			if time.Since(start) >= readBudget {
				return ErrSpaceMoving
			}
			r.Catalog, r.pages, r.next = r.next, listedPages(r.next), nil
		}
	})
}

// Moved reports that this state is gone and read has to return.
func (r *Reading) Moved() bool { return r.next != nil }

// Again gives up this state, and the view of a page that no longer fits it.
func (r *Reading) Again(ctx context.Context, id string) error {
	next, err := r.Store.Catalog(ctx, r.Key)
	if err != nil {
		return err
	}
	delete(r.views, id)
	r.next = next
	return errMoved
}

// Read folds a page at the revision the catalog names. The catalog names none
// for a page with a frozen stream, which its caller has to judge.
func (r *Reading) Read(ctx context.Context, id string) (*page.View, error) {
	return readListed(ctx, r, id, r.views, r.Owner.Read, func(v *page.View) string { return v.Revision })
}

// Usage measures a page at the revision the catalog names.
func (r *Reading) Usage(ctx context.Context, id string) (*colabstore.Usage, error) {
	return readListed(ctx, r, id, r.usage, func(ctx context.Context, id string) (*colabstore.Usage, error) {
		return r.Store.Usage(ctx, r.Key, id)
	}, func(u *colabstore.Usage) string { return u.Revision })
}

func readListed[T any](ctx context.Context, r *Reading, id string, kept map[string]T, read func(context.Context, string) (T, error), revision func(T) string) (T, error) {
	var none T
	if r.Moved() {
		return none, errMoved
	}
	want := r.pages[id]
	if want.deleted {
		return none, errPageDeleted
	}
	value, ok := kept[id]
	if ok && want.revision != "" && revision(value) == want.revision {
		return value, nil
	}
	value, err := read(ctx, id)
	whole := err == nil
	if err == nil {
		if want.revision == "" || revision(value) == want.revision {
			kept[id] = value
			return value, nil
		}
		err = fmt.Errorf("%w: page %s is not at its listed revision", colabstore.ErrInvalid, id)
	}
	// Only a change of this page excuses the failure. Otherwise the page is
	// damaged or refused, and reading it again would not help.
	next, failed := r.Store.Catalog(ctx, r.Key)
	if failed != nil || listedPages(next)[id] == want {
		return none, err
	}
	if whole {
		kept[id] = value
	}
	r.next = next
	return none, errMoved
}
