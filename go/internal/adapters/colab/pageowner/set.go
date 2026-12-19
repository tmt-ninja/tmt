package pageowner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// ForTests turns the page store on and gets everything that goes wrong in it.
// Only tests set it, and archtest holds that. It becomes an owner's setting
// once a backup can name the store's key.
var ForTests func(error)

// ErrDiffers reports a page that the two stores do not hold alike.
var ErrDiffers = errors.New("the page store holds this page differently")

// Set has the owners of a space's pages. In this stage space.db stays the
// truth: the set makes each change again, compares, and answers from what it
// stored.
type Set struct {
	mu      sync.Mutex
	store   *pagestore.Store
	report  func(error)
	pages   map[string]*Page
	used    map[string]time.Time
	stopped map[string]bool
	tended  time.Time
}

func NewSet(store *pagestore.Store, report func(error)) *Set {
	return &Set{store: store, report: report, pages: map[string]*Page{}, used: map[string]time.Time{}, stopped: map[string]bool{}}
}

func (s *Set) Close() error { return s.store.Close() }

// Open returns the page's owner.
func (s *Set) Open(ctx context.Context, id string, now time.Time) (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open(ctx, id, now)
}

func (s *Set) open(ctx context.Context, id string, now time.Time) (*Page, error) {
	p := s.pages[id]
	if p == nil {
		var err error
		if p, err = open(ctx, s.store, id); err != nil {
			return nil, err
		}
		s.pages[id] = p
	}
	s.used[id] = now
	return p, nil
}

// Follow brings a page to the content that space.db has, and returns it as the
// page store holds it. current tells whether the content is still the newest.
// When it is not, or anything fails, the caller's content is the answer.
func (s *Set) Follow(ctx context.Context, id string, content object, current func() (bool, error), now time.Time) object {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped[id] {
		return content
	}
	newest, err := current()
	if err != nil || !newest {
		return content
	}
	out := content
	if content["meta"].(object)["pageType"] == "blocks" {
		out, err = s.follow(ctx, id, content, now)
	} else {
		err = s.leave(ctx, id)
	}
	if err == nil {
		return out
	}
	if ctx.Err() == nil {
		s.stopped[id] = true
		delete(s.pages, id)
		s.report(fmt.Errorf("page %s stays with space.db: %w", id, err))
	}
	return content
}

// leave removes a page that is no longer one of blocks.
func (s *Set) leave(ctx context.Context, id string) error {
	have, err := s.store.Pages(ctx)
	if err != nil || !slices.Contains(have, id) {
		return err
	}
	return s.delete(ctx, id)
}

func (s *Set) follow(ctx context.Context, id string, content object, at time.Time) (object, error) {
	now := uint64(at.UnixMilli())
	blocks := content["blocks"].(object)
	want := colabschema.PageState{HTML: content["html"].(string), Meta: content["meta"].(object), Blocks: colabschema.PurgeBlocks(blocks, now, false)}
	if err := plain(&want); err != nil {
		return nil, err
	}
	p, err := s.open(ctx, id, at)
	if errors.Is(err, pagestore.ErrNoPage) {
		if err = create(ctx, s.store, id, want, now); err == nil {
			p, err = s.open(ctx, id, at)
		}
	}
	if err != nil {
		return nil, err
	}
	if err = p.follow(ctx, want, now); err != nil {
		return nil, err
	}
	have, err := p.stored(ctx, now)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(have, want) {
		return nil, ErrDiffers
	}
	// space.db removes a deleted block a little later than its time. Until
	// then an edit has to see it.
	for block, value := range blocks {
		if have.Blocks[block] == nil {
			have.Blocks[block] = value
		}
	}
	return object{"html": have.HTML, "meta": have.Meta, "blocks": have.Blocks}, nil
}

// plain gives a page the types it has after it was stored.
func plain(p *colabschema.PageState) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	*p = colabschema.PageState{}
	return decode(raw, p)
}

