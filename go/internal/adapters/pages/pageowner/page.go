// Package pageowner holds each page of blocks in one place, which alone
// changes it: in order, stored before anyone hears of it. See "The page store"
// in colab-v1.md.
package pageowner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

type object = map[string]any

var (
	ErrDenied  = colabpage.ErrDenied
	ErrTooOld  = errors.New("the change starts from a revision that is no longer kept")
	ErrInvalid = colabschema.ErrInvalid
	ErrOther   = errors.New("another change already has this number")
	ErrUnknown = errors.New("this writer is no longer known")
	ErrClosed  = errors.New("this connection was replaced")
	ErrStopped = errors.New("the page store does not hold this page")
)

// What a page keeps of its last changes, for tabs that were away: the newest up
// to mostBytes, and more while they are recent and small. Nothing older than
// colabpage.KeptFor stays, so deleted text does not survive in here.
const (
	keepAge = 24 * 60 * 60 * 1000
	// mostBytes is what a page can hold. Who missed more gets the whole page. The
	// newest change stays at any size, for what others typed while it came.
	mostBytes = colabschema.BlockBatchBytes
)

var keepChanges, keepBytes = 200, 1 << 20 // tests keep fewer

// Page is the owner of one page. What it holds is a copy of what is stored.
type Page struct {
	away *Away
	// guestFiles lets the blocks of guests show every file that the page lists, as
	// on a shared page. Without it a guest names no file that the page does not
	// show, as the others are the owner's.
	guestFiles bool
	mu         sync.Mutex
	store      Store
	page       *colabpage.Page // its Parts are only set while it loads
	now        state
	subs       map[*Sub]bool
	shared     colabpage.Together[waiting]
	space      Space
	beside     Beside
	gate       *gate

	// One of the two stores is ahead at a time. unwritten says that it is this
	// one. Otherwise content is the revision of space.db that was followed last.
	unwritten   bool
	content     string
	first, last time.Time // the unwritten changes
	edited      edited
}

// Space is space.db as a page's owner needs it.
type Space interface {
	// MarkUnwritten lists a page there before a change is stored only here. It
	// fails with colabpage.ErrBehind if the page's content is another one.
	MarkUnwritten(ctx context.Context, page, content string) error
	// CatchUp lets the page store follow the page's newest content.
	CatchUp(ctx context.Context, page string) error
}

// state is replaced, never changed, so that a failed save leaves it alone.
type state struct {
	revision uint64
	colabschema.PageState
	sizes   map[string]int
	bytes   int
	changes []kept
	writers map[string]colabpage.Writer
	trashed bool // a change that is not stored yet moved deleted blocks
}

type kept struct {
	colabschema.AppliedChange
	at    uint64
	bytes int
}

// Sub is a tab's connection. It gets every change after the revision it joined
// at. Out closes when the connection ends. Name is the device's, to show.
type Sub struct {
	Device, Name, Writer string
	Guest                string // the member, for a guest's tab
	Person               string // who of that member's people it is: the writer of their comments
	Command              bool   // a command on this machine, named after its agent if that is known
	Out                  chan colabschema.AppliedChange
	left                 bool
	meta                 object // what a guest has of the page's metadata
}

// Joined is what a tab gets at one moment: what it missed, or the whole page
// when that is no longer kept, and the last change stored from it.
type Joined struct {
	Missed   []colabschema.AppliedChange
	Page     *colabschema.PageState
	Revision uint64
	Last     uint64
	Known    bool
}

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(into)
}

func open(ctx context.Context, store Store, space Space, g *gate, id string) (*Page, error) {
	loaded, err := store.Load(ctx, id)
	if err != nil {
		return nil, err
	}
	p := &Page{store: store, space: space, gate: g, page: loaded, subs: map[*Sub]bool{}, now: state{revision: loaded.Revision, sizes: map[string]int{}, writers: loaded.Writers}}
	if p.now.PageState, err = parse(loaded.Parts); err != nil {
		return nil, err
	}
	for id, raw := range loaded.Parts {
		p.now.measure(id, raw)
	}
	loaded.Parts = nil
	for _, c := range loaded.Changes {
		k := kept{at: c.At, bytes: len(c.Value)}
		if err = decode(c.Value, &k.AppliedChange); err != nil {
			return nil, err
		}
		p.now.changes = append(p.now.changes, k)
	}
	loaded.Changes = nil
	return p, nil
}

