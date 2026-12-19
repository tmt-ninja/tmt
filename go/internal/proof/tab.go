package proof

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Tab is what a browser keeps of a page: the page as the owner stored it, and
// its own changes that are not in there yet, always moved to fit on top. Every
// field is saved in the browser before anything is sent, so a reload goes on
// where the tab was.
type Tab struct {
	Writer  string  `json:"writer"`
	Met     bool    `json:"met"` // the owner has known this writer
	Rev     uint64  `json:"rev"`
	Blocks  object  `json:"blocks"`
	Seq     uint64  `json:"seq"`     // of the last change known to be stored
	Flight  *Change `json:"flight"`  // the change on its way, exactly as it was sent first
	Moved   []Op    `json:"moved"`   // the same, moved to fit the page now
	Waiting []Op    `json:"waiting"` // made after it
	Drafts  []Draft `json:"drafts"`  // what could not be placed; the person decides
}

// Draft is typing the tab could not place for certain after a long absence.
type Draft struct {
	Block string `json:"block"`
	From  string `json:"from"`  // the text the typing started from
	Shown string `json:"shown"` // what the editor showed
	Ops   []Op   `json:"ops"`   // or other operations on the block
}

var errDiffers = errors.New("the owner placed a change elsewhere than the tab that made it")

func (t *Tab) Save() []byte {
	raw, err := json.Marshal(t)
	if err != nil {
		panic(err)
	}
	return raw
}

func Load(raw []byte) Tab {
	var t Tab
	if err := decodeInto(raw, &t); err != nil {
		panic(err)
	}
	return t
}

func (t *Tab) own() []Op { return append(slices.Clone(t.Moved), t.Waiting...) }

// Text is what the editor of a block shows.
func (t *Tab) Text(id string) string { return shown(t.Blocks, id, t.own()) }

func shown(blocks object, id string, ops []Op) string {
	value := blocks[id].(object)["text"].(object)
	for _, op := range ops {
		if op.ID == id && op.Text != nil {
			value = splice(value, op.Text)
		}
	}
	return value["s"].(string)
}

func splice(value object, d Delta) object {
	hunks, err := d.hunks(len([]rune(value["s"].(string))))
	if err != nil {
		panic(err)
	}
	return colabschema.SpliceText(value, hunks)
}

// Type changes what the tab shows. The change is made when it is sent.
func (t *Tab) Type(op Op) { t.Waiting = append(t.Waiting, op) }

func (t *Tab) Sending() bool { return t.Flight != nil }

// Next is the change to send. After a lost answer it is the first one again,
// as it was.
func (t *Tab) Next() (Change, bool) {
	if t.Flight == nil && len(t.Waiting) > 0 {
		n := min(len(t.Waiting), 200)
		t.Moved, t.Waiting = t.Waiting[:n:n], t.Waiting[n:]
		t.Flight = &Change{Seq: t.Seq + 1, Base: t.Rev, Ops: slices.Clone(t.Moved)}
	}
	if t.Flight == nil {
		return Change{}, false
	}
	return *t.Flight, true
}

// Take applies the owner's next change.
func (t *Tab) Take(a Applied) error {
	if a.Rev != t.Rev+1 {
		return errors.New("a change is missing")
	}
	mine := a.Writer == t.Writer && t.Flight != nil && a.Seq == t.Flight.Seq
	if mine {
		at := 0
		for _, op := range t.Moved {
			if op.Text == nil {
				continue
			}
			for at < len(a.Ops) && a.Ops[at].Text == nil {
				at++
			}
			if at == len(a.Ops) || !same(op, a.Ops[at]) {
				return errDiffers
			}
			at++
		}
		t.Seq, t.Flight, t.Moved = a.Seq, nil, nil
	}
	blocks := maps.Clone(t.Blocks)
	for _, op := range a.Ops {
		if !mine {
			theirs := op
			t.Moved, theirs = overOp(t.Moved, theirs, t.Writer < a.Writer)
			t.Waiting, _ = overOp(t.Waiting, theirs, t.Writer < a.Writer)
		}
		adopt(blocks, op)
	}
	t.Blocks, t.Rev = blocks, a.Rev
	return nil
}

