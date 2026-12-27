// Package boardowner holds each whiteboard in one place, which alone changes
// it: in order, stored before anyone hears of it (#9466). A board belongs to
// one conversation of a page and is kept in boards.db.
package boardowner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

var (
	ErrDenied  = colabpage.ErrDenied
	ErrInvalid = colabschema.ErrInvalid
	ErrOther   = errors.New("another change already has this number")
	ErrUnknown = errors.New("this writer is no longer known")
	ErrClosed  = errors.New("this connection was replaced")
)

// What a board keeps of its last changes, for tabs that were away. Who missed
// more gets the whole board.
const (
	keepChanges = 200
	keepBytes   = 1 << 20
)

// Board is the owner of one board. What it holds is a copy of what is stored.
type Board struct {
	mu    sync.Mutex
	store *pagestore.Store
	id    string
	page  *colabpage.Page // nil until somebody draws
	now   state
	subs  map[*Sub]bool
}

// state is replaced, never changed, so that a failed save leaves it alone.
type state struct {
	revision uint64
	items    colabschema.Board
	sizes    map[string]int
	bytes    int
	changes  []kept
}

type kept struct {
	colabschema.AppliedBoardChange
	at    uint64
	bytes int
}

// Event is what a connection hears: a stored change, or something that somebody
// does just now, like a stroke that grows. That is passed on and never stored.
type Event struct {
	Change *colabschema.AppliedBoardChange
	Live   *Live
}

// Live is what one tab shows the others.
type Live struct {
	Writer string          `json:"writer"`
	Name   string          `json:"name,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"` // none once the tab has left
}

// Sub is a tab's connection. It gets every change after the revision it joined
// at. Out closes when the connection ends. A Sub without a Writer only reads.
type Sub struct {
	Device, Name, Writer string
	Agent                bool // Name is an agent's, and what it does can be taken back in one step
	Out                  chan Event
	fresh, left, shown   bool
}

// Joined is what a tab gets at one moment: what it missed, or the whole board
// when that is no longer kept, and the last change stored from it.
type Joined struct {
	Revision uint64                           `json:"revision"`
	Last     uint64                           `json:"last"`
	Known    bool                             `json:"known"`
	Whole    bool                             `json:"whole"` // else the tab goes on with what it has
	Items    colabschema.Board                `json:"items,omitempty"`
	Missed   []colabschema.AppliedBoardChange `json:"missed,omitempty"`
	// Drawn are the agents' changes that are still kept, for who was away.
	Drawn []colabschema.AppliedBoardChange `json:"drawn,omitempty"`
	// Gone are the deleted things that taking those back would bring back.
	Gone colabschema.Board `json:"gone,omitempty"`
}

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(into)
}

// load reads the board. One that nobody has drawn on is empty and not stored.
func (b *Board) load(ctx context.Context) error {
	page, err := b.store.Load(ctx, b.id)
	if errors.Is(err, colabpage.ErrNoPage) {
		b.page, b.now = nil, state{items: colabschema.Board{}, sizes: map[string]int{}}
		return nil
	}
	if err != nil {
		return err
	}
	now := state{revision: page.Revision, items: colabschema.Board{}, sizes: map[string]int{}}
	for id, raw := range page.Parts {
		var item map[string]any
		if err = decode(raw, &item); err != nil {
			return err
		}
		now.items[id], now.sizes[id] = item, len(raw)
		now.bytes += len(raw)
	}
	for _, c := range page.Changes {
		k := kept{at: c.At, bytes: len(c.Value)}
		if err = decode(c.Value, &k.AppliedBoardChange); err != nil {
			return err
		}
		now.changes = append(now.changes, k)
	}
	page.Parts, page.Changes = nil, nil
	b.page, b.now = page, now
	return nil
}

