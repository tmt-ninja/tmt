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

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// ForTests turns the page store on and gets everything that goes wrong in it.
// Only tests set it, and archtest holds that. An owner turns it on in the
// settings.
var ForTests func(error)

// ErrDiffers reports a page that the two stores do not hold alike.
var ErrDiffers = errors.New("the page store holds this page differently")

// Set has the owners of a space's pages. space.db stays the truth, except for
// what people did in open tabs and is not written back yet. The set follows
// space.db, compares, and answers from what it stored.
type Set struct {
	mu         sync.Mutex
	store      *pagestore.Store
	space      Space
	report     func(error)
	pages      map[string]*Page
	gates      map[string]*gate
	used       map[string]time.Time
	stopped    map[string]bool
	recovered  map[string]bool // unwritten when this process started, and not opened yet
	admits     func(page string) bool
	away       *Away
	guestFiles bool
	tended     time.Time
}

// NewSet gets the pages that space.db lists as unwritten.
func NewSet(store *pagestore.Store, space Space, unwritten []string, report func(error)) *Set {
	s := &Set{store: store, space: space, report: report, pages: map[string]*Page{}, gates: map[string]*gate{}, used: map[string]time.Time{}, stopped: map[string]bool{}, recovered: map[string]bool{}}
	for _, id := range unwritten {
		s.recovered[id] = true
	}
	return s
}

// TakeGuestFiles lets the blocks of guests show every file that a page lists.
// Without it a guest names no file that the page does not show, as the others
// are the owner's. Call it before the first page is opened.
func (s *Set) TakeGuestFiles() { s.guestFiles = true }

// Admit has only those pages come in that the store does not have and admits
// answers true for. The ones in stopped stay with space.db. Without this call
// every page comes in.
func (s *Set) Admit(admits func(page string) bool, stopped []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.admits = admits
	for _, id := range stopped {
		s.stopped[id] = true
	}
}

// Pages lists the pages that the store has.
func (s *Set) Pages(ctx context.Context) ([]string, error) { return s.store.Pages(ctx) }

// Problem is what went wrong with one page.
type Problem struct {
	Page string
	Err  error
}

func (p *Problem) Error() string {
	return fmt.Sprintf("page %s stays with space.db: %v", p.Page, p.Err)
}
func (p *Problem) Unwrap() error { return p.Err }

// Report passes on what went wrong with a page.
func (s *Set) Report(err error) { s.report(err) }

func (s *Set) Close() error { return s.store.Close() }

// Hold keeps the page store as it is now, to copy it.
func (s *Set) Hold(ctx context.Context) (*colabstore.Moment, pagestore.KeyFile, error) {
	return s.store.Hold(ctx)
}

// Guests is the store of the hub's grants.
func (s *Set) Guests() *pagestore.Store { return s.store }

// EndGuest ends a guest's connections to a page that is open.
func (s *Set) EndGuest(page, member string) {
	s.mu.Lock()
	p := s.pages[page]
	s.mu.Unlock()
	if p != nil {
		p.EndGuest(member)
	}
}

// Open returns the page's owner.
func (s *Set) Open(ctx context.Context, id string, now time.Time) (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped[id] {
		return nil, ErrStopped
	}
	return s.open(ctx, id, now)
}

func (s *Set) open(ctx context.Context, id string, now time.Time) (*Page, error) {
	p := s.pages[id]
	if p == nil {
		var err error
		if p, err = open(ctx, s.store, s.space, s.gateOf(id), id); err != nil {
			return nil, err
		}
		if p.unwritten = s.recovered[id]; p.unwritten {
			p.first, p.last = now, now
			delete(s.recovered, id)
		}
		p.away, p.guestFiles = s.away, s.guestFiles
		s.pages[id] = p
	}
	s.used[id] = now
	return p, nil
}

// Content is a page's content in space.db at one moment.
type Content struct {
	Page     object
	Revision string
	// Newest tells whether space.db still has it.
	Newest func() (bool, error)
}

// Follow brings a page to the content that space.db has, and returns it as the
// page store holds it. When the content is not the newest, this store is
// ahead, or anything fails, the caller's content is the answer.
func (s *Set) Follow(ctx context.Context, id string, c Content, now time.Time) object {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped[id] || s.recovered[id] {
		return c.Page
	}
	newest, err := c.Newest()
	if err != nil || !newest {
		return c.Page
	}
	out := c.Page
	if c.Page["meta"].(object)["pageType"] == "blocks" {
		out, err = s.follow(ctx, id, c, now)
	} else {
		err = s.leave(ctx, id)
	}
	if err == nil {
		return out
	}
	if ctx.Err() == nil {
		s.stop(id, err)
	}
	return c.Page
}

