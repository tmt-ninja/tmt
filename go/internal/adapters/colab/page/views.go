package page

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// A fold keeps the page's whole decrypted state beside its projection, and on
// an old page that is many times the text it shows. These bounds keep the
// pages being worked on, not the whole space.
const (
	retainedPages = 8
	retainedBytes = 32 << 20
)

// views retains the folds of the last pages read, in memory only, the last
// used at the end. A retained fold answers only for a snapshot just read from
// the store whose decoded inputs are all the same: it never stands in for a
// read of the page's current authority, devices or streams.
type views struct {
	mu   sync.Mutex
	held []retained
}

type retained struct {
	page string
	size int
	view *View
}

// Folded returns the page's current view when its fold is retained, and nil
// when the page must be folded. It never runs the decoder, so it needs no
// serialization with other page operations.
func (o *Owner) Folded(ctx context.Context, page string) (*View, error) {
	p, err := o.Store.Snapshot(ctx, o.Key, page)
	if err != nil {
		return nil, err
	}
	if p.Authority.Policy.Deleted {
		o.views.drop(page)
		return nil, ErrInvalid
	}
	return o.views.at(p), nil
}

// at returns the retained fold as a view of p, or nil.
func (c *views) at(p *colabstore.PageSnapshot) *View {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.index(p.Authority.Page)
	if i < 0 || !p.Same(c.held[i].view.snapshot) {
		return nil
	}
	entry := c.held[i]
	c.held = append(slices.Delete(c.held, i, i+1), entry)
	return entry.view.over(p)
}

func (c *views) retain(v *View) {
	p := v.snapshot
	// A frozen page never matches again.
	if p.Frozen {
		return
	}
	size := len(v.batch.Baseline)
	for _, parts := range v.streams {
		for _, updates := range parts {
			for _, raw := range updates {
				size += len(raw)
			}
		}
	}
	// The encrypted streams are read again with every snapshot.
	inputs := *p
	inputs.Streams = nil
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(p.Authority.Page)
	if size > retainedBytes {
		return
	}
	c.held = append(c.held, retained{p.Authority.Page, size, v.over(&inputs)})
	for total := c.total(); len(c.held) > retainedPages || total > retainedBytes; c.held = slices.Delete(c.held, 0, 1) {
		total -= c.held[0].size
	}
}

func (c *views) drop(page string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(page)
}

func (c *views) remove(page string) {
	if i := c.index(page); i >= 0 {
		c.held = slices.Delete(c.held, i, i+1)
	}
}

func (c *views) index(page string) int {
	return slices.IndexFunc(c.held, func(r retained) bool { return r.page == page })
}

func (c *views) total() int {
	n := 0
	for _, r := range c.held {
		n += r.size
	}
	return n
}

// over returns the same fold on another snapshot. Its projection is a copy,
// because callers may change theirs; the decrypted updates are only read.
func (v *View) over(p *colabstore.PageSnapshot) *View {
	out := *v
	out.snapshot = p
	out.Content = object(copied(v.Content))
	out.Own = make(map[string]Object, len(v.Own))
	for id, own := range v.Own {
		out.Own[id] = object(copied(own))
	}
	out.batch.Updates = slices.Clip(v.batch.Updates)
	out.streams = maps.Clone(v.streams)
	return &out
}

func copied(value any) any {
	switch value := value.(type) {
	case Object:
		out := make(Object, len(value))
		for k, e := range value {
			out[k] = copied(e)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, e := range value {
			out[i] = copied(e)
		}
		return out
	}
	return value
}
