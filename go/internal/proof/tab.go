package proof

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// Tab is what a browser keeps of a page: the page as the owner stored it, and
// its own changes that are not in there yet, always moved to fit on top.
type Tab struct {
	Device  string
	Rev     uint64
	Blocks  object
	Pending []Op
	sent    int // how many of Pending are on their way
	seq     uint64
}

var errDiffers = errors.New("the owner placed a change elsewhere than the tab that made it")

// Text is what the editor of a block shows.
func (t *Tab) Text(id string) string {
	value := t.Blocks[id].(object)["text"].(object)
	for _, op := range t.Pending {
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

// Type changes the shown text. The change is made when it is sent.
func (t *Tab) Type(op Op) { t.Pending = append(t.Pending, op) }

// Next is the change to send, or the one to send again after a lost answer.
func (t *Tab) Next() (Change, bool) {
	if t.sent == 0 {
		t.sent = min(len(t.Pending), 200)
	}
	return Change{Seq: t.seq + 1, Base: t.Rev, Ops: append([]Op(nil), t.Pending[:t.sent]...)}, t.sent > 0
}

func (t *Tab) Sending() bool { return t.sent > 0 }

// Take applies the owner's next change.
func (t *Tab) Take(a Applied) error {
	if a.Rev != t.Rev+1 {
		return errors.New("a change is missing")
	}
	mine := a.Device == t.Device && t.sent > 0 && a.Seq == t.seq+1
	if mine {
		at := 0
		for _, op := range t.Pending[:t.sent] {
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
		t.Pending, t.sent, t.seq = append([]Op(nil), t.Pending[t.sent:]...), 0, a.Seq
	}
	blocks := maps.Clone(t.Blocks)
	for _, op := range a.Ops {
		if !mine {
			t.Pending, _ = overOp(t.Pending, op, t.Device < a.Device)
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

// Restart takes the whole page after an absence longer than the owner keeps
// changes for. last is the tab's last change the owner stored. What was typed
// and not stored is merged by comparing texts, as today.
func (t *Tab) Restart(blocks object, rev, last uint64) {
	base := maps.Clone(t.Blocks)
	if t.sent > 0 && last == t.seq+1 {
		for _, op := range t.Pending[:t.sent] {
			if op.Text != nil {
				adopt(base, op)
			}
		}
		t.Pending, t.seq = t.Pending[t.sent:], last
	}
	texts := map[string]bool{}
	var pending, formats []Op
	for i, op := range t.Pending {
		switch {
		case op.Block != nil:
			pending = append(pending, op)
		case op.Format != nil:
			// Where the marked range is in the text shown at the end.
			for _, later := range t.Pending[i+1:] {
				if later.ID == op.ID && later.Text != nil {
					f := op.Format.over(later.Text)
					op.Format = &f
				}
			}
			formats = append(formats, op)
			texts[op.ID] = true
		default:
			texts[op.ID] = true
		}
	}
	for id := range texts {
		value := base[id].(object)["text"].(object)
		from := value["s"].(string)
		for _, op := range t.Pending {
			if op.ID == id && op.Text != nil {
				value = splice(value, op.Text)
			}
		}
		now := blocks[id].(object)["text"].(object)["s"].(string)
		merged, _ := colabschema.MergeText(from, now, value["s"].(string), true)
		if d := between(now, merged); len(d) > 0 {
			pending = append(pending, Op{ID: id, Text: d})
		}
		moved := between(value["s"].(string), merged)
		for _, op := range formats {
			if op.ID == id {
				f := op.Format.over(moved)
				op.Format = &f
				pending = append(pending, op)
			}
		}
	}
	t.Blocks, t.Rev, t.Pending, t.sent = blocks, rev, pending, 0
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
