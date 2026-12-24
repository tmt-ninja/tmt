package colabpage

import (
	"errors"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var (
	// ErrNoThread reports a comment that names no live block, thread or own
	// comment on the page.
	ErrNoThread = errors.New("COLAB_THREAD_NOT_FOUND")
	// ErrStale reports a change of a comment that is not the newest one.
	ErrStale = errors.New("the comment was changed meanwhile")
	// ErrFull reports a page that holds as many comments as it may.
	ErrFull = errors.New("the page has no room for another comment")
)

// What a shared page holds of comments. Deleted ones count, as their rows stay.
// At home they find room on pages of their own.
const (
	CommentBytes = 16 << 10
	PageComments = 2000
	CommentsText = 2 << 20
)

// Said is a comment on its way to the store: who wrote it, and where the rules
// placed it.
type Said struct {
	Guest  string // whose right to write the store checks
	Writer string // signs it for everybody
	Name   string // what they call themself
	At     uint64
	Placed
}

// Quote is the words in a block that a thread is about.
type Quote struct {
	Exact  string `json:"exact"`
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}

// BlockAnchor is where on the page a thread is.
type BlockAnchor struct {
	Block string `json:"block"`
	Quote *Quote `json:"quote,omitempty"`
}

// Reference names a thread or a comment.
type Reference struct {
	Writer string `json:"writer"`
	Id     string `json:"id"`
}

// Comment is one comment as a browser gets it.
type Comment struct {
	QuestionID  string              `json:"questionId,omitempty"`
	Writer      string              `json:"writer"`
	Id          string              `json:"id"`
	Revision    string              `json:"revision"`
	Sequence    string              `json:"sequence"`
	Deleted     bool                `json:"deleted"`
	Body        string              `json:"body"`
	DeviceName  string              `json:"deviceName"`
	Guest       bool                `json:"guest,omitzero"` // not the owner's words
	Own         bool                `json:"own,omitzero"`   // for whoever asks through an address: theirs
	At          string              `json:"at"`
	Attachments []CommentAttachment `json:"attachments,omitempty"`
}

type CommentAttachment struct {
	Id        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SizeBytes uint64 `json:"sizeBytes"`
}

// Thread is the comments at one place, as a browser gets them.
type Thread struct {
	Writer        string           `json:"writer"`
	Id            string           `json:"id"`
	Revision      string           `json:"revision"`
	Anchor        any              `json:"anchor"`
	Resolved      bool             `json:"resolved"`
	Deleted       bool             `json:"deleted"`
	DeviceName    string           `json:"deviceName"`
	Guest         bool             `json:"guest,omitzero"`
	Own           bool             `json:"own,omitzero"`
	At            string           `json:"at"`
	Comments      []Comment        `json:"comments"`
	Status        map[string]any   `json:"status,omitempty"`
	Notifications []map[string]any `json:"notifications,omitempty"`
}

// ForGuests reports whether a guest sees a thread: those on the page's blocks,
// never Chat, the page's or a topic's.
func (t Thread) ForGuests() bool {
	at, onBlock := t.Anchor.(BlockAnchor)
	return onBlock && !t.Deleted && t.Id != colabschema.TopicChatID(t.Writer, at.Block)
}

// GuestComment is the only thing that a guest writes beside the page: a new
// comment, on a block or in a thread, or a change of one of their own. Whoever
// stores it makes the record, so nothing else can be in it.
type GuestComment struct {
	// Thread is the one it answers. Without it, Block has the new thread, and
	// Quote the words in it.
	Thread *Reference `json:"thread,omitempty"`
	Block  string     `json:"block,omitempty"`
	Quote  *Quote     `json:"quote,omitempty"`
	// Message and Revision name an own comment as it was when it was changed.
	Message  string `json:"message,omitempty"`
	Revision string `json:"revision,omitempty"`
	Delete   bool   `json:"delete,omitempty"`
	Body     string `json:"body,omitempty"`
}

// Placed is a guest's comment that fits the page: what is stored of it.
type Placed struct {
	Opens              *BlockAnchor // the place of a new thread, or nil
	Thread             Reference
	ID                 string
	Revision, Sequence uint64
	Deleted            bool
	Body               string
}

// Place finds where a writer's comment goes on a page with these threads. live
// reports a block that is on the page. ids are a new thread's and a new
// comment's. Sizes are for whoever stores it to check.
func (c GuestComment) Place(threads []Thread, live func(block string) bool, writer string, ids [2]string) (Placed, error) {
	switch {
	case c.Message != "":
		if c.Thread != nil || c.Block != "" || c.Quote != nil || c.Delete != (c.Body == "") {
			return Placed{}, colabmodel.ErrInvalid
		}
		thread, own := GuestOwn(threads, writer, c.Message)
		if own == nil {
			return Placed{}, ErrNoThread
		}
		if own.Revision != c.Revision {
			return Placed{}, ErrStale
		}
		revision, err := strconv.ParseUint(own.Revision, 10, 64)
		if err != nil {
			return Placed{}, err
		}
		sequence, err := strconv.ParseUint(own.Sequence, 10, 64)
		return Placed{Thread: Reference{thread.Writer, thread.Id}, ID: own.Id, Revision: revision + 1, Sequence: sequence, Deleted: c.Delete, Body: c.Body}, err
	case c.Body == "" || c.Delete || c.Revision != "":
		return Placed{}, colabmodel.ErrInvalid
	case c.Thread != nil:
		if c.Block != "" || c.Quote != nil {
			return Placed{}, colabmodel.ErrInvalid
		}
		i := slices.IndexFunc(threads, func(t Thread) bool { return t.Writer == c.Thread.Writer && t.Id == c.Thread.Id })
		if i < 0 || !threads[i].ForGuests() {
			return Placed{}, ErrNoThread
		}
		last := uint64(0)
		for _, m := range threads[i].Comments {
			n, err := strconv.ParseUint(m.Sequence, 10, 64)
			if err != nil {
				return Placed{}, err
			}
			last = max(last, n)
		}
		return Placed{Thread: *c.Thread, ID: ids[1], Revision: 1, Sequence: last + 1, Body: c.Body}, nil
	}
	if !live(c.Block) {
		return Placed{}, ErrNoThread
	}
	return Placed{Opens: &BlockAnchor{c.Block, c.Quote}, Thread: Reference{writer, ids[0]}, ID: ids[1], Revision: 1, Sequence: 1, Body: c.Body}, nil
}

// GuestOwn finds a writer's own comment that is still there, with its thread.
func GuestOwn(threads []Thread, writer, message string) (Thread, *Comment) {
	for _, t := range threads {
		if !t.ForGuests() {
			continue
		}
		for i, m := range t.Comments {
			if m.Writer == writer && m.Id == message && !m.Deleted {
				return t, &t.Comments[i]
			}
		}
	}
	return Thread{}, nil
}

// GuestThreads are a page's comments as a guest gets them: no Chat, no
// attachments, nothing that a deleted one said, and not who was told.
func GuestThreads(threads []Thread) []Thread {
	out := []Thread{}
	for _, t := range threads {
		if !t.ForGuests() {
			continue
		}
		t.Status, t.Notifications = nil, nil
		comments := []Comment{}
		for _, m := range t.Comments {
			m.Attachments = nil
			if m.Deleted {
				m.Body = ""
			}
			comments = append(comments, m)
		}
		t.Comments = comments
		out = append(out, t)
	}
	return out
}