const htmlPart, metaPart = "html", "meta"

// parse reads a page from its stored parts.
func parse(parts map[string][]byte) (colabschema.PageState, error) {
	s := colabschema.PageState{Blocks: object{}}
	for id, raw := range parts {
		var err error
		switch id {
		case htmlPart:
			err = decode(raw, &s.HTML)
		case metaPart:
			err = decode(raw, &s.Meta)
		default:
			var block object
			err = decode(raw, &block)
			s.Blocks[id] = block
		}
		if err != nil {
			return s, err
		}
	}
	return s, nil
}

// measure counts a block's size in the page, or takes it out with nil.
func (s *state) measure(id string, encoded []byte) {
	if id == htmlPart || id == metaPart {
		return
	}
	s.bytes -= s.sizes[id]
	delete(s.sizes, id)
	if encoded != nil {
		s.sizes[id] = colabschema.PartBytes(id, encoded)
		s.bytes += s.sizes[id]
	}
}

// waiting is a change whose sender waits for it to be stored.
type waiting struct {
	ctx         context.Context
	from        *Sub
	change      colabschema.PageChange
	attribution object
	at          uint64
	raw         []byte
	out         colabschema.AppliedChange
	receipt     colabschema.BlockReceipt
	err         error
}

// Change makes one change: check, order, store, then confirm. Changes that wait
// for the same page are stored together. It takes one only from a connection
// that still stands, so nothing a writer sent before it came back can arrive
// afterwards. attribution is the one of a structured edit, with the time.
func (p *Page) Change(ctx context.Context, from *Sub, c colabschema.PageChange, attribution object) (colabschema.AppliedChange, error) {
	out, _, err := p.Edit(ctx, from, c, attribution)
	return out, err
}

// Edit is Change for a writer that has to hear what its edits of blocks did:
// the blocks they made, and the text that was not taken. Nobody else gets the
// receipt and it is not stored, so a repeat of a change has an empty one.
func (p *Page) Edit(ctx context.Context, from *Sub, c colabschema.PageChange, attribution object) (colabschema.AppliedChange, colabschema.BlockReceipt, error) {
	at, err := strconv.ParseUint(number(attribution["timeMs"]), 10, 63)
	if err != nil {
		return colabschema.AppliedChange{}, colabschema.BlockReceipt{}, ErrInvalid
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return colabschema.AppliedChange{}, colabschema.BlockReceipt{}, err
	}
	for try := 0; ; try++ {
		w := &waiting{ctx: ctx, from: from, change: c, attribution: attribution, at: at, raw: raw}
		if from.Command { // its serve lets no edit of space.db take a turn now
			p.shared.Do(w, p.together)
		} else {
			p.gate.enter()
			p.shared.Do(w, p.together)
			p.gate.leave()
		}
		if p.space == nil || !errors.Is(w.err, colabpage.ErrBehind) || try == 3 {
			return w.out, w.receipt, w.err
		}
		if err = p.space.CatchUp(ctx, p.page.ID); err != nil {
			return colabschema.AppliedChange{}, colabschema.BlockReceipt{}, err
		}
	}
}

func number(v any) string { n, _ := v.(json.Number); return n.String() }

// together makes changes in the order they came and stores them at once.
func (p *Page) together(all []*waiting) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.now
	var steps []*colabpage.Step
	var stored []*waiting
	save := func() {
		if len(steps) == 0 {
			return
		}
		ctx := context.WithoutCancel(stored[0].ctx)
		err := p.ahead(ctx)
		if err == nil {
			err = p.save(ctx, steps, next)
		}
		for _, w := range stored {
			if w.err = err; err == nil {
				p.tell(w.out)
			} else {
				w.out, w.receipt = colabschema.AppliedChange{}, colabschema.BlockReceipt{}
			}
		}
		next, steps, stored = p.now, nil, nil
	}
	for _, w := range all {
		after, step, err := p.prepare(next, w, save)
		if errors.Is(err, errSavedFirst) {
			after, step, err = p.prepare(next, w, nil)
		}
		if w.err = err; err != nil || step == nil {
			continue
		}
		next = after
		steps, stored = append(steps, step), append(stored, w)
	}
	save()
}

