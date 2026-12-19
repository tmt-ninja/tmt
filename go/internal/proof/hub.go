package proof

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

type object = map[string]any

// Kept is how many changes a page keeps for devices that were away.
var Kept uint64 = 1000

var (
	ErrDenied   = errors.New("this device may not change the page")
	ErrTooOld   = errors.New("the change starts from a revision that is no longer kept")
	ErrInvalid  = errors.New("the change is not valid")
	ErrNotOwner = errors.New("another process owns the page")
	ErrOther    = errors.New("another change already has this number")
	ErrUnknown  = errors.New("this writer is no longer known")
	ErrClosed   = errors.New("this connection was replaced")
)

// Op changes one block: its text, the marks on a range, or anything else by
// today's block operations.
type Op struct {
	ID     string  `json:"id"`
	Text   Delta   `json:"text,omitempty"`
	Format *Format `json:"format,omitempty"`
	Block  object  `json:"block,omitempty"`
}

// Change is what a device sends. Seq counts its changes from 1, one at a time.
type Change struct {
	Seq  uint64 `json:"seq"`
	Base uint64 `json:"base"`
	Ops  []Op   `json:"ops"`
}

// A Writer is one tab. Its number and the content of its last stored change
// tell a repeat from another change.
type Writer struct {
	Device string `json:"device"`
	Seq    uint64 `json:"seq"`
	Hash   string `json:"hash"`
	Rev    uint64 `json:"rev"`
}