// join opens a connection at a revision that the tab has, or 0, and ends its
// former one. fresh says that the writer was never here: any other unknown one
// was forgotten, and has to go on under a new name.
func (b *Board) join(ctx context.Context, s Sub, fresh bool, from uint64) (*Sub, Joined, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sub := &Sub{Device: s.Device, Name: s.Name, Writer: s.Writer, Agent: s.Agent, Out: make(chan Event, 256), fresh: fresh}
	j := Joined{Revision: b.now.revision}
	if s.Writer != "" {
		last, known := b.writer(s.Writer)
		if known && last.Device != s.Device {
			return nil, Joined{}, ErrDenied
		}
		j.Last, j.Known = last.Number, known || fresh
		for former := range b.subs {
			if former.Writer == s.Writer {
				b.drop(former)
			}
		}
	}
	var back []colabschema.BoardOp
	for _, c := range b.now.changes {
		if c.Agent != "" {
			j.Drawn = append(j.Drawn, c.AppliedBoardChange)
			back = append(back, c.Undo...)
		}
	}
	back = slices.DeleteFunc(back, func(op colabschema.BoardOp) bool { return !op.Restore })
	gone, err := b.trash(ctx, back, uint64(time.Now().UnixMilli()))
	if err != nil {
		return nil, Joined{}, err
	}
	for _, op := range back {
		if item := gone[op.ID]; item != nil && b.now.items[op.ID] == nil {
			if j.Gone == nil {
				j.Gone = colabschema.Board{}
			}
			j.Gone[op.ID] = item
		}
	}
	b.subs[sub] = true
	if from == 0 || !b.now.keeps(from) {
		j.Whole, j.Items = true, b.now.items
		return sub, j, nil
	}
	for _, c := range b.now.changes {
		if c.Revision > from {
			j.Missed = append(j.Missed, c.AppliedBoardChange)
		}
	}
	return sub, j, nil
}

func (b *Board) writer(name string) (colabpage.Writer, bool) {
	if b.page == nil {
		return colabpage.Writer{}, false
	}
	w, known := b.page.Writers[name]
	return w, known
}

// keeps reports whether every change after a revision is still there.
func (s state) keeps(revision uint64) bool {
	return revision == s.revision || revision < s.revision && len(s.changes) > 0 && s.changes[0].Revision <= revision+1
}

// Change makes one change: check, order, store, then tell everyone, its writer
// included. A repeat whose first answer was lost only answers its writer.
func (b *Board) Change(ctx context.Context, from *Sub, c colabschema.BoardChange, at uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.change(ctx, from, c, at)
}

func (b *Board) change(ctx context.Context, from *Sub, c colabschema.BoardChange, at uint64) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if !b.subs[from] {
		return ErrClosed
	}
	if from.Writer == "" {
		return ErrDenied
	}
	if last, known := b.writer(from.Writer); known && c.Number == last.Number && c.Number > 0 {
		if !bytes.Equal(b.page.Hash(raw), last.Hash) {
			return ErrOther
		}
		b.tell(from, Event{Change: &colabschema.AppliedBoardChange{Revision: last.Revision, Writer: from.Writer, Number: c.Number, Ops: []colabschema.BoardOp{}}})
		return nil
	} else if known && c.Number != last.Number+1 || !known && c.Number != 1 && from.fresh {
		return ErrInvalid
	} else if !known && !from.fresh {
		return ErrUnknown
	}
	// A refused first change leaves no board behind.
	trash, err := b.trash(ctx, c.Ops, at)
	if err != nil {
		return err
	}
	result, err := colabschema.ApplyBoardChange(b.now.items, trash, c.Ops, colabschema.BoardAuthor{Name: from.Name})
	if err != nil {
		return err
	}
	if err = b.hasPictures(ctx, result); err != nil {
		return err
	}
	next, step, err := b.step(ctx, result, from, c.Number, at)
	if err != nil {
		return err
	}
	if err = b.know(ctx, from, at); err != nil {
		return err
	}
	if next.revision == 1 { // the board was made just now, as revision 1
		next.revision = 2
		next.changes[len(next.changes)-1].Revision = 2
	}
	applied := next.changes[len(next.changes)-1].AppliedBoardChange
	value, err := json.Marshal(applied)
	if err != nil {
		return err
	}
	step.Change = colabpage.Change{Revision: applied.Revision, At: at, Value: value}
	step.KeepFrom = next.changes[0].Revision
	step.Writer, step.From = from.Writer, colabpage.Writer{Device: from.Device, Number: c.Number, Revision: applied.Revision, Hash: b.page.Hash(raw)}
	if err = b.store.Save(context.WithoutCancel(ctx), b.page, []*colabpage.Step{step}); err != nil {
		return err
	}
	b.page.Writers[from.Writer], b.now = step.From, next
	for sub := range b.subs {
		b.tell(sub, Event{Change: &applied})
	}
	return nil
}

