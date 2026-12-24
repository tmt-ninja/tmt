// Package share is the seam between the door of the share service and the
// operations on a page. See share-service-v1.md.
package share

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var (
	// ErrEnded reports an address that does not open its page, or no longer.
	ErrEnded = errors.New("this address no longer opens the page")
	// ErrViewOnly reports a write through an address to view.
	ErrViewOnly = errors.New("this address is for viewing")
)

// Page is a shared page at one moment, with what a guest gets of it.
type Page struct {
	ID       string
	Revision uint64
	colabschema.PageState
	Threads []page.Thread
	Replies []page.GuestReply
}

// Visit is one address in use. It reaches one page and nothing else. Every call
// checks the address again and returns ErrEnded once it has ended. A write is
// on the disk when it returns.
type Visit interface {
	// Edits reports whether the address may write.
	Edits() bool
	Read(ctx context.Context) (*Page, error)
	// Edit makes one structured edit, as colabschema.PageOp has it, on the page
	// as it was at revision base. What the rules refuse is a
	// *colabschema.BlockRefused. It returns the new revision, and what the edit
	// made and did not take.
	Edit(ctx context.Context, base uint64, edit map[string]any) (uint64, colabschema.BlockReceipt, error)
	// Comment stores one comment. operation is a UUID chosen by the caller; it
	// becomes the ID of a new comment, and again it stores nothing more.
	Comment(ctx context.Context, operation string, c page.GuestComment) error
}