func (c Change) hash() string {
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Applied is a change as the owner made it, at its place in the page's order.
// Its text and marks fit the text before it, and Block is the whole new block.
type Applied struct {
	Rev    uint64 `json:"rev"`
	Writer string `json:"writer"`
	Seq    uint64 `json:"seq"`
	Ops    []Op   `json:"ops"`
}

// Page is the one owner of a page. Everything it keeps is a copy of what is
// stored.
type Page struct {
	mu     sync.Mutex
	store  *Store
	id     string
	token  uint64
	rev    uint64
	blocks object
	sizes  map[string]int
	size   int
	trash  bool      // deleted blocks and replaced text leave the page
	log    []Applied // the last ones, in order; exactly what is stored of them
	seqs   map[string]Writer
	subs   map[*Sub]bool
}

// Sub gets every change after the revision it joined at.
type Sub struct {
	Device string
	Writer string
	Out    chan Applied
}

func Open(ctx context.Context, store *Store, id string) (*Page, error) {
	p, err := store.load(ctx, id)
	if err != nil {
		return nil, err
	}
	p.store, p.id, p.subs = store, id, map[*Sub]bool{}
	return p, nil
}

// Change makes one change: check, order, store, then confirm. It takes one only
// from a connection that still stands, so nothing sent before a writer came
// back can arrive after it did.
func (p *Page) Change(ctx context.Context, from *Sub, c Change, now int64) (Applied, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.subs[from] {
		return Applied{}, ErrClosed
	}
	last, known := p.seqs[from.Writer]
	switch {
	case !known:
		return Applied{}, ErrUnknown
	case c.Seq == last.Seq && c.Seq > 0:
		if c.hash() != last.Hash {
			return Applied{}, ErrOther
		}
		return Applied{Rev: last.Rev, Writer: from.Writer, Seq: c.Seq}, nil // its answer was lost
	case c.Seq != last.Seq+1:
		return Applied{}, ErrInvalid
	}
	if c.Base > p.rev || len(c.Ops) == 0 || len(c.Ops) > 256 {
		return Applied{}, ErrInvalid
	}
	if !p.keeps(c.Base) {
		return Applied{}, ErrTooOld
	}
	out := Applied{Rev: p.rev + 1, Writer: from.Writer, Seq: c.Seq}
	blocks := maps.Clone(p.blocks)
	touched := map[string]bool{}
	var m moved
	ops := p.reorder(from.Writer, c)
	for _, op := range ops {
		if p.trash {
			if err := p.before(ctx, blocks, op, &m); err != nil {
				return Applied{}, err
			}
		}
		done, err := apply(blocks, op, now)
		if err != nil {
			return Applied{}, err
		}
		out.Ops = append(out.Ops, done...)
		for _, o := range done {
			touched[o.ID] = true
		}
	}
	p.after(blocks, touched, &m)
	if len(blocks) > colabschema.MaxBlocks {
		return Applied{}, ErrInvalid
	}
	rows := map[string][]byte{}
	size := p.size
	for id := range touched {
		raw, err := json.Marshal(blocks[id])
		if err != nil {
			return Applied{}, err
		}
		rows[id] = raw
		size += len(raw) - p.sizes[id]
	}
	if size > colabschema.MaxBlockBytes {
		return Applied{}, ErrInvalid
	}
	if err := p.store.commit(ctx, p.id, p.token, from.Device, c.hash(), out, rows, m, now); err != nil {
		return Applied{}, err
	}
	p.rev, p.blocks, p.size = out.Rev, blocks, size
	for id, raw := range rows {
		p.sizes[id] = len(raw)
	}
	p.seqs[from.Writer] = Writer{from.Device, c.Seq, c.hash(), out.Rev}
	p.log = append(p.log, out)
	if over := len(p.log) - int(Kept); over > 0 {
		p.log = p.log[over:]
	}
	for s := range p.subs {
		p.send(s, out)
	}
	return out, nil
}

// keeps reports whether every change after a revision is still there.
func (p *Page) keeps(rev uint64) bool {
	return rev == p.rev || rev < p.rev && len(p.log) > 0 && p.log[0].Rev <= rev+1
}

func (p *Page) send(s *Sub, a Applied) {
	select {
	case s.Out <- a:
	default: // too slow: it comes back and catches up
		p.drop(s)
	}
}

func (p *Page) drop(s *Sub) {
	if p.subs[s] {
		delete(p.subs, s)
		close(s.Out)
	}
}

// reorder moves the change over everything stored since its base.
func (p *Page) reorder(writer string, c Change) []Op {
	ops := append([]Op(nil), c.Ops...)
	if c.Base == p.rev {
		return ops
	}
	for _, a := range p.log[c.Base+1-p.log[0].Rev:] {
		for _, theirs := range a.Ops {
			ops, _ = overOp(ops, theirs, writer < a.Writer)
		}
	}
	return ops
}

// overOp moves ops over one stored operation, and that one over them.
func overOp(ops []Op, theirs Op, left bool) ([]Op, Op) {
	if theirs.Text == nil {
		return ops, theirs
	}
	out := make([]Op, len(ops))
	for i, op := range ops {
		out[i] = op
		if op.ID != theirs.ID {
			continue
		}
		switch {
		case op.Text != nil:
			out[i].Text = op.Text.Over(theirs.Text, left)
			theirs.Text = theirs.Text.Over(op.Text, !left)
		case op.Format != nil:
			moved := op.Format.over(theirs.Text)
			out[i].Format = &moved
		}
	}
	return out, theirs
}

// apply makes one operation and returns what readers apply.
func apply(blocks object, op Op, now any) ([]Op, error) {
	if op.Block != nil {
		raw, ok := plainJSON(op.Block).(object)
		if !ok || raw["id"] != op.ID || raw["op"] == "text" {
			return nil, ErrInvalid
		}
		if err := colabschema.ApplyBlockOp(blocks, raw, plainJSON(now)); err != nil {
			return nil, errors.Join(ErrInvalid, err)
		}
		done := []Op{{ID: op.ID, Block: blocks[op.ID].(object)}}
		if row, ok := raw["row"].(string); ok {
			done = append(done, Op{ID: row, Block: blocks[row].(object)})
		}
		return done, nil
	}
	old, ok := blocks[op.ID].(object)
	value, has := old["text"].(object)
	if !ok || !has {
		return nil, ErrInvalid
	}
	var err error
	switch {
	case op.Format != nil:
		if op.Format.From >= op.Format.To {
			return nil, nil // what it marked is gone
		}
		value, err = colabschema.FormatText(value, plainJSON(op.Format).(object))
	default:
		var hunks []colabschema.Hunk
		if hunks, err = op.Text.hunks(len([]rune(value["s"].(string)))); err == nil {
			value = colabschema.SpliceText(value, hunks)
		}
	}
	if err != nil {
		return nil, errors.Join(ErrInvalid, err)
	}
	next := maps.Clone(old)
	next["text"] = value
	blocks[op.ID] = next
	if !colabschema.ValidBlock(op.ID, next, blocks) {
		return nil, ErrInvalid
	}
	return []Op{op}, nil
}

// plainJSON is a value as the page holds it: objects, lists and json.Number.
func plainJSON(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return decode(raw)
}

// Joined is what a tab gets at one moment: what it has missed, or the whole
// page when that is no longer kept, and the last change stored from it.
type Joined struct {
	Missed []Applied
	Page   object
	Rev    uint64
	Last   uint64
	Hash   string
	Known  bool
}

// Join opens the writer's connection at revision from, and ends its former one.
// fresh says that the writer was never here; any other unknown one was forgotten.
func (p *Page) Join(ctx context.Context, device, writer string, fresh bool, from uint64) (*Sub, Joined, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok, err := p.store.admitted(ctx, p.id, device); err != nil || !ok {
		return nil, Joined{}, errors.Join(ErrDenied, err)
	}
	last, known := p.seqs[writer]
	if known && last.Device != device {
		return nil, Joined{}, ErrDenied
	}
	if !known && fresh {
		last = Writer{Device: device}
		if err := p.store.know(ctx, p.id, writer, device); err != nil {
			return nil, Joined{}, err
		}
		p.seqs[writer], known = last, true
	}
	for s := range p.subs {
		if s.Writer == writer {
			p.drop(s)
		}
	}
	s := &Sub{Device: device, Writer: writer, Out: make(chan Applied, 256)}
	p.subs[s] = true
	j := Joined{Rev: p.rev, Last: last.Seq, Hash: last.Hash, Known: known}
	if from > 0 && p.keeps(from) {
		if from < p.rev {
			j.Missed = append([]Applied(nil), p.log[from+1-p.log[0].Rev:]...)
		}
		return s, j, nil
	}
	j.Page = p.blocks
	return s, j, nil
}

func (p *Page) Leave(s *Sub) { p.mu.Lock(); defer p.mu.Unlock(); p.drop(s) }

// Remove ends a device's access: its connections, and any change on its way.
func (p *Page) Remove(ctx context.Context, device string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.store.remove(ctx, p.id, device); err != nil {
		return err
	}
	for s := range p.subs {
		if s.Device == device {
			p.drop(s)
		}
	}
	return nil
}

// View is the page now. The maps are never changed afterwards.
func (p *Page) View() (object, uint64) { p.mu.Lock(); defer p.mu.Unlock(); return p.blocks, p.rev }
