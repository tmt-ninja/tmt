package colabcmd

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// readRetries is how many more times a read lists the space again after a page
// it was reading changed.
const readRetries = 3

// errPageMoved is a change between a command's listing and its read of a page.
// It never leaves reread.
var errPageMoved = errors.New("the page moved while it was read")

var errPageBusy = errors.New("The page kept changing while it was read. Nothing was changed; it is safe to run the command again.")

// reread runs a read that lists the space and then reads pages, until every
// page is the one listed. The read must print only after its last check.
func reread(ctx context.Context, read func() error) error {
	for attempt := 0; ; attempt++ {
		err := read()
		if !errors.Is(err, errPageMoved) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == readRetries {
			return errPageBusy
		}
	}
}

// pageViews keeps the pages a command has read, so that reading again folds
// only those that changed.
type pageViews map[string]*page.View

// listed reads a page as catalog lists it. errPageMoved means that the page or
// the membership changed since, and the caller lists again. Any other failure
// is the page's own; a view beside it is a page that disagrees with its row.
func (seen pageViews) listed(ctx context.Context, o *page.Owner, catalog *colabstore.Catalog, id string) (*page.View, error) {
	row := listedRow(catalog, id)
	if v := seen[id]; v != nil && v.Revision == row.Revision {
		return v, nil
	}
	v, err := o.Read(ctx, id)
	if err == nil && v.Revision == row.Revision {
		seen[id] = v
		return v, nil
	}
	now, listErr := o.Store.Catalog(ctx, o.Key)
	if listErr != nil {
		return nil, listErr
	}
	// A frozen page has no listed revision and fails here every time, so it is
	// refused at once rather than read again.
	if now.Revision != catalog.Revision || listedRow(now, id).Revision != row.Revision {
		return nil, errPageMoved
	}
	if err != nil {
		return nil, err
	}
	return v, colabstore.ErrConflict
}

func listedRow(catalog *colabstore.Catalog, id string) colabstore.CatalogPage {
	for _, row := range catalog.Pages {
		if row.ID == id {
			return row
		}
	}
	return colabstore.CatalogPage{}
}
