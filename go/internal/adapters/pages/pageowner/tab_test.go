package pageowner

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

type (
	op    = colabschema.PageOp
	delta = colabschema.Delta
	step  = colabschema.Step
)

// tab stands for a browser in this package's random runs; page-channel.ts is
// the real one. It keeps the page as the owner stored it, and its own changes
// that are not in there yet, always moved to fit on top. Every field survives
// a reload, which the real one leaves to its drafts.
type tab struct {
	Writer   string
	Met      bool // the owner has known this writer
	Revision uint64
	Blocks   object
	Number   uint64                  // of the last change known to be stored
	Flight   *colabschema.PageChange // on its way
	Moved    []op                    // the same, moved to fit the page now
	Waiting  []op                    // made after it
	Drafts   []draft                 // what could not be placed; the person decides
}

// draft is typing the tab could not place for certain after a long absence.
type draft struct {
	Block, From, Shown string
	Ops                []op
}

var errDiffers = errors.New("the owner placed a change elsewhere than the tab that made it")

func reload(t tab) tab {
	raw, err := json.Marshal(t)
	if err != nil {
		panic(err)
	}
	var again tab
	if err = decode(raw, &again); err != nil {
		panic(err)
	}
	return again
}

func typed(id string, steps ...step) op { return op{ID: id, Text: steps} }

func edit(ops ...any) op {
	return op{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}
}

func attribution(at uint64) object {
	return object{"writerId": blockID(900), "timeMs": json.Number(num(at))}
}

// make applies operations as anyone who shows the page does.
func makeOps(blocks object, ops ...op) object {
	r, err := colabschema.ApplyChange(colabschema.PageState{Blocks: blocks}, nil, ops, attribution(0))
	if err != nil {
		panic(err)
	}
	return r.Page.Blocks
}

func (t *tab) own() []op { return append(slices.Clone(t.Moved), t.Waiting...) }

func (t *tab) text(id string) string { return shown(t.Blocks, id, t.own()) }

// shown is the text of a block with operations on top.
func shown(blocks object, id string, ops []op) string {
	var mine []op
	for _, o := range ops {
		if o.ID == id && o.Text != nil {
			mine = append(mine, o)
		}
	}
	if len(mine) > 0 {
		blocks = makeOps(object{id: blocks[id], blocks[id].(object)["parent"].(string): blocks[blocks[id].(object)["parent"].(string)]}, mine...)
	}
	return blocks[id].(object)["text"].(object)["s"].(string)
}

func (t *tab) add(o op) { t.Waiting = append(t.Waiting, o) }

// next is the change to send. After a lost answer it is the first one again.
func (t *tab) next() (colabschema.PageChange, bool) {
	if t.Flight == nil && len(t.Waiting) > 0 {
		n := min(len(t.Waiting), 200)
		t.Moved, t.Waiting = t.Waiting[:n:n], t.Waiting[n:]
		t.Flight = &colabschema.PageChange{Number: t.Number + 1, Base: t.Revision, Ops: slices.Clone(t.Moved)}
	}
	if t.Flight == nil {
		return colabschema.PageChange{}, false
	}
	return *t.Flight, true
}

// take applies the owner's next change.
func (t *tab) take(c colabschema.AppliedChange) error {
	if c.Revision != t.Revision+1 {
		return errors.New("a change is missing")
	}
	mine := c.Writer == t.Writer && t.Flight != nil && c.Number == t.Flight.Number
	if mine {
		var placed []delta
		for _, o := range c.Ops {
			if o.Text != nil {
				placed = append(placed, o.Text)
			}
		}
		for _, o := range t.Moved {
			if len(o.Text) == 0 {
				continue
			}
			if len(placed) == 0 || lengths(o.Text) != lengths(placed[0]) {
				return errDiffers
			}
			placed = placed[1:]
		}
		t.Number, t.Flight, t.Moved = c.Number, nil, nil
	}
	blocks := maps.Clone(t.Blocks)
	for _, o := range c.Ops {
		if !mine {
			var theirs []colabschema.AppliedOp
			t.Moved, theirs = colabschema.Over(t.Moved, o, t.Writer < c.Writer)
			for _, one := range theirs {
				t.Waiting, _ = colabschema.Over(t.Waiting, one, t.Writer < c.Writer)
			}
		}
		switch {
		case o.Hidden, o.ID == metaPart:
		case o.Gone:
			delete(blocks, o.ID)
		case o.Put != nil:
			blocks[o.ID] = o.Put
		default:
			blocks = makeOps(blocks, op{ID: o.ID, Text: o.Text, Format: o.Format})
		}
	}
	t.Blocks, t.Revision = blocks, c.Revision
	return nil
}