// ahead makes sure that space.db names this page before a change is stored
// only here.
func (p *Page) ahead(ctx context.Context) error {
	if p.space == nil {
		return nil
	}
	p.last = time.Now()
	if p.unwritten {
		return nil
	}
	if err := p.space.MarkUnwritten(ctx, p.page.ID, p.content); err != nil {
		return err
	}
	p.unwritten, p.first = true, p.last
	return nil
}

// errSavedFirst asks for another try: the change reads the trash, and changes
// before it were not stored yet.
var errSavedFirst = errors.New("saved first")

// prepare checks one change and makes it on s. It returns no step for a repeat
// whose first answer was lost.
func (p *Page) prepare(s state, w *waiting, save func()) (state, *colabpage.Step, error) {
	if err := w.ctx.Err(); err != nil {
		return s, nil, err
	}
	if !p.subs[w.from] {
		return s, nil, ErrClosed
	}
	c, name := w.change, w.from.Writer
	last, known := s.writers[name]
	hash := p.page.Hash(w.raw)
	switch {
	case !known:
		return s, nil, ErrUnknown
	case w.from.Guest == "" && !p.page.Devices[w.from.Device]: // the store checks a guest
		return s, nil, ErrDenied
	case c.Number == last.Number && c.Number > 0:
		if !bytes.Equal(hash, last.Hash) {
			return s, nil, ErrOther
		}
		w.out = colabschema.AppliedChange{Revision: last.Revision, Writer: name, Number: c.Number}
		return s, nil, nil
	case p.away.Has(p.page.ID):
		return s, nil, ErrShared
	case s.Meta["topicOf"] != nil:
		return s, nil, ErrTopic
	case c.Number != last.Number+1 || c.Base > s.revision || len(c.Ops) > colabschema.PageChangeOps:
		return s, nil, ErrInvalid
	case !s.keeps(c.Base):
		return s, nil, ErrTooOld
	}
	ops, err := colabschema.Rebase(c.Ops, name, s.since(c.Base), c.Follows)
	if err != nil {
		return s, nil, err
	}
	if save != nil && s.revision != p.now.revision {
		// Changes before this one are not stored yet. If they or this one touch
		// what is off the page, that comes first.
		names, whole := colabschema.DeletedFor(s.PageState, ops, p.page.Left.Blocks+1, true)
		if s.trashed || whole || len(names) > 0 {
			save()
			return s, nil, errSavedFirst
		}
	}
	var trash map[string]*colabpage.Trashed
	names, whole := colabschema.DeletedFor(s.PageState, ops, p.page.Left.Blocks, p.page.Left.Held)
	if !whole && len(names) > 0 {
		if whole, err = p.store.InTrash(w.ctx, p.page, names); err != nil {
			return s, nil, err
		}
	}
	if whole {
		if trash, err = p.store.Trash(w.ctx, p.page, w.at); err != nil {
			return s, nil, err
		}
	}
	blocks, err := trashed(trash)
	if err != nil {
		return s, nil, err
	}
	result, err := colabschema.ApplyChange(s.PageState, blocks, ops, w.attribution)
	if err != nil {
		return s, nil, err
	}
	made := maker{w.from.Device, colabpage.Who{Name: w.from.Name, Guest: w.from.Person}}
	if w.from.Command {
		made = maker{who: colabpage.Who{Name: w.from.Name, Agent: w.from.Name != ""}}
	}
	who := made.who
	if w.from.Guest != "" {
		theirs := func(id string) bool { return who.Guest != "" && trash[id].Who.Guest == who.Guest }
		if err = colabschema.GuestMay(s.PageState, blocks, result, theirs, p.guestFiles); err != nil {
			return s, nil, err
		}
	}
	w.out = colabschema.AppliedChange{Revision: s.revision + 1, Writer: name, Number: c.Number, Ops: result.Ops}
	after, step, err := s.step(w.out, result, trash, blocks, made, w.at)
	if err != nil {
		return s, nil, err
	}
	w.out.Blocks = s.moved(after, trash)
	count, size := p.page.Left.Blocks+len(after.Blocks), p.page.Left.Bytes+after.bytes
	for id, t := range step.Trash {
		if old := trash[id]; old != nil {
			count, size = count-1, size-colabschema.TrashBytes(id, old.Value)
		}
		if t != nil {
			count, size = count+1, size+colabschema.TrashBytes(id, t.Value)
		}
	}
	if err = colabschema.WithinPageLimits(count, size, p.page.Left.Bytes+s.bytes); err != nil {
		return s, nil, err
	}
	w.receipt = result.Receipt
	step.Writer, step.Guest, step.From = name, w.from.Guest, colabpage.Writer{Device: w.from.Device, Number: c.Number, Revision: after.revision, Hash: hash}
	after.writers = maps.Clone(s.writers)
	after.writers[name] = step.From
	return after, step, nil
}

