package sharepage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// visit is an address for MCP in use. Its edits are those of one writer, so
// they are made one after the other.
type visit struct {
	s  *Service
	a  colabpage.Address
	in *sync.Mutex
}

// Visit uses an address for MCP.
func (s *Service) Visit(a colabpage.Address) pageops.Visit {
	turn, _ := s.turns.LoadOrStore(a.ID, &sync.Mutex{})
	return &visit{s, a, turn.(*sync.Mutex)}
}

func (v *visit) Edits() bool { return v.a.Edit }

func (v *visit) Read(ctx context.Context) (*pageops.Page, error) {
	if _, err := v.s.StillOpen(ctx, v.a.ID); err != nil {
		return nil, err
	}
	p, err := v.s.Page(ctx, v.a.Page)
	if err != nil {
		return nil, v.refused(ctx, err)
	}
	threads, err := p.Threads(ctx)
	if err != nil {
		return nil, v.refused(ctx, err)
	}
	state, revision := p.View()
	state.HTML, state.Meta = "", colabschema.GuestMeta(state.Meta, state.Blocks)
	out := &pageops.Page{ID: v.a.Page, Revision: revision, PageState: state, Threads: plainThreads(threads)}
	_, err = v.s.StillOpen(ctx, v.a.ID)
	return out, err
}

func plainThreads(threads []colabpage.Thread) []pageops.Thread {
	out := []pageops.Thread{}
	for _, t := range colabpage.GuestThreads(threads) {
		at := t.Anchor.(colabpage.BlockAnchor) // as every thread that a guest gets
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
	if !v.a.Edit {
		return 0, none, pageops.ErrViewOnly
	}
	v.in.Lock()
	defer v.in.Unlock()
	p, err := v.s.Page(ctx, v.a.Page)
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	now := time.Now()
	person := pageowner.WriterOf(p.Handle(), v.a.ID, "mcp")
	sub, joined, err := p.JoinGuest(ctx, v.a.ID, v.a.ID, person, v.a.Name, person, true, uint64(now.UnixMilli()))
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	defer p.Leave(sub)
	change := colabschema.PageChange{Number: joined.Last + 1, Base: base, Ops: []colabschema.PageOp{{Edit: edit}}}
	done, receipt, err := p.Edit(ctx, sub, change, v.s.Attribution(now))
	if err != nil {
		return 0, none, v.refused(ctx, err)
	}
	return done.Revision, receipt, nil
}

// Attribution is what a block says of who changed it: a share service, and when.
func (s *Service) Attribution(now time.Time) map[string]any {
	return map[string]any{"writerId": attributed, "timeMs": json.Number(strconv.FormatInt(now.UnixMilli(), 10))}
}

const attributed = "5a4ed000-0000-4000-8000-000000000000"

func (v *visit) Comment(ctx context.Context, operation string, c pageops.Written) error {
	if !v.a.Edit {
		return pageops.ErrViewOnly
	}
	comment := colabpage.GuestComment{Block: c.Block, Body: c.Text}
	if c.Quote != "" {
		comment.Quote = &colabpage.Quote{Exact: c.Quote, Prefix: c.Before, Suffix: c.After}
	}
	if c.Thread != "" {
		p, err := v.s.Page(ctx, v.a.Page)
		if err != nil {
			return v.refused(ctx, err)
		}
		threads, err := p.Threads(ctx)
		if err != nil {
			return v.refused(ctx, err)
		}
		i := slices.IndexFunc(threads, func(t colabpage.Thread) bool { return t.Id == c.Thread })
		if i < 0 {
			return pageops.ErrInvalid
		}
		comment.Thread = &colabpage.Reference{Writer: threads[i].Writer, Id: c.Thread}
	}
	by := pageowner.Commenter{Address: v.a.ID, Name: v.a.Name}
	if by.Name == "" {
		by.Name = "MCP"
	}
	return v.refused(ctx, v.s.Comment(ctx, v.a.Page, by, operation, comment, time.Now()))
}

// Comment stores somebody's comment on a page, and tells who has it open.
func (s *Service) Comment(ctx context.Context, page string, by pageowner.Commenter, operation string, c colabpage.GuestComment, now time.Time) error {
	p, err := s.Page(ctx, page)
	if err != nil {
		return err
	}
	if err = p.Comment(ctx, by, operation, c, now); err == nil {
		s.host.Commented(page)
	}
	return err
}

// refused says why nothing was stored, in the words of the seam.
func (v *visit) refused(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pageowner.ErrTooOld):
		return pageops.ErrTooOld
	case v.s.host.DiskRefuses(err):
		return pageops.ErrDisk
	case errors.Is(err, colabpage.ErrFull):
		return pageops.ErrFull
	case errors.Is(err, colabpage.ErrDenied):
		if _, e := v.s.StillOpen(ctx, v.a.ID); e != nil {
			return e
		}
		return pageops.ErrViewOnly
	case errors.Is(err, colabmodel.ErrInvalid), errors.Is(err, colabpage.ErrNoThread), errors.Is(err, colabschema.ErrInvalid):
		return errors.Join(pageops.ErrInvalid, err)
	}
	return err
}
