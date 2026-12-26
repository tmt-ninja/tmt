package page

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Pages is the page store of a space whose owner runs here.
type Pages struct {
	*pageowner.Set
	Local *pagestore.Store
	// Writer signs what is written back.
	Writer Writer
	// Wrote hears of each write-back, for tabs that still read signed updates.
	Wrote func(*Publication)
	// Shortened hears of a page whose signed history was discarded for room.
	Shortened func(page string)

	// writing lets one write-back go on at a time. All are signed as one stream, so
	// of two at once the second was refused, and with it the command that waited.
	writing sync.Mutex

	mu    sync.Mutex
	moves map[string][]string
	last  map[string]*colabstore.Outcome
}

// LastWritten is the outcome of the page's last write-back since the serve
// started, or nil.
func (p *Pages) LastWritten(page string) *colabstore.Outcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last[page]
}

func (p *Pages) written(page string, out *colabstore.Outcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[string]*colabstore.Outcome{}
	}
	p.last[page] = out
}

// moved notes that only a write-back or combining lies between two revisions
// of a page.
func (p *Pages) moved(page, from, to string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.moves[page]
	if len(list) == 0 || list[len(list)-1] != from {
		list = []string{from}
	}
	if p.moves == nil {
		p.moves = map[string][]string{}
	}
	p.moves[page] = append(list[max(0, len(list)-100):], to)
}

// OnlyTyped reports whether nothing but text from open tabs came to a page
// between two revisions. Combining brings nothing.
func (p *Pages) OnlyTyped(page, from, to string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := p.moves[page]
	return len(list) > 0 && list[len(list)-1] == to && slices.Contains(list, from)
}

// MarkUnwritten and CatchUp make an owner the pageowner.Space of its pages.
func (o *Owner) MarkUnwritten(ctx context.Context, page, content string) error {
	return o.Store.MarkUnwritten(ctx, o.Key, page, content)
}

func (o *Owner) CatchUp(ctx context.Context, page string) error {
	_, err := o.Read(ctx, page)
	return err
}

// ErrNotWrittenBack reports text that so far only the page store has. Nothing
// is lost, and nothing else can change the page's content until it succeeds.
var ErrNotWrittenBack = errors.New("the page's newest text could not be written back")

// WriteBack brings to space.db what so far only the page store has, as one
// ordinary edit of this device. It does nothing for any other page.
func (o *Owner) WriteBack(ctx context.Context, page string) error {
	o.Pages.writing.Lock()
	defer o.Pages.writing.Unlock()
	roomy := false
	for try := 0; ; try++ {
		err := o.writeBack(ctx, page)
		if errors.Is(err, ErrCompressedCapacity) && !roomy {
			roomy = true
			if err = o.shorten(ctx, page); err == nil {
				continue
			}
		}
		// A comment can land between the read and the write.
		if errors.Is(err, errMoved) && try < 5 {
			continue
		}
		if err != nil {
			return fmt.Errorf("%w: page %s: %w", ErrNotWrittenBack, page, err)
		}
		return nil
	}
}

// shorten discards the history that space.db keeps of a page, as a command's
// write does.
func (o *Owner) shorten(ctx context.Context, page string) error {
	v, err := o.readStored(ctx, page)
	if err != nil {
		return err
	}
	err = o.DiscardHistory(ctx, v, o.Pages.Writer, uint64(time.Now().UnixMilli()))
	if errors.Is(err, ErrNoHistory) || errors.Is(err, ErrHistoryBlocked) {
		return ErrCompressedCapacity
	}
	if err == nil && o.Pages.Shortened != nil {
		o.Pages.Shortened(page)
	}
	return err
}

var errMoved = errors.New("the page moved")

func (o *Owner) writeBack(ctx context.Context, page string) error {
	now := time.Now()
	newest, revision, err := o.Pages.Unwritten(ctx, page, now)
	if err != nil || newest == nil {
		return err
	}
	if _, err = o.FreshKey(ctx, page); err != nil {
		return err
	}
	v, err := o.readStored(ctx, page)
	if err != nil {
		return err
	}
	stored, err := pageowner.PageState(v.Content)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(stored, *newest) {
		return o.Pages.WriteBack(page, revision, func(last bool) (string, error) {
			content, err := v.ContentRevision()
			if err != nil || !last {
				return content, err
			}
			err = o.Store.ClearUnwritten(ctx, o.Key, page, content)
			if errors.Is(err, colabpage.ErrBehind) {
				err = errMoved
			}
			return content, err
		})
	}
	// The decoder makes the edit and answers only if the page then reads as
	// this one, so a write-back that would differ is never published.
	p, err := o.PrepareContent(ctx, v, o.Pages.Writer, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Structured: Object{
		"kind": "content", "action": "page.write-back", "body": Object{"html": newest.HTML, "meta": newest.Meta, "blocks": newest.Blocks},
	}})
	if errors.Is(err, colabstore.ErrConflict) {
		return errMoved
	}
	if err != nil {
		return err
	}
	if p == nil {
		return pageowner.ErrDiffers
	}
	err = o.Pages.WriteBack(page, revision, func(last bool) (string, error) {
		raw, content, err := o.Store.PublishWriteBack(ctx, o.Key, p.base, p.job, p.packet, last)
		if err != nil {
			return "", err
		}
		var out colabstore.Outcome
		if err = json.Unmarshal(raw, &out); err != nil {
			return "", err
		}
		switch {
		case out.Status == "committed":
			o.Pages.moved(page, v.Revision, out.Revision)
			o.Pages.written(page, &out)
			return content, nil
		case out.Code == "COLAB_STALE_BASE":
			return "", errMoved
		case out.Code == "COLAB_CAPACITY":
			return "", colabstore.ErrCapacity
		}
		return "", fmt.Errorf("%w: %s", colabstore.ErrConflict, out.Code)
	})
	if err == nil && o.Pages.Wrote != nil {
		o.Pages.Wrote(p)
	}
	return err
}
