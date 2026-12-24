package pageops

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var (
	// ErrEnded reports an address that does not open its page, or no longer.
	ErrEnded = errors.New("this address no longer opens the page")
	// ErrViewOnly reports a write through an address to view.
	ErrViewOnly = errors.New("this address is for viewing")
	// ErrTooOld reports an edit from a revision that is no longer kept. Whoever
	// makes it reads the page again.
	ErrTooOld = errors.New("the page has moved on too far; read it again")
	// ErrInvalid reports a comment that names nothing on the page, or has no text.
	ErrInvalid = errors.New("the comment does not fit the page")
	// ErrFull reports a page that takes no more.
	ErrFull = errors.New("the page is full")
	// ErrDisk reports a disk that is full or read-only. Nothing was stored.
	ErrDisk = errors.New("the disk of the share service is full or read-only")
)

// Page is a shared page at one moment, with what a guest gets of it.
type Page struct {
	ID       string
	Revision uint64
	colabschema.PageState
	Threads []Thread
}

// Thread is the comments on a block, or on some words in it.
type Thread struct {
	ID       string    `json:"id"`
	Block    string    `json:"block"`
	Quote    string    `json:"quote,omitempty"` // the words, or empty for the whole block
	Resolved bool      `json:"resolved"`
	Comments []Comment `json:"comments"`
}

// Comment is what one person or agent wrote. At is in milliseconds.
type Comment struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
	At     uint64 `json:"at"`
}

// Written is a new comment: an answer in Thread, or the first of a new thread on
// Block, about Quote if it has one. Before and After are the text beside the
// quote, which tell it from the same words elsewhere in the block.
type Written struct {
	Thread               string
	Block                string
	Quote, Before, After string
	Text                 string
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
	// *colabschema.BlockRefused, and a base that is gone is ErrTooOld. It
	// returns the new revision, and what the edit made and did not take.
	Edit(ctx context.Context, base uint64, edit map[string]any) (uint64, colabschema.BlockReceipt, error)
	// Comment stores a new comment. operation is a UUID chosen by the caller and
	// becomes its ID, so the same one again stores nothing more.
	Comment(ctx context.Context, operation string, c Written) error
}