func trashed(rows map[string]*colabpage.Trashed) (object, error) {
	blocks := object{}
	for id, row := range rows {
		var block object
		if err := decode(row.Value, &block); err != nil {
			return nil, err
		}
		blocks[id] = block
	}
	return blocks, nil
}

// maker made a change: a device that typed it, if that is known, and its name.
type maker struct {
	device string
	who    colabpage.Who
}

// step is what a result stores, and the state after it. The result was made
// with the rows in trash, which off has as blocks.
func (s state) step(applied colabschema.AppliedChange, r colabschema.PageResult, trash map[string]*colabpage.Trashed, off object, by maker, at uint64) (state, *colabpage.Step, error) {
	next := s
	next.revision, next.PageState, next.sizes = applied.Revision, r.Page, maps.Clone(s.sizes)
	step := &colabpage.Step{Parts: map[string][]byte{}, Trash: map[string]*colabpage.Trashed{}}
	put := func(id string, value any) error {
		raw, err := json.Marshal(value)
		step.Parts[id] = raw
		next.measure(id, raw)
		return err
	}
	var err error
	if r.Page.HTML != s.HTML {
		err = put(htmlPart, r.Page.HTML)
	}
	if !reflect.DeepEqual(r.Page.Meta, s.Meta) {
		err = errors.Join(err, put(metaPart, r.Page.Meta))
	}
	for id, b := range r.Page.Blocks {
		if !same(b.(object), s.Blocks[id]) {
			err = errors.Join(err, put(id, b))
		}
	}
	for id := range s.Blocks {
		if r.Page.Blocks[id] == nil {
			step.Parts[id] = nil
			next.measure(id, nil)
		}
	}
	for id := range trash {
		if _, still := r.Hidden[id]; !still {
			step.Trash[id] = nil
		}
	}
	for id, h := range r.Hidden {
		if old := trash[id]; old != nil && old.HiddenBlock == h && same(r.Off[id].(object), off[id]) {
			continue
		}
		raw, e := json.Marshal(r.Off[id])
		err = errors.Join(err, e)
		t := &colabpage.Trashed{HiddenBlock: h, Value: raw, Who: by.who}
		if old := trash[id]; old != nil && old.HiddenBlock == h { // only its text changed
			t.Who = old.Who
		}
		step.Trash[id] = t
	}
	for _, id := range slices.Sorted(maps.Keys(r.Replaced)) {
		raw, e := json.Marshal(r.Replaced[id])
		err = errors.Join(err, e)
		v := colabpage.Version{ID: id, Value: raw, Who: by.who}
		if r.Typed[id] {
			v.Person = by.device
		}
		step.Versions = append(step.Versions, v)
	}
	next.trashed = len(step.Trash) > 0
	raw, e := json.Marshal(applied)
	if err = errors.Join(err, e); err != nil {
		return s, nil, err
	}
	step.Change = colabpage.Change{Revision: applied.Revision, At: at, Value: raw}
	next.changes = trim(append(slices.Clip(s.changes), kept{applied, at, len(raw)}), at)
	step.KeepFrom = applied.Revision
	if len(next.changes) > 0 {
		step.KeepFrom = next.changes[0].Revision
	}
	return next, step, nil
}