// lengths is a change without its letters, as it is told for a deleted block.
func lengths(d delta) string {
	d = slices.Clone(d)
	for i := range d {
		d[i].Insert = strings.Repeat(" ", utf8.RuneCountInString(d[i].Insert))
	}
	raw, _ := json.Marshal(d)
	return string(raw)
}

// rejoin goes on from what the owner said when the tab came back. next is a
// name for the tab in case the owner no longer knows it. Afterwards a tab that
// was not met has to join once more.
func (t *tab) rejoin(j Joined, next string) error {
	t.Met = j.Known
	var page object
	if j.Page != nil {
		page = j.Page.Blocks
	} else {
		for _, c := range j.Missed {
			if err := t.take(c); err != nil {
				return err
			}
		}
		if j.Known {
			if t.Flight != nil {
				// The owner has not stored it, and the connection it was sent on is
				// closed, so it never will. Made again from here it cannot be too old.
				if j.Last >= t.Flight.Number {
					return errDiffers
				}
				t.Flight = &colabschema.PageChange{Number: t.Flight.Number, Base: t.Revision, Ops: slices.Clone(t.Moved)}
			}
			return nil
		}
		// Nobody can say whether the change on its way was stored.
		page = t.Blocks
	}
	if t.Revision == 0 {
		t.Blocks, t.Revision = page, j.Revision
		return nil
	}
	base, own := maps.Clone(t.Blocks), t.own()
	switch {
	case !j.Known:
		t.Writer, t.Number = next, 0
		for _, id := range blocksOf(own) {
			t.keep(base, id, own)
		}
		own = nil
	case t.Flight != nil && j.Last == t.Flight.Number:
		for _, o := range t.Moved { // it was stored, so it is in the page
			if o.Edit == nil && base[o.ID] != nil {
				base = makeOps(base, o)
			}
		}
		t.Number, own = j.Last, slices.Clone(t.Waiting)
	}
	t.Flight, t.Moved, t.Waiting = nil, nil, nil
	for _, id := range blocksOf(own) {
		t.place(base, page, id, own)
	}
	t.Blocks, t.Revision = page, j.Revision
	return nil
}

func blocksOf(ops []op) (ids []string) {
	for _, o := range ops {
		if !slices.Contains(ids, o.ID) {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

func (t *tab) keep(base object, id string, own []op) {
	d := draft{Block: id}
	if base[id] != nil {
		d.From, d.Shown = shown(base, id, nil), shown(base, id, own)
	}
	for _, o := range own {
		if o.ID == id && (o.Text == nil || base[id] == nil) {
			d.Ops = append(d.Ops, o)
		}
	}
	if d.From != d.Shown || len(d.Ops) > 0 {
		t.Drafts = append(t.Drafts, d)
	}
}

// place puts what the tab did to one block on the page as it is now, where that
// is certain: nobody changed the text at or beside the same place.
func (t *tab) place(base, page object, id string, own []op) {
	own = slices.DeleteFunc(slices.Clone(own), func(o op) bool { return o.ID != id })
	if base[id] == nil || page[id] == nil {
		t.keep(base, id, own)
		return
	}
	from, text := shown(base, id, nil), shown(page, id, nil)
	mine, theirs := colabschema.TextHunks(from, shown(base, id, own)), colabschema.TextHunks(from, text)
	for _, a := range mine {
		for _, b := range theirs {
			if a.From <= b.To && b.From <= a.To {
				t.keep(base, id, own)
				return
			}
		}
	}
	var moved delta
	at := 0
	for _, h := range theirs {
		for _, s := range []step{{Keep: h.From - at}, {Delete: h.To - h.From}, {Insert: h.Text}} {
			if s != (step{}) {
				moved = append(moved, s)
			}
		}
		at = h.To
	}
	rest := colabschema.AppliedOp{ID: id, Text: moved}
	for _, o := range own { // each over what the others made of the text
		ops, after := colabschema.Over([]op{o}, rest, true)
		t.Waiting, rest = append(t.Waiting, ops[0]), after[0]
	}
}