// know makes the board when it gets its first change, and notes the writer.
func (b *Board) know(ctx context.Context, from *Sub, at uint64) error {
	// Made in more than one step, so a connection that ends must not stop it between them.
	ctx = context.WithoutCancel(ctx)
	if b.page == nil {
		// It is there, and empty, if one of the steps failed before.
		if err := b.load(ctx); err != nil {
			return err
		}
	}
	if b.page == nil {
		if err := b.store.Create(ctx, b.id, at, nil, nil); err != nil {
			return err
		}
		if err := b.load(ctx); err != nil {
			return err
		}
	}
	if _, known := b.page.Writers[from.Writer]; known {
		return nil
	}
	if !b.page.Devices[from.Device] {
		if err := b.store.Admit(ctx, b.page, from.Device, true); err != nil {
			return err
		}
		b.page.Devices[from.Device] = true
	}
	if err := b.store.Know(ctx, b.page, from.Writer, from.Device, "", at); err != nil {
		return err
	}
	b.page.Writers[from.Writer] = colabpage.Writer{Device: from.Device}
	return nil
}

// trash reads the deleted things if an operation could bring one back.
func (b *Board) trash(ctx context.Context, ops []colabschema.BoardOp, at uint64) (colabschema.Board, error) {
	if b.page == nil || b.page.Left.Blocks == 0 {
		return nil, nil
	}
	var ids []string
	for _, op := range ops {
		if (op.Restore || op.Put != nil) && b.now.items[op.ID] == nil {
			ids = append(ids, op.ID)
		}
	}
	if found, err := b.store.InTrash(ctx, b.page, ids); err != nil || !found {
		return nil, err
	}
	return b.deleted(ctx, at)
}

func (b *Board) deleted(ctx context.Context, at uint64) (colabschema.Board, error) {
	rows, err := b.store.Trash(ctx, b.page, at)
	if err != nil {
		return nil, err
	}
	items := colabschema.Board{}
	for id, row := range rows {
		var item map[string]any
		if err = decode(row.Value, &item); err != nil {
			return nil, err
		}
		items[id] = item
	}
	return items, nil
}

// step is what a result stores, and the state after it.
func (b *Board) step(ctx context.Context, r colabschema.BoardResult, by *Sub, number, at uint64) (state, *colabpage.Step, error) {
	next := b.now
	next.revision, next.items, next.sizes = b.now.revision+1, r.Board, maps.Clone(b.now.sizes)
	step := &colabpage.Step{Parts: map[string][]byte{}, Trash: map[string]*colabpage.Trashed{}}
	who := colabpage.Who{Name: by.Name}
	touched := map[string]bool{}
	for _, op := range r.Ops {
		touched[op.ID] = true
	}
	for id := range touched {
		next.bytes -= next.sizes[id]
		delete(next.sizes, id)
		if old := b.now.items[id]; old != nil && r.Board[id] != nil {
			raw, err := json.Marshal(old)
			if err != nil {
				return next, nil, err
			}
			step.Versions = append(step.Versions, colabpage.Version{ID: id, Person: by.Device, Value: raw, Who: who})
		}
		if r.Board[id] == nil {
			if b.now.items[id] != nil {
				step.Parts[id] = nil
			}
			continue
		}
		raw, err := json.Marshal(r.Board[id])
		if err != nil {
			return next, nil, err
		}
		step.Parts[id], next.sizes[id] = raw, len(raw)
		next.bytes += len(raw)
	}
	if err := colabschema.WithinBoardLimits(len(next.items), next.bytes); err != nil {
		return next, nil, err
	}
	for _, id := range r.Restored {
		step.Trash[id] = nil
	}
	for id, item := range r.Deleted {
		raw, err := json.Marshal(item)
		if err != nil {
			return next, nil, err
		}
		step.Trash[id] = &colabpage.Trashed{HiddenBlock: colabschema.HiddenBlock{Root: id, Until: at + colabpage.KeptFor}, Value: raw, Who: who}
	}
	if err := b.forget(ctx, next, step, at); err != nil {
		return next, nil, err
	}
	applied := colabschema.AppliedBoardChange{Revision: next.revision, Writer: by.Writer, Number: number, Ops: r.Ops}
	if applied.Ops == nil {
		applied.Ops = []colabschema.BoardOp{}
	}
	if by.Agent {
		applied.Agent, applied.Undo = by.Name, undoOf(b.now.items, r.Board, r.Ops)
		applied.Others = b.others(by, r.Ops)
	}
	raw, err := json.Marshal(applied)
	if err != nil {
		return next, nil, err
	}
	next.changes = trim(append(slices.Clip(b.now.changes), kept{applied, at, len(raw)}), at)
	return next, step, nil
}

