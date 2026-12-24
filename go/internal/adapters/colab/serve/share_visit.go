package serve

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// visit is an address for MCP in use. Its edits are those of one writer, so
// they are made one after the other.
type visit struct {
	h  *ShareService
	a  pagestore.Address
	in *sync.Mutex
}

func (h *ShareService) visit(a pagestore.Address) pageops.Visit {
	turn, _ := h.turns.LoadOrStore(a.ID, &sync.Mutex{})
	return &visit{h, a, turn.(*sync.Mutex)}
}

func (v *visit) Edits() bool { return v.a.Edit }

func (v *visit) Read(ctx context.Context) (*pageops.Page, error) {
	if _, err := v.h.stillOpen(ctx, v.a.ID); err != nil {
		return nil, err
	}
	// Reading brings the page's owner to what space.db has.
	view, err := v.h.readForGuest(ctx, v.a.Page)
	if err != nil {
		return nil, v.refused(ctx, err)
	}
	owner, err := v.h.owner.Pages.Open(ctx, v.a.Page, time.Now())
	if err != nil {
		return nil, v.refused(ctx, err)
	}
	state, revision := owner.View()
	state.HTML, state.Meta = "", colabschema.GuestMeta(state.Meta, state.Blocks)
	out := &pageops.Page{ID: v.a.Page, Revision: revision, PageState: state, Threads: plainThreads(view.Conversations())}
	_, err = v.h.stillOpen(ctx, v.a.ID)
	return out, err
}

func plainThreads(c page.Conversations) []pageops.Thread {
	out := []pageops.Thread{}
	for _, t := range c.GuestThreads() {
		at := t.Anchor.(page.BlockAnchor) // as every thread that a guest gets
		thread := pageops.Thread{ID: t.Id, Block: at.Block, Resolved: t.Resolved}
		if at.Quote != nil {
			thread.Quote = at.Quote.Exact
		}
		for _, m := range t.Comments {
			if m.Deleted {
				continue
			}
			when, _ := strconv.ParseUint(m.At, 10, 64)
			thread.Comments = append(thread.Comments, pageops.Comment{ID: m.Id, Author: m.DeviceName, Text: m.Body, At: when})
		}
		out = append(out, thread)
	}
	return out
}

func (v *visit) Edit(ctx context.Context, base uint64, edit map[string]any) (uint64, colabschema.BlockReceipt, error) {
	var none colabschema.BlockReceipt
	s := v.h.Server
	if !v.a.Edit {
		return 0, none, pageops.ErrViewOnly
	}
	if !s.admit() {
		return 0, none, ErrUnavailable
	}
	defer s.admitted.Done()
	v.in.Lock()
	defer v.in.Unlock()
	if _, err := s.readForGuest(ctx, v.a.Page); err != nil {
		return 0, none, v.refused(ctx, err)
	}
	now := time.Now()
	owner, err := s.owner.Pages.Open(ctx, v.a.Page, now)
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	person := signerOf(v.a.ID, "mcp")
	sub, joined, err := owner.JoinGuest(ctx, v.a.ID, v.a.ID, person, v.a.Name, person, true, uint64(now.UnixMilli()))
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	defer owner.Leave(sub)
	change := colabschema.PageChange{Number: joined.Last + 1, Base: base, Ops: []colabschema.PageOp{{Edit: edit}}}
	done, receipt, err := owner.Edit(ctx, sub, change, s.attribution())
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	return done.Revision, receipt, nil
}

func (v *visit) Comment(ctx context.Context, operation string, c pageops.Written) error {
	s := v.h.Server
	if !v.a.Edit {
		return pageops.ErrViewOnly
	}
	if !s.admit() {
		return ErrUnavailable
	}
	defer s.admitted.Done()
	comment := page.GuestComment{Block: c.Block, Body: c.Text}
	if c.Quote != "" {
		comment.Quote = &page.Quote{Exact: c.Quote, Prefix: c.Before, Suffix: c.After}
	}
	if c.Thread != "" {
		view, err := s.readForGuest(ctx, v.a.Page)
		if err != nil {
			return v.refused(ctx, err)
		}
		threads := view.Conversations().GuestThreads()
		i := slices.IndexFunc(threads, func(t page.Thread) bool { return t.Id == c.Thread })
		if i < 0 {
			return pageops.ErrInvalid
		}
		comment.Thread = &page.Reference{Writer: threads[i].Writer, Id: c.Thread}
	}
	who := v.h.visitorOf(v.a, "")
	who.signer = v.a.ID
	name := v.a.Name
	if name == "" {
		name = "MCP"
	}
	return v.refused(ctx, s.guestComment(ctx, who, name, operation, comment))
}

// refused says why nothing was stored, in the words of the seam.
func (v *visit) refused(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pageowner.ErrTooOld):
		return pageops.ErrTooOld
	case colabstore.DiskRefuses(err):
		return pageops.ErrDisk
	case errors.Is(err, colabstore.ErrCapacity):
		return pageops.ErrFull
	case errors.Is(err, colabstore.ErrDenied), errors.Is(err, colabpage.ErrDenied):
		if _, e := v.h.stillOpen(ctx, v.a.ID); e != nil {
			return e
		}
		return pageops.ErrViewOnly
	case errors.Is(err, page.ErrInvalid), errors.Is(err, page.ErrThreadNotFound), errors.Is(err, colabschema.ErrInvalid):
		return errors.Join(pageops.ErrInvalid, err)
	}
	return err
}