// moved reports whether a block left the page or came back from the trash.
func (s state) moved(after state, trash map[string]*colabpage.Trashed) bool {
	for id := range s.Blocks {
		if after.Blocks[id] == nil {
			return true
		}
	}
	for id := range trash {
		if after.Blocks[id] != nil {
			return true
		}
	}
	return false
}

func same(a object, b any) bool { m, _ := b.(object); return m != nil && colabschema.SameBlock(a, m) }

// trim drops the changes that are no longer kept.
func trim(changes []kept, now uint64) []kept {
	from, size := len(changes), 0
	for i := len(changes) - 1; i >= 0; i-- {
		c := changes[i]
		size += c.bytes
		if now > c.at+colabpage.KeptFor || size > mostBytes && i < len(changes)-1 || len(changes)-i > keepChanges && (now > c.at+keepAge || size > keepBytes) {
			break
		}
		from = i
	}
	return changes[from:]
}

// keeps reports whether every change after a revision is still there.
func (s state) keeps(revision uint64) bool {
	return revision == s.revision || revision < s.revision && len(s.changes) > 0 && s.changes[0].Revision <= revision+1
}

func (s state) since(revision uint64) (list []colabschema.AppliedChange) {
	for _, c := range s.changes {
		if c.Revision > revision {
			list = append(list, c.AppliedChange)
		}
	}
	return list
}

func (p *Page) save(ctx context.Context, steps []*colabpage.Step, next state) error {
	if err := p.store.Save(ctx, p.page, steps); err != nil {
		return err
	}
	p.now = next
	p.now.trashed = false
	return nil
}

func (p *Page) tell(c colabschema.AppliedChange) {
	c = c.Shown()
	for s := range p.subs {
		c := c
		if s.Guest != "" {
			c = p.guestChange(s, c)
		}
		select {
		case s.Out <- c:
		default: // too slow: it comes back and catches up
			p.drop(s)
		}
	}
}

// guestChange is a change as this guest gets it: no source of a page from before
// its blocks, and the metadata whenever theirs is another one. That is also when
// a block begins to show a file that the page had already.
func (p *Page) guestChange(s *Sub, c colabschema.AppliedChange) colabschema.AppliedChange {
	c.Ops = slices.DeleteFunc(slices.Clone(c.Ops), func(op colabschema.AppliedOp) bool { return op.ID == metaPart || op.ID == htmlPart })
	if meta := colabschema.GuestMeta(p.now.Meta, p.now.Blocks); !reflect.DeepEqual(meta, s.meta) {
		s.meta = meta
		c.Ops = append(c.Ops, colabschema.AppliedOp{ID: metaPart, Put: meta})
	}
	return c
}

func (p *Page) drop(s *Sub) {
	if p.subs[s] {
		delete(p.subs, s)
		close(s.Out)
	}
}

// Watch opens a connection that only reads.
func (p *Page) Watch(from uint64) (*Sub, Joined) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enter(&Sub{}, from)
}

// Join opens a writer's connection at a revision it has, or 0, and ends its
// former one. fresh says that the writer was never here: any other unknown one
// was forgotten, and has to go on under a new name.
func (p *Page) Join(ctx context.Context, device, name, writer string, fresh bool, from, now uint64) (*Sub, Joined, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.page.Devices[device] {
		return nil, Joined{}, ErrDenied
	}
	return p.join(ctx, &Sub{Device: device, Name: name, Writer: writer}, fresh, from, now)
}

