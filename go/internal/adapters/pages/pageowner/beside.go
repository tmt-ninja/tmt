package pageowner

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// Beside keeps what a shared page has besides its text, where no space.db does.
// A handle is good for as long as it is for Store. Each implementation runs
// storetest.RunBeside.
type Beside interface {
	// Fresh makes the key of a new page and stores nothing, so that the page's
	// files can be sealed first.
	Fresh(page string) (*pagerecord.Page, error)
	// Publish stores a fresh page with its first addresses, all of it or nothing.
	// hashes are of their secrets. An address or a page whose ID another one has
	// is ErrAddressTaken or ErrPageTaken, also when that page was deleted, or when
	// Stage did not note this receipt before.
	Publish(ctx context.Context, p *pagerecord.Page, at uint64, parts map[string][]byte, hashes [][32]byte, list []pagerecord.Address, receipt string) error
	// Threads are the page's comments, the oldest thread first and each in the
	// order of its numbers. A deleted comment has no body.
	Threads(ctx context.Context, p *pagerecord.Page) ([]pagerecord.Thread, error)
	// Say stores one comment, and its thread if it opens one, or nothing. In the
	// same transaction it returns ErrDenied to a guest who may not write now,
	// ErrStale if the comment or its number is not the next one or a new comment
	// has the ID of any other on the page, a deleted one too, ErrNoThread if the
	// thread is missing and ErrFull at a limit.
	Say(ctx context.Context, p *pagerecord.Page, said pagerecord.Said) error
	// Stage notes that the request with this receipt will publish the page, before
	// anything of it is stored, and tells how the page stands. Again it changes
	// nothing. With another receipt, or once the ID is retired, it is ErrPageTaken.
	Stage(ctx context.Context, page, receipt string) (pagerecord.Standing, error)
	// Standing tells how a page stands, also one that is not here.
	Standing(ctx context.Context, page string) (pagerecord.Standing, error)
	// Freeze stops every change by a guest for good, and returns the page's last
	// revision. A guest's Save, Know and Say, and a new address, are refused from
	// then on with ErrFrozen, in their own transaction. A page that is not here is
	// ErrNoPage, and one that is frozen stays as it is.
	Freeze(ctx context.Context, page string) (revision uint64, err error)
}

// SharedStore keeps pages that live nowhere else. A step of its Save that names
// a guest and no writer is refused with ErrDenied as well, once the guest may
// not write.
type SharedStore interface {
	Store
	Beside
}

// NewSharedSet has the owners of pages that people reach by an address. The
// store is all there is of them.
func NewSharedSet(store SharedStore, report func(error)) *Set {
	s := NewSet(store, nil, nil, report)
	s.beside, s.guestFiles = store, true
	return s
}

// Publish stores a fresh page.
func (s *Set) Publish(ctx context.Context, p *pagerecord.Page, content pageschema.PageState, hashes [][32]byte, list []pagerecord.Address, receipt string, now time.Time) error {
	if s.beside == nil {
		return ErrDenied
	}
	step, err := firstStep(content, uint64(now.UnixMilli()))
	if err != nil {
		return err
	}
	if len(step.Trash) > 0 {
		return ErrInvalid
	}
	return s.beside.Publish(ctx, p, uint64(now.UnixMilli()), step.Parts, hashes, list, receipt)
}

// Commenter is who writes a comment: the address they came through, which gives
// them the right, and the person, whom their browser names.
type Commenter struct{ Address, Person, Name string }

// Handle is what the page's own keys are made from. See pagerecord.Handle.
func (p *Page) Handle() pagerecord.Handle {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.page.Handle
}

// WriterOf names a person's comments for everybody. It takes the page's key, so
// nobody can tell the person from it.
func WriterOf(page pagerecord.Handle, address, person string) string {
	return NamedID(page.Hash([]byte("tmt-colab-share-person-v2:" + address + ":" + person)))
}

// NamedID makes an ID that is always the same for these bytes.
func NamedID(sum []byte) string {
	sum = slices.Clone(sum[:16])
	sum[6], sum[8] = sum[6]&15|64, sum[8]&63|128
	raw := hex.EncodeToString(sum)
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:]
}

// Threads are the page's comments.
func (p *Page) Threads(ctx context.Context) ([]pagerecord.Thread, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.beside == nil {
		return nil, ErrDenied
	}
	return p.beside.Threads(ctx, p.page)
}

// GuestThreads are the comments that a guest gets now: those on the blocks that
// the page shows. The others stay stored, for when their block comes back.
func (p *Page) GuestThreads(ctx context.Context) ([]pagerecord.Thread, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.beside == nil {
		return nil, ErrDenied
	}
	threads, err := p.beside.Threads(ctx, p.page)
	return slices.DeleteFunc(pagerecord.GuestThreads(threads), func(t pagerecord.Thread) bool {
		return p.now.Blocks[t.Anchor.(pagerecord.BlockAnchor).Block] == nil // as every thread that a guest gets
	}), err
}

// Comment stores a comment. operation becomes the ID of a new one, so that the
// same request again adds nothing.
func (p *Page) Comment(ctx context.Context, by Commenter, operation string, c pagerecord.GuestComment, now time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.beside == nil {
		return ErrDenied
	}
	threads, err := p.beside.Threads(ctx, p.page)
	if err != nil {
		return err
	}
	writer := WriterOf(p.page, by.Address, by.Person)
	if c.Message == "" {
		if _, own := pagerecord.GuestOwn(threads, writer, operation); own != nil && own.Body == c.Body {
			return nil
		}
	}
	live := func(id string) bool { return p.now.Blocks[id] != nil }
	placed, err := c.Place(threads, live, writer, [2]string{operation, operation})
	if err != nil {
		return err
	}
	return p.beside.Say(ctx, p.page, pagerecord.Said{Guest: by.Address, Writer: writer, Name: by.Name, At: uint64(now.UnixMilli()), Placed: placed})
}

// FileEntry is a file as a page's list has it.
func FileEntry(file pagemodel.AttachmentDescriptor) (map[string]any, error) {
	raw, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	var entry object
	err = decode(raw, &entry)
	return entry, err
}

// Take removes a page for good.
func (s *Set) Take(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.delete(ctx, id)
}

// ListFile adds a file to the page's list, for an address. Its bytes are stored
// already. The tabs that are open can show it from now on.
func (p *Page) ListFile(ctx context.Context, address string, file pagemodel.AttachmentDescriptor, now time.Time) error {
	entry, err := FileEntry(file)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.beside == nil {
		return ErrDenied
	}
	want := p.now.PageState
	want.Meta = maps.Clone(want.Meta)
	listed, _ := want.Meta["attachments"].([]any)
	want.Meta["attachments"] = append(slices.Clone(listed), entry)
	result := pageschema.ReplaceContent(p.now.PageState, nil, want)
	applied := pageschema.AppliedChange{Revision: p.now.revision + 1, Ops: result.Ops}
	next, step, err := p.now.step(applied, result, nil, nil, maker{}, uint64(now.UnixMilli()))
	if err != nil {
		return err
	}
	step.Guest = address
	if err = p.save(ctx, []*pagerecord.Step{step}, next); err == nil {
		p.tell(applied)
	}
	return err
}
