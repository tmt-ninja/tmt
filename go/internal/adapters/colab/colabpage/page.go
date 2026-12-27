// Package colabpage holds the records exchanged by a page owner and its store.
package colabpage

import (
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const (
	day = 24 * 60 * 60 * 1000

	// KeptFor is how long what left a page can come back, and the longest that
	// anything in the list of changes stays.
	KeptFor = colabschema.PurgeAfterMillis
	// WriterKeptFor is how long a writer's last number is known.
	WriterKeptFor = 30 * day
	// TypingVersion is the time of one person's typing in one block that keeps
	// one earlier version.
	TypingVersion = 10 * 60 * 1000
	// VersionBytes is what one page's earlier versions may take. The oldest go
	// first. Deleted blocks never go for this. A hosted page aims at it and may
	// be over it until its cleanup has run, never by more than as much again.
	VersionBytes = 8 << 20
)

var (
	ErrBehind   = errors.New("the page has newer content in space.db")
	ErrNotOwner = errors.New("another process owns the page")
	ErrDenied   = errors.New("this device may not change the page")
	ErrNoPage   = errors.New("the page store does not have this page")
	// ErrFrozen: whoever shares the page takes it back, so nobody changes it.
	ErrFrozen = errors.New("the page is being taken back")
)

// Standing is how a shared page stands with whoever shares it. It goes from
// staged to live to frozen to retired, and never back.
type Standing struct {
	State    State
	Revision uint64 // of a live or frozen page. A frozen one stays at it
	// Receipt names the request that makes the page, whatever people did since.
	Receipt string
}

type State string

const (
	None    State = "none"   // it was never here
	Staged  State = "staged" // the request that makes it is known, and may still come
	Live    State = "live"
	Frozen  State = "frozen"  // people read it, and nothing on it changes
	Retired State = "retired" // it was here, and its ID never comes back
)

// Handle belongs to one load. Only its store can interpret it. Hash identifies
// retries of a writer's change and must be stable across loads of that page.
type Handle interface{ Hash(change []byte) []byte }

// Page is a loaded page. Loading takes it over: an owner from before can no
// longer save to it.
type Page struct {
	ID       string
	Revision uint64
	Parts    map[string][]byte
	Changes  []Change
	Writers  map[string]Writer
	Devices  map[string]bool
	Left     Left
	Handle
}

// Left counts what is off the page.
type Left struct {
	Blocks, Bytes int  // deleted blocks
	Held          bool // some of them have no end
}

// Change is one entry of the page's last changes.
type Change struct {
	Revision, At uint64
	Value        []byte
}

// Writer is one browser tab. The hash of its last change tells a repeat from
// another change with the same number.
type Writer struct {
	Device   string
	Number   uint64
	Revision uint64
	Hash     []byte
}

// Who made a change. The name is only to show, and may be empty. Guest is what
// lets a guest bring back what they deleted.
type Who struct {
	Name  string `json:"name"`
	Agent bool   `json:"agent,omitempty"`
	Guest string `json:"guest,omitempty"` // for a guest of the page, the writer of their comments
}

// Trashed is a deleted block, and who deleted it.
type Trashed struct {
	colabschema.HiddenBlock
	Value []byte
	Who   Who
}

// Version is a block as it was before the change of Revision, which Who made.
// Typing names the person, so that only one is kept for a while of it.
type Version struct {
	ID       string
	Revision uint64
	At       uint64
	Person   string
	Value    []byte
	Who      Who
}

// Step is everything that one change stores. A nil value removes the row.
type Step struct {
	Change   Change
	Writer   string // empty for a change that no tab made
	Guest    string // the member, if the writer is a guest's
	From     Writer
	Parts    map[string][]byte
	Trash    map[string]*Trashed
	Versions []Version
	KeepFrom uint64 // earlier changes are dropped
}