// JoinGuest opens a guest's connection. The store has admitted the device, and
// checks it again with each change. A guest always gets the page as it is now:
// what they missed could hold what was deleted before they came. Many people may
// be one member, at one address; person tells them apart.
func (p *Page) JoinGuest(ctx context.Context, member, device, person, name, writer string, fresh bool, now uint64) (*Sub, Joined, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, j, err := p.join(ctx, &Sub{Device: device, Name: name, Writer: writer, Guest: member, Person: person}, fresh, 0, now)
	if err == nil {
		s.forGuest(&j)
	}
	return s, j, err
}

// JoinCommand opens a connection for one change of a command on this machine.
// Its caller holds the lock under which space.db is edited, so the change does
// not wait for such an edit.
func (p *Page) JoinCommand(ctx context.Context, device, agent, writer string, now uint64) (*Sub, Joined, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.join(ctx, &Sub{Device: device, Name: agent, Writer: writer, Command: true}, true, 0, now)
}

// WatchGuest is JoinGuest for one who only reads.
func (p *Page) WatchGuest(member string) (*Sub, Joined) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, j := p.enter(&Sub{Guest: member}, 0)
	s.forGuest(&j)
	return s, j
}

func (s *Sub) forGuest(j *Joined) {
	page := *j.Page
	s.meta = colabschema.GuestMeta(page.Meta, page.Blocks)
	page.HTML, page.Meta = "", s.meta
	j.Page = &page
}

// EndGuest ends a guest's connections. Their grant is gone from the store.
func (p *Page) EndGuest(member string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for s := range p.subs {
		if member != "" && s.Guest == member {
			p.drop(s)
		}
	}
}

func (p *Page) join(ctx context.Context, s *Sub, fresh bool, from, now uint64) (*Sub, Joined, error) {
	writer, device := s.Writer, s.Device
	last, known := p.now.writers[writer]
	if known && last.Device != device {
		return nil, Joined{}, ErrDenied
	}
	if !known && fresh {
		if err := p.store.Know(ctx, p.page, writer, device, s.Guest, now); err != nil {
			return nil, Joined{}, err
		}
		writers := maps.Clone(p.now.writers)
		last, known = colabpage.Writer{Device: device}, true
		writers[writer] = last
		p.now.writers = writers
	}
	for former := range p.subs {
		if former.Writer == writer {
			p.drop(former)
		}
	}
	s, j := p.enter(s, from)
	j.Last, j.Known = last.Number, known
	return s, j, nil
}

func (p *Page) enter(s *Sub, from uint64) (*Sub, Joined) {
	s.Out = make(chan colabschema.AppliedChange, 256)
	p.subs[s] = true
	j := Joined{Revision: p.now.revision}
	if from == 0 || !p.now.keeps(from) {
		page := p.now.PageState
		j.Page = &page
		return s, j
	}
	for _, c := range p.now.since(from) {
		j.Missed = append(j.Missed, c.Shown())
	}
	return s, j
}

// Leave ends a connection.
func (p *Page) Leave(s *Sub) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s.left = true
	p.drop(s)
}

// Ended reports whether the page ended a connection that did not leave.
func (p *Page) Ended(s *Sub) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.subs[s] && !s.left
}

// Admit lets a device change the page.
func (p *Page) Admit(ctx context.Context, device string) error {
	p.mu.Lock()
	already := p.page.Devices[device]
	p.mu.Unlock()
	if already {
		return nil
	}
	return p.admit(ctx, device, true)
}

// Remove ends a device's access: its connections, and any change on its way.
func (p *Page) Remove(ctx context.Context, device string) error { return p.admit(ctx, device, false) }

func (p *Page) admit(ctx context.Context, device string, may bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !may { // refused from here on, also when storing it fails
		delete(p.page.Devices, device)
		for s := range p.subs {
			if s.Device == device {
				p.drop(s)
			}
		}
	}
	if err := p.store.Admit(ctx, p.page, device, may); err != nil {
		return err
	}
	if may {
		p.page.Devices[device] = true
	}
	return nil
}

// View is the page now, without its deleted blocks. It is never changed.
func (p *Page) View() (colabschema.PageState, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.now.PageState, p.now.revision
}