// Import runs before any clients can connect. Unlike Follow, it must never
// answer from the input on an error. follow rereads and compares the saved
// parts and trash. Check earlier texts too, then release this page so the
// whole space need not fit in memory.
func (s *Set) Import(ctx context.Context, id string, c Content, at time.Time) (object, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.close(id)
	if s.recovered[id] || s.stopped[id] {
		return nil, 0, ErrStopped
	}
	got, err := s.follow(ctx, id, c, at)
	if err != nil {
		return nil, 0, err
	}
	p := s.pages[id]
	if p == nil || p.content != c.Revision {
		return nil, 0, ErrDiffers
	}
	versions, err := s.store.AllVersions(ctx, p.page, uint64(at.UnixMilli()))
	if err != nil {
		return nil, 0, err
	}
	for _, v := range versions {
		var block object
		if err = decode(v.Value, &block); err != nil || block == nil {
			return nil, 0, ErrInvalid
		}
	}
	return got, len(versions), nil
}

// CheckCopy opens a retained block page during offline rollback without
// following, repairing or creating it from a failed signed read.
func (s *Set) CheckCopy(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := open(ctx, s.store, s.space, s.gateOf(id), id)
	if err != nil {
		return err
	}
	if p.now.Meta["pageType"] != "blocks" {
		return ErrInvalid
	}
	return nil
}

// stop leaves a page to space.db until the next start.
func (s *Set) stop(id string, err error) {
	s.stopped[id] = true
	s.close(id)
	s.report(&Problem{id, err})
}

// close ends every connection of a page.
func (s *Set) close(id string) {
	p := s.pages[id]
	if p == nil {
		return
	}
	p.mu.Lock()
	for sub := range p.subs {
		p.drop(sub)
	}
	p.mu.Unlock()
	delete(s.pages, id)
	delete(s.used, id)
}

// leave removes a page that is no longer one of blocks.
func (s *Set) leave(ctx context.Context, id string) error {
	have, err := s.store.Pages(ctx)
	if err != nil || !slices.Contains(have, id) {
		return err
	}
	return s.delete(ctx, id)
}