// forget lets the things go that were deleted first, if there is no room left
// for all of them beside what the board shows. Nobody has to wait for seven
// days before they can draw again.
func (b *Board) forget(ctx context.Context, next state, step *colabpage.Step, at uint64) error {
	count, size := len(next.items), next.bytes
	if b.page != nil {
		count, size = count+b.page.Left.Blocks, size+b.page.Left.Bytes
	}
	for id, t := range step.Trash {
		if t != nil {
			count, size = count+1, size+colabschema.TrashBytes(id, t.Value)
		}
	}
	if colabschema.WithinBoardLimits(count, size) == nil {
		return nil
	}
	all := map[string]*colabpage.Trashed{}
	if b.page != nil {
		var err error
		if all, err = b.store.Trash(ctx, b.page, at); err != nil {
			return err
		}
	}
	for id, t := range step.Trash {
		if t == nil {
			if old := all[id]; old != nil {
				count, size = count-1, size-colabschema.TrashBytes(id, old.Value)
			}
			delete(all, id)
		} else {
			all[id] = t
		}
	}
	ids := slices.SortedFunc(maps.Keys(all), func(x, y string) int {
		return cmp.Or(cmp.Compare(all[x].Until, all[y].Until), cmp.Compare(x, y))
	})
	for _, id := range ids {
		if colabschema.WithinBoardLimits(count, size) == nil {
			break
		}
		count, size = count-1, size-colabschema.TrashBytes(id, all[id].Value)
		step.Trash[id] = nil
	}
	return nil
}

// trim drops the changes that are no longer kept. The newest one stays.
func trim(changes []kept, now uint64) []kept {
	from, size := len(changes)-1, 0
	for i := len(changes) - 1; i >= 0; i-- {
		size += changes[i].bytes
		if i < len(changes)-1 && (len(changes)-i > keepChanges || size > keepBytes || now > changes[i].at+colabpage.KeptFor) {
			break
		}
		from = i
	}
	return changes[from:]
}

// Show passes on what a tab does just now. Who is slow misses some of it.
func (b *Board) Show(from *Sub, data json.RawMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.subs[from] {
		return ErrClosed
	}
	if from.Writer == "" {
		return ErrDenied
	}
	from.shown = true
	b.show(from, data)
	return nil
}

func (b *Board) show(from *Sub, data json.RawMessage) {
	live := &Live{Writer: from.Writer, Name: from.Name, Data: data}
	for sub := range b.subs {
		if sub != from && len(sub.Out) < cap(sub.Out)/2 {
			sub.Out <- Event{Live: live}
		}
	}
}

func (b *Board) tell(s *Sub, e Event) {
	select {
	case s.Out <- e:
	default: // too slow: it comes back and catches up
		b.drop(s)
	}
}

func (b *Board) drop(s *Sub) {
	if b.subs[s] {
		delete(b.subs, s)
		close(s.Out)
		if s.shown {
			b.show(s, nil)
		}
	}
}

// Leave ends a connection.
func (b *Board) Leave(s *Sub) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s.left = true
	b.drop(s)
}

// Ended reports whether the board ended a connection that did not leave.
func (b *Board) Ended(s *Sub) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.subs[s] && !s.left
}

// end drops every connection. No change is stored from one that is dropped.
func (b *Board) end(which func(*Sub) bool) {
	for s := range b.subs {
		if which(s) {
			b.drop(s)
		}
	}
}
