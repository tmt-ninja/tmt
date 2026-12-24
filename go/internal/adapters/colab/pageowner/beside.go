package pageowner

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
)

// Beside keeps what a shared page has besides its text, where no space.db does.
// A handle is good for as long as it is for Store. Each implementation runs
// storetest.RunBeside.
type Beside interface {
	// Threads are the page's comments, the oldest thread first and each in the
	// order of its numbers. A deleted comment has no body.
	Threads(ctx context.Context, p *colabpage.Page) ([]colabpage.Thread, error)
	// Say stores one comment, and its thread if it opens one, or nothing. In the
	// same transaction it returns ErrDenied to a guest who may not write now,
	// ErrStale if the comment or its number is not the next one, ErrNoThread if
	// the thread is missing and ErrFull at a limit.
	Say(ctx context.Context, p *colabpage.Page, said colabpage.Said) error
}