func (s *Set) follow(ctx context.Context, id string, c Content, at time.Time) (object, error) {
	now := uint64(at.UnixMilli())
	blocks := c.Page["blocks"].(object)
	want, err := PageState(c.Page)
	if err != nil {
		return nil, err
	}
	want.Blocks = colabschema.PurgeBlocks(want.Blocks, now, false)
	p, err := s.open(ctx, id, at)
	if errors.Is(err, pagestore.ErrNoPage) {
		if s.admits != nil && !s.admits(id) {
			return c.Page, nil
		}
		if err = create(ctx, s.store, id, want, now); err == nil {
			p, err = s.open(ctx, id, at)
		}
	}
	if err != nil {
		return nil, err
	}
	have, err := p.follow(ctx, want, c.Revision, now)
	if errors.Is(err, errAhead) {
		return c.Page, nil
	}
	if err != nil {
		return nil, err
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

// PageState reads a page's content with the types it has after it was stored.
func PageState(content object) (p colabschema.PageState, err error) {
	raw, err := json.Marshal(content)
	if err != nil {
		return p, err
	}
	err = decode(raw, &p)
	return p, err
}

var errAhead = errors.New("the page store is ahead")

func create(ctx context.Context, store *pagestore.Store, id string, page colabschema.PageState, now uint64) error {
	empty := state{sizes: map[string]int{}}
	result := colabschema.ReplaceContent(empty.PageState, nil, page)
	_, step, err := empty.step(colabschema.AppliedChange{Revision: 1}, result, nil, nil, maker{}, now)
	if err != nil {
		return err
	}
	if step.Parts[htmlPart] == nil {
		step.Parts[htmlPart] = []byte(`""`)
	}
	return store.Create(ctx, id, now, step.Parts, step.Trash)
}

// follow makes the change that leads from what is stored to this content,
// reads the page back from the disk and compares.
func (p *Page) follow(ctx context.Context, want colabschema.PageState, revision string, now uint64) (colabschema.PageState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unwritten {
		return want, errAhead
	}
	rows, err := p.store.Trash(ctx, p.page, now)
	if err != nil {
		return want, err
	}
	blocks, err := trashed(rows)
	if err != nil {
		return want, err
	}
	result := colabschema.ReplaceContent(p.now.PageState, blocks, want)
	applied := colabschema.AppliedChange{Revision: p.now.revision + 1, Ops: result.Ops}
	// space.db does not say who typed, so each earlier text is kept.
	next, step, err := p.now.step(applied, result, rows, blocks, maker{who: p.edited.by(p.content, revision)}, now)
	if err != nil {
		return want, err
	}
	if len(step.Parts)+len(step.Trash) > 0 {
		if err = p.save(ctx, []*pagestore.Step{step}, next); err != nil {
			return want, err
		}
		p.tell(applied)
	}
	have, err := p.stored(ctx, now)
	if err == nil && !reflect.DeepEqual(have, want) {
		err = ErrDiffers
	}
	if err == nil {
		p.content = revision
	}
	return have, err
}

// stored reads the page back from the disk, with its deleted blocks.
func (p *Page) stored(ctx context.Context, now uint64) (colabschema.PageState, error) {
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

// Unwritten returns a page that space.db does not have yet, with its deleted
// blocks and its revision here. It returns nil for any other page.
func (s *Set) Unwritten(ctx context.Context, id string, now time.Time) (*colabschema.PageState, uint64, error) {
	s.mu.Lock()
	p := s.pages[id]
	if p == nil && s.recovered[id] {
		var err error
		if p, err = s.open(ctx, id, now); err != nil {
			s.mu.Unlock()
			return nil, 0, err
		}
	}
	s.mu.Unlock()
	if p == nil {
		return nil, 0, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.unwritten {
		return nil, 0, nil
	}
	have, err := p.stored(ctx, uint64(now.UnixMilli()))
	if err != nil {
		return nil, 0, err
	}
	return &have, p.now.revision, nil
}

// edited is the last edit of space.db whose maker is known.
type edited struct {
	from, to string
	who      pagestore.Who
}

func (e edited) by(from, to string) pagestore.Who {
	if from == "" || e.from != from || e.to != to {
		return pagestore.Who{}
	}
	return e.who
}

// Edited says who took a page in space.db from one content to the next, before
// the set follows it.
func (s *Set) Edited(id, from, to string, who pagestore.Who) {
	s.mu.Lock()
	p := s.pages[id]
	s.mu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.edited = edited{from, to, who}
}

// IsUnwritten reports whether this store is ahead on a page.
func (s *Set) IsUnwritten(id string) bool {
	s.mu.Lock()
	p, recovered := s.pages[id], s.recovered[id]
	s.mu.Unlock()
	if p == nil {
		return recovered
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.unwritten
}

// Written stores a page in space.db as it was at a revision, and returns the
// content revision it has there. last says that nothing newer came since.
type Written func(last bool) (string, error)

// WriteBack ends a page's unwritten state if write stores its newest revision.
func (s *Set) WriteBack(id string, revision uint64, write Written) error {
	s.mu.Lock()
	p := s.pages[id]
	s.mu.Unlock()
	if p == nil {
		return ErrStopped
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	last := p.now.revision == revision
	content, err := write(last)
	if err != nil {
		return err
	}
	p.first = time.Now()
	if last {
		p.unwritten, p.content = false, content
	}
	return nil
}

// Due lists the pages whose write-back should not wait any longer: nothing was
// typed for idle, or the first unwritten change is older than most.
func (s *Set) Due(now time.Time, idle, most time.Duration) (ids []string) {
	s.mu.Lock()
	ids = slices.Collect(maps.Keys(s.recovered))
	pages := maps.Clone(s.pages)
	s.mu.Unlock()
	// Without the lock of the set, so that the other pages open meanwhile.
	for id, p := range pages {
		p.mu.Lock()
		if p.unwritten && (now.Sub(p.last) >= idle || now.Sub(p.first) >= most) {
			ids = append(ids, id)
		}
		p.mu.Unlock()
	}
	slices.Sort(ids)
	return ids
}

// Pause lets an edit of space.db take its turn on a page: changes from tabs
// wait until resume. Several edits can ask for it at once.
func (s *Set) Pause(id string) (resume func()) {
	s.mu.Lock()
	g := s.gateOf(id)
	s.mu.Unlock()
	return g.pause()
}

func (s *Set) gateOf(id string) *gate {
	g := s.gates[id]
	if g == nil {
		g = &gate{}
		s.gates[id] = g
	}
	return g
}

// gate lets changes in while nobody has paused them.
type gate struct {
	mu             sync.Mutex
	moved          sync.Cond
	inside, paused int
}

func (g *gate) wait(while func() bool) {
	g.moved.L = &g.mu
	for while() {
		g.moved.Wait()
	}
}

func (g *gate) change(n *int, by int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	*n += by
	g.moved.Broadcast()
}

func (g *gate) enter() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.wait(func() bool { return g.paused > 0 })
	g.inside++
}

func (g *gate) leave() { g.change(&g.inside, -1) }

func (g *gate) pause() (resume func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paused++
	g.wait(func() bool { return g.inside > 0 })
	return sync.OnceFunc(func() { g.change(&g.paused, -1) })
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

func (p *Page) idle() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.subs) == 0 && !p.unwritten
}

// Remove ends a device's access to every page: no change of its is stored from
// here on, also when one is on its way.
func (s *Set) Remove(ctx context.Context, device string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.pages {
		if err := p.Remove(ctx, device); err != nil {
			s.report(fmt.Errorf("page %s: a removed device: %w", id, err))
		}
	}
}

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
		s.close(id)
		delete(s.recovered, id)
	}
	return s.store.Delete(ctx, ids...)
}