func adopt(blocks object, op Op) {
	if op.Block != nil {
		blocks[op.ID] = op.Block
		return
	}
	next := maps.Clone(blocks[op.ID].(object))
	if op.Format != nil {
		next["text"], _ = colabschema.FormatText(next["text"].(object), plainJSON(op.Format).(object))
	} else {
		next["text"] = splice(next["text"].(object), op.Text)
	}
	blocks[op.ID] = next
}

// Rejoin goes on from what the owner said when the tab came back. next is a
// name for the tab in case the owner no longer knows it.
// Afterwards a tab that is not Met has to join once more.
func (t *Tab) Rejoin(j Joined, next string) error {
	t.Met = j.Known
	if j.Page == nil {
		for _, a := range j.Missed {
			if err := t.Take(a); err != nil {
				return err
			}
		}
		if j.Known {
			if t.Flight != nil {
				// The owner has not stored it, and the connection it was sent on is
				// closed, so it never will. Made again from here it cannot be too old.
				if j.Last >= t.Flight.Seq {
					return errDiffers
				}
				t.Flight = &Change{Seq: t.Flight.Seq, Base: t.Rev, Ops: slices.Clone(t.Moved)}
			}
			return nil
		}
		// Nobody can say whether the change on its way was stored.
		j.Page = t.Blocks
	}
	if t.Rev == 0 {
		t.Blocks, t.Rev = j.Page, j.Rev
		return nil
	}
	base := maps.Clone(t.Blocks)
	own := t.own()
	switch {
	case !j.Known:
		t.Writer, t.Seq = next, 0
		for _, id := range blocksOf(own) {
			t.draft(base, id, own)
		}
		own = nil
	case t.Flight != nil && j.Last == t.Flight.Seq:
		for _, op := range t.Moved { // it was stored, so it is in the page
			if op.Block == nil {
				adopt(base, op)
			}
		}
		t.Seq, own = j.Last, slices.Clone(t.Waiting)
	}
	t.Flight, t.Moved, t.Waiting = nil, nil, nil
	for _, id := range blocksOf(own) {
		t.place(base, j.Page, id, own)
	}
	t.Blocks, t.Rev = j.Page, j.Rev
	return nil
}

func blocksOf(ops []Op) (ids []string) {
	for _, op := range ops {
		if !slices.Contains(ids, op.ID) {
			ids = append(ids, op.ID)
		}
	}
	return ids
}

func (t *Tab) draft(base object, id string, own []Op) {
	d := Draft{Block: id}
	block, _ := base[id].(object)
	if block["text"] != nil {
		d.From, d.Shown = shown(base, id, nil), shown(base, id, own)
	}
	for _, op := range own {
		if op.ID == id && (op.Text == nil || block["text"] == nil) {
			d.Ops = append(d.Ops, op)
		}
	}
	if d.From != d.Shown || len(d.Ops) > 0 {
		t.Drafts = append(t.Drafts, d)
	}
}

// place puts what the tab did to one block on the page as it is now, where
// that is certain: nobody changed the text at or beside the same place.
func (t *Tab) place(base, page object, id string, own []Op) {
	own = slices.DeleteFunc(slices.Clone(own), func(op Op) bool { return op.ID != id })
	now, there := page[id].(object)
	before, had := base[id].(object)
	if !had && !there { // a block of its own
		t.Waiting = append(t.Waiting, own...)
		return
	}
	if !had || !there || now["deleted"] != nil && before["deleted"] == nil {
		t.draft(base, id, own)
		return
	}
	from, text := shown(base, id, nil), shown(page, id, nil)
	mine, theirs := colabschema.TextHunks(from, shown(base, id, own)), colabschema.TextHunks(from, text)
	for _, a := range mine {
		for _, b := range theirs {
			if a.From <= b.To && b.From <= a.To {
				t.draft(base, id, own)
				return
			}
		}
	}
	moved := between(from, text)
	for _, op := range own { // each over what the others made of the text
		ops, rest := overOp([]Op{op}, Op{ID: id, Text: moved}, true)
		t.Waiting, moved = append(t.Waiting, ops[0]), rest.Text
	}
}

func between(from, to string) Delta {
	var d Delta
	at := 0
	for _, h := range colabschema.TextHunks(from, to) {
		d = d.add(Step{Keep: h.From - at}).add(Step{Delete: h.To - h.From}).add(Step{Insert: h.Text})
		at = h.To
	}
	return d
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