func create(ctx context.Context, store *pagestore.Store, id string, page colabschema.PageState, now uint64) error {
	empty := state{sizes: map[string]int{}}
	result := colabschema.ReplaceContent(empty.PageState, nil, page)
	_, step, err := empty.step(colabschema.AppliedChange{Revision: 1}, result, nil, nil, "", now)
	if err != nil {
		return err
	}
	if step.Parts[htmlPart] == nil {
		step.Parts[htmlPart] = []byte(`""`)
	}
	return store.Create(ctx, id, now, step.Parts, step.Trash)
}

// follow makes the change that leads from what is stored to this content.
func (p *Page) follow(ctx context.Context, want colabschema.PageState, now uint64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	rows, err := p.store.Trash(ctx, p.page, now)
	if err != nil {
		return err
	}
	blocks, err := trashed(rows)
	if err != nil {
		return err
	}
	result := colabschema.ReplaceContent(p.now.PageState, blocks, want)
	applied := colabschema.AppliedChange{Revision: p.now.revision + 1, Ops: result.Ops}
	// space.db does not say who typed, so each earlier text is kept.
	next, step, err := p.now.step(applied, result, rows, blocks, "", now)
	if err != nil || len(step.Parts)+len(step.Trash) == 0 {
		return err
	}
	if err = p.save(ctx, []*pagestore.Step{step}, next); err == nil {
		p.tell(applied)
	}
	return err
}

// stored reads the page back from the disk, with its deleted blocks.
func (p *Page) stored(ctx context.Context, now uint64) (colabschema.PageState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	parts, err := p.store.Reread(ctx, p.page)
	if err != nil {
		return colabschema.PageState{}, err
	}
	s, err := parse(parts)
	if err != nil {
		return s, err
	}
	rows, err := p.store.Trash(ctx, p.page, now)
	if err != nil {
		return s, err
	}
	blocks, err := trashed(rows)
	maps.Copy(s.Blocks, blocks)
	return s, err
}

const (
	tendEvery  = time.Hour
	closeAfter = 5 * time.Minute
)

// Tend removes what is past its time, at the first call and then every hour,
// with the pages that live no longer has. It closes pages that nobody uses.
func (s *Set) Tend(ctx context.Context, now time.Time, live func() ([]string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.pages {
		if now.Sub(s.used[id]) > closeAfter && p.idle() {
			delete(s.pages, id)
			delete(s.used, id)
		}
	}
	if !s.tended.IsZero() && now.Sub(s.tended) < tendEvery {
		return
	}
	if err := s.tend(ctx, now, live); err != nil {
		if ctx.Err() == nil {
			s.report(fmt.Errorf("the page store was not cleaned: %w", err))
		}
		return
	}
	s.tended = now
}

func (s *Set) tend(ctx context.Context, now time.Time, live func() ([]string, error)) error {
	kept, err := live()
	if err != nil {
		return err
	}
	have, err := s.store.Pages(ctx)
	if err != nil {
		return err
	}
	if err = s.delete(ctx, slices.DeleteFunc(have, func(id string) bool { return slices.Contains(kept, id) })...); err != nil {
		return err
	}
	open := slices.Collect(maps.Values(s.pages))
	for _, p := range open {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	if err = s.store.Expire(ctx, uint64(now.UnixMilli())); err != nil {
		return err
	}
	for _, p := range open {
		writers, err := p.store.Recount(ctx, p.page)
		if err != nil {
			return err
		}
		p.now.changes, p.now.writers = trim(p.now.changes, uint64(now.UnixMilli())), writers
		for sub := range p.subs {
			if _, known := writers[sub.Writer]; !known {
				p.drop(sub)
			}
		}
	}
	return nil
}

func (p *Page) idle() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.subs) == 0 }

// Delete removes a page with its deleted blocks, its versions and its key.
func (s *Set) Delete(ctx context.Context, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.delete(ctx, id); err != nil {
		s.report(fmt.Errorf("page %s was not removed from the page store: %w", id, err))
	}
}

func (s *Set) delete(ctx context.Context, ids ...string) error {
	for _, id := range ids {
		if p := s.pages[id]; p != nil {
			p.mu.Lock()
			for sub := range p.subs {
				p.drop(sub)
			}
			p.mu.Unlock()
			delete(s.pages, id)
		}
	}
	return s.store.Delete(ctx, ids...)
}
