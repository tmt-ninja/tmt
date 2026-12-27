package colabschema

import (
	"encoding/json"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
)

// PageState is a page of blocks as its owner holds it. Its parts are never
// changed in place: a change makes new ones.
type PageState struct {
	HTML   string         `json:"html"`
	Meta   map[string]any `json:"meta"`
	Blocks map[string]any `json:"blocks"`
}

// PageOp is one operation of a change, on exactly one of these:
//   - Text or Format: the text of a block, or of one cell of a table row;
//   - Split: the text of a block from a place on, which goes to a new block;
//   - Edit: any other edit, as EditContent takes it.
//
// One with only an ID is the rest of a change whose place is gone.
type PageOp struct {
	ID     string         `json:"id,omitempty"`
	Cell   string         `json:"cell,omitempty"`
	Text   Delta          `json:"text,omitempty"`
	Format *TextFormat    `json:"format,omitempty"`
	Split  *TextSplit     `json:"split,omitempty"`
	Edit   map[string]any `json:"edit,omitempty"`
}

// PageChangeOps is the most operations that a writer may put in one change.
const PageChangeOps = 256

// TextSplit cuts a block at a place. What the text holds from there on when the
// owner makes the change goes to a new block right after it, of the same type.
type TextSplit struct {
	At  int    `json:"at"`
	New string `json:"new"`
}

// TextFormat sets one mark on a range, or clears it.
type TextFormat struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Mark  string `json:"mark"`
	Value any    `json:"value"`
}

// PageChange is what a writer sends. Number counts its changes from 1, and
// Base is the revision its operations were made on. With Follows its writer
// knows AppliedOp.To, and its operations go along with letters that a split
// moved. For a writer from before that, they stay in the block that was cut.
type PageChange struct {
	Number  uint64   `json:"number"`
	Base    uint64   `json:"base"`
	Follows bool     `json:"follows,omitempty"`
	Ops     []PageOp `json:"ops"`
}

// AppliedChange is a change as the owner made it, at its place in the page's
// order.
type AppliedChange struct {
	Revision uint64      `json:"revision"`
	Writer   string      `json:"writer,omitempty"`
	Number   uint64      `json:"number,omitempty"`
	Ops      []AppliedOp `json:"ops"`
	// Blocks tells who sends the change on that a block left the page or came
	// back. It is not kept.
	Blocks bool `json:"-"`
}

// AppliedOp takes a reader from one revision to the next. Put is a whole part
// of the page: "html", "meta" or a block. Moves says how its texts changed, by
// cell, for changes that were made on the text before. A Gone block left the
// page. To names the block that got the letters which Text deletes, the whole
// end of the text; the block itself comes as the next Put. A Hidden operation
// is on a block that is gone: it is not applied, and
// only moves operations that a reader still has on the way to that block.
type AppliedOp struct {
	ID     string           `json:"id"`
	Cell   string           `json:"cell,omitempty"`
	Text   Delta            `json:"text,omitempty"`
	To     string           `json:"to,omitempty"`
	Format *TextFormat      `json:"format,omitempty"`
	Put    any              `json:"put,omitempty"`
	Moves  map[string]Delta `json:"moves,omitempty"`
	Gone   bool             `json:"gone,omitempty"`
	Hidden bool             `json:"hidden,omitempty"`
}

// Shown is the change as readers get it. Of text in a deleted block they get
// its length, not its letters.
func (c AppliedChange) Shown() AppliedChange {
	c.Ops = slices.Clone(c.Ops)
	for i, op := range c.Ops {
		if !op.Hidden {
			continue
		}
		op.Text, op.Moves = op.Text.blank(), maps.Clone(op.Moves)
		for cell, move := range op.Moves {
			op.Moves[cell] = move.blank()
		}
		c.Ops[i] = op
	}
	return c
}

// Rebase moves operations over every change stored since they were made.
// Where two writers insert at one place, the smaller name comes first.
// follows is PageChange.Follows. It refuses a change that what others did
// makes very large: made again on the page as it is now, it is small.
func Rebase(ops []PageOp, writer string, since []AppliedChange, follows bool) ([]PageOp, error) {
	work := moveSteps
	for _, c := range since {
		for _, theirs := range c.Ops {
			if !follows {
				theirs.To = ""
			}
			ops, _ = over(ops, theirs, writer < c.Writer, &work)
			if work < 0 || len(ops) > movedOps {
				return nil, errMoved
			}
		}
	}
	return ops, nil
}

// movedOps is the most operations of one change after it was moved, and
// moveSteps the work of moving it. People stay far below both.
const movedOps, moveSteps = 8 * PageChangeOps, 4_000_000

var errMoved = &BlockRefused{Code: "COLAB_CAPACITY", Reason: "the text was changed in too many places since this change was made; make it again on the page as it is now"}

// Over moves operations over one applied one, and that one over them. Either
// can become several where the other split the text.
func Over(ops []PageOp, theirs AppliedOp, left bool) ([]PageOp, []AppliedOp) {
	work := math.MaxInt
	return over(ops, theirs, left, &work)
}

// over stops in the middle when work is used up, and its result has no use then.
func over(ops []PageOp, theirs AppliedOp, left bool, work *int) ([]PageOp, []AppliedOp) {
	if len(theirs.Text) == 0 && len(theirs.Moves) == 0 || !slices.ContainsFunc(ops, func(op PageOp) bool { return op.ID == theirs.ID }) {
		return ops, []AppliedOp{theirs}
	}
	return overAll(ops, []AppliedOp{theirs}, left, work)
}

func overAll(ops []PageOp, theirs []AppliedOp, left bool, work *int) (out []PageOp, _ []AppliedOp) {
	for _, op := range ops {
		mine, after := []PageOp{op}, []AppliedOp(nil)
		for _, t := range theirs {
			if *work < 0 {
				return nil, nil
			}
			var ts []AppliedOp
			if len(mine) == 1 {
				*work -= 1 + len(mine[0].Text) + len(t.Text)
				mine, ts = overOne(mine[0], t, left)
			} else {
				mine, ts = overAll(mine, []AppliedOp{t}, left, work)
			}
			after = append(after, ts...)
		}
		out, theirs = append(out, mine...), after
	}
	return out, theirs
}

func overOne(op PageOp, theirs AppliedOp, left bool) ([]PageOp, []AppliedOp) {
	move := theirs.Moves[op.Cell]
	if theirs.Text != nil {
		move = nil
		if op.Cell == theirs.Cell {
			move = theirs.Text
		}
	}
	if op.ID != theirs.ID || len(move) == 0 {
		return []PageOp{op}, []AppliedOp{theirs}
	}
	if theirs.To != "" {
		return overSplit(op, theirs)
	}
	switch {
	case op.Text != nil:
		op.Text, move = op.Text.Over(move, left), move.Over(op.Text, !left)
	case op.Format != nil:
		f := *op.Format
		f.From, f.To = move.Place(f.From, true), move.Place(f.To, false)
		op.Format = &f
	case op.Split != nil:
		head, tail := move.cut(op.Split.At)
		// Their part of what this split moves. Of a block that they sent whole
		// it only says how the text changed.
		rest := AppliedOp{ID: op.Split.New, Text: tail, Hidden: theirs.Hidden || theirs.Text == nil}
		op.Split = &TextSplit{At: op.Split.At + head.growth(), New: op.Split.New}
		mine := []PageOp{op}
		if theirs = theirs.with(op.Cell, head); len(tail) > 0 {
			return mine, []AppliedOp{theirs, rest}
		}
		return mine, []AppliedOp{theirs}
	}
	return []PageOp{op}, []AppliedOp{theirs.with(op.Cell, move)}
}

// overSplit is for theirs that took the end of the text to another block.
// What op does up to the cut stays, and the rest goes along.
func overSplit(op PageOp, theirs AppliedOp) ([]PageOp, []AppliedOp) {
	at, moved := 0, 0
	for _, s := range theirs.Text {
		at, moved = at+s.Keep, moved+s.Delete
	}
	along := PageOp{ID: theirs.To}
	switch {
	case op.Text != nil:
		op.Text, along.Text = op.Text.cut(at)
		at, moved = at+op.Text.growth(), moved+along.Text.growth()
		theirs.Text = Delta{}.add(Step{Keep: at}).add(Step{Delete: moved})
		if len(along.Text) == 0 {
			return []PageOp{op}, []AppliedOp{theirs}
		}
		if len(op.Text) == 0 {
			return []PageOp{along}, []AppliedOp{theirs}
		}
	case op.Format != nil && op.Format.To > at:
		f, g := *op.Format, *op.Format
		f.To = at
		g.From, g.To = max(g.From-at, 0), g.To-at
		op.Format, along.Format = &f, &g
		if f.From >= f.To {
			return []PageOp{along}, []AppliedOp{theirs}
		}
	case op.Split != nil && op.Split.At > at:
		along.Split = &TextSplit{At: op.Split.At - at, New: op.Split.New}
		theirs.Text = Delta{}.add(Step{Keep: at}).add(Step{Delete: along.Split.At})
		return []PageOp{along}, []AppliedOp{theirs}
	case op.Split != nil:
		// Theirs is in what this split moves.
		theirs.ID = op.Split.New
		theirs.Text = Delta{}.add(Step{Keep: at - op.Split.At}).add(Step{Delete: moved})
		return []PageOp{op}, []AppliedOp{theirs}
	default:
		return []PageOp{op}, []AppliedOp{theirs}
	}
	return []PageOp{op, along}, []AppliedOp{theirs}
}

// with is the operation with another change of one text.
func (op AppliedOp) with(cell string, change Delta) AppliedOp {
	if op.Text != nil {
		op.Text = change
		return op
	}
	op.Moves = maps.Clone(op.Moves)
	op.Moves[cell] = change
	return op
}

// PageResult is a page after one change.
type PageResult struct {
	Page     PageState
	Hidden   map[string]HiddenBlock // deleted blocks, which are off the page
	Off      map[string]any         // the same blocks
	Ops      []AppliedOp
	Replaced map[string]any  // blocks as they were, where the change took content away
	Typed    map[string]bool // of those, the ones that only typing changed
	Receipt  BlockReceipt    // what the edits of blocks did
}

// ApplyChange makes a change on a page: all of it, or nothing. Moved over
// others' splits it can have more than PageChangeOps, which the caller checks
// before that. trash is the
// page's deleted blocks if the change needs them, see DeletedFor. The limits of the whole page are the caller's.
func ApplyChange(p PageState, trash map[string]any, ops []PageOp, attribution map[string]any) (PageResult, error) {
	if len(ops) == 0 || !validProjectionAttribution(attribution) {
		return PageResult{}, ErrInvalid
	}
	// A change may bring several batches, and together they are one.
	count := 0
	for _, op := range ops {
		batch, _ := obj(op.Edit["body"])["ops"].([]any)
		count += len(batch)
	}
	if count > BlockBatchOps {
		return PageResult{}, tooManyOps(count)
	}
	before := p
	before.Blocks = maps.Clone(p.Blocks)
	maps.Copy(before.Blocks, trash)
	now, edited := before, map[string]bool{}
	var done []AppliedOp
	receipt := BlockReceipt{Ops: []map[string]string{}, Dropped: []map[string]any{}}
	var work batchWork
	for _, op := range ops {
		was := now
		var err error
		switch {
		case op.Split != nil:
			var cut AppliedOp
			if now, cut, err = splitBlock(now, op, attribution, &work, &receipt); err != nil {
				return PageResult{}, err
			}
			if len(cut.Text) > 0 {
				done = append(done, cut)
			}
			was.Blocks = maps.Clone(was.Blocks)
			was.Blocks[op.ID] = now.Blocks[op.ID] // cut says it
		case op.Edit != nil:
			now, err = editPage(now, op.Edit, attribution, &work, &receipt)
		case op.Text != nil || op.Format != nil:
			now.Blocks, err = withBlock(now.Blocks, op.ID, func(b fieldsMap) error { return changeText(now.Blocks, b, op) })
			if err != nil {
				return PageResult{}, err
			}
			op.Text = op.Text.trim()
			if len(op.Text) > 0 || op.Format != nil && op.Format.From < op.Format.To {
				done = append(done, AppliedOp{ID: op.ID, Cell: op.Cell, Text: op.Text, Format: op.Format})
			}
			continue
		case op.ID != "":
			continue // others left nothing of it on its way here
		default:
			err = ErrInvalid
		}
		if err != nil {
			return PageResult{}, err
		}
		for _, change := range differences(was, now) {
			edited[change.ID] = true
			done = append(done, change)
		}
	}
	r := settle(p, before, now, done, edited)
	r.Receipt = receipt
	return r, nil
}

// ReplaceContent is the change that gives a page this content.
func ReplaceContent(p PageState, trash map[string]any, content PageState) PageResult {
	before := p
	before.Blocks = maps.Clone(p.Blocks)
	maps.Copy(before.Blocks, trash)
	content.Blocks = maps.Clone(content.Blocks)
	for id, b := range content.Blocks {
		if reflect.DeepEqual(b, before.Blocks[id]) {
			content.Blocks[id] = before.Blocks[id]
		}
	}
	return settle(p, before, content, differences(before, content), nil)
}

// settle takes the deleted blocks off the page and completes what readers get.
func settle(shown, before, after PageState, done []AppliedOp, edited map[string]bool) PageResult {
	r := PageResult{Page: after, Hidden: HiddenBlocks(after.Blocks), Ops: []AppliedOp{}, Replaced: map[string]any{}, Typed: map[string]bool{}}
	if len(r.Hidden) > 0 {
		r.Page.Blocks, r.Off = maps.Clone(after.Blocks), map[string]any{}
		for id := range r.Hidden {
			r.Off[id] = after.Blocks[id]
			delete(r.Page.Blocks, id)
		}
	}
	come := map[string]bool{} // blocks that a reader got in this change
	for _, op := range done {
		_, hidden := r.Hidden[op.ID]
		held := shown.Blocks[op.ID] != nil || come[op.ID]
		switch {
		case op.Gone && !held:
			continue // it was in the trash, and is now removed
		case hidden, !held && op.Put == nil:
			op.Put, op.Hidden = nil, true
			if op.Text == nil && op.Format == nil && len(op.Moves) == 0 {
				continue
			}
		case op.Put != nil:
			come[op.ID] = true
		}
		r.Ops = append(r.Ops, op)
	}
	for _, id := range slices.Sorted(maps.Keys(r.Page.Blocks)) {
		if shown.Blocks[id] == nil && !come[id] {
			r.Ops = append(r.Ops, AppliedOp{ID: id, Put: r.Page.Blocks[id]})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.Hidden)) {
		if shown.Blocks[id] != nil {
			r.Ops = append(r.Ops, AppliedOp{ID: id, Gone: true})
		}
	}
	for _, op := range done {
		old, now := obj(before.Blocks[op.ID]), obj(after.Blocks[op.ID])
		if old != nil && now != nil && (op.deletes() || takesAway(old, now)) {
			r.Replaced[op.ID], r.Typed[op.ID] = old, !edited[op.ID]
		}
	}
	return r
}

func (op AppliedOp) deletes() bool {
	for _, d := range append(slices.Collect(maps.Values(op.Moves)), op.Text) {
		if slices.ContainsFunc(d, func(s Step) bool { return s.Delete > 0 }) {
			return true
		}
	}
	return false
}

// withBlock is blocks with one of them changed, if it is valid afterwards.
func withBlock(blocks fieldsMap, id string, change func(fieldsMap) error) (fieldsMap, error) {
	old := obj(blocks[id])
	if old == nil {
		return nil, notFound(id)
	}
	block := maps.Clone(old)
	if err := change(block); err != nil {
		return nil, err
	}
	blocks = maps.Clone(blocks)
	return blocks, putBlock(blocks, id, block, titlePoints(old))
}

func changeText(blocks, block fieldsMap, op PageOp) error {
	target, field := block, "text"
	if op.Cell != "" {
		columns, _ := obj(obj(blocks[stringOf(block["parent"])])["props"])["columns"].([]any)
		if block["type"] != blockRow || !slices.ContainsFunc(columns, func(c any) bool { return obj(c)["id"] == op.Cell }) {
			return ErrInvalid
		}
		target, field = maps.Clone(obj(block["cells"])), op.Cell
		block["cells"] = target
		if target[field] == nil {
			target[field] = plain("")
		}
	} else if !has(block, "text") {
		return ErrInvalid
	}
	value := obj(target[field])
	if f := op.Format; f != nil {
		if f.From >= f.To {
			return nil // what it marked is gone
		}
		if op.Cell == "" && !RichBlock(stringOf(block["type"])) {
			return ErrInvalid
		}
		format := fieldsMap{"from": json.Number(strconv.Itoa(f.From)), "to": json.Number(strconv.Itoa(f.To)), "mark": f.Mark, "value": f.Value}
		next, _, err := editText(value, fieldsMap{"format": format}, "", new(batchWork), nil)
		target[field] = next
		return err
	}
	hunks, err := op.Text.hunks(len([]rune(stringOf(value["s"]))))
	if err == nil {
		target[field] = spliceText(value, hunks)
	}
	return err
}

// splitBlock takes a block's text from a place on to a new block after it. The
// operation it returns is for the block that was cut.
func splitBlock(p PageState, op PageOp, attribution fieldsMap, work *batchWork, receipt *BlockReceipt) (PageState, AppliedOp, error) {
	cut := AppliedOp{ID: op.ID, To: op.Split.New}
	old := obj(p.Blocks[op.ID])
	if old == nil {
		return p, cut, notFound(op.ID)
	}
	if op.Cell != "" || op.Text != nil || op.Format != nil || op.Edit != nil || !has(old, "text") {
		return p, cut, ErrInvalid
	}
	text, at := []rune(stringOf(obj(old["text"])["s"])), op.Split.At
	if at < 0 || at > len(text) {
		return p, cut, ErrDelta
	}
	insert := fieldsMap{"op": "insert", "id": op.Split.New, "type": old["type"], "parent": old["parent"], "after": op.ID}
	p, err := editPage(p, fieldsMap{"kind": "blocks", "body": fieldsMap{"ops": []any{insert}}}, attribution, work, receipt)
	if err != nil {
		return p, cut, err
	}
	put := func(id string, from, to int) {
		if err == nil {
			p.Blocks, err = withBlock(p.Blocks, id, func(b fieldsMap) error {
				b["text"] = spliceText(obj(old["text"]), []Hunk{{From: from, To: to}})
				return nil
			})
		}
	}
	put(op.ID, at, len(text))
	put(op.Split.New, 0, at)
	cut.Text = Delta{}.add(Step{Keep: at}).add(Step{Delete: len(text) - at}).trim()
	return p, cut, err
}

// editPage makes a structured edit, and adds what it did with blocks to receipt.
// Only changed blocks are checked again.
func editPage(p PageState, structured, attribution fieldsMap, work *batchWork, receipt *BlockReceipt) (PageState, error) {
	body := obj(structured["body"])
	switch structured["kind"] {
	case "conversion", "purge", "topic", nil:
		return p, ErrInvalid
	case "blocks":
		var did BlockReceipt
		blocks, err := changeBlocks(p.Blocks, body, attribution, work, &did)
		if err != nil {
			return p, err
		}
		receipt.Ops, receipt.Dropped = append(receipt.Ops, did.Ops...), append(receipt.Dropped, did.Dropped...)
		ops := body["ops"].([]any)
		for _, op := range ops {
			if obj(op)["action"] == "add-row" && tableRows(blocks, stringOf(obj(op)["id"])) > blockTableRows {
				return p, errBlockLimit
			}
		}
		if err = checkDiagramChanges(p.Blocks, blocks, ops); err != nil {
			return p, err
		}
		meta := maps.Clone(p.Meta)
		if err = registerQuestions(p.Blocks, blocks, meta, attribution); err != nil {
			return p, err
		}
		if err = editAttachments(p.Blocks, blocks, meta, body["attachments"], p.HTML); err != nil {
			return p, err
		}
		for key, value := range meta {
			if !ValidMetaValue(key, value) {
				return p, ErrInvalid
			}
		}
		p.Meta, p.Blocks = meta, blocks
		return p, nil
	}
	edit := fieldsMap{"kind": structured["kind"], "action": structured["action"], "body": body, "attribution": attribution}
	next, err := EditContent(fieldsMap{"html": p.HTML, "meta": p.Meta, "blocks": fieldsMap{}}, "", nil, nil, nil, edit, nil)
	if err != nil {
		return p, err
	}
	p.Meta = obj(next["meta"])
	return p, nil
}

// differences is what takes a reader from one state to the other.
func differences(before, after PageState) (ops []AppliedOp) {
	if before.HTML != after.HTML {
		ops = append(ops, AppliedOp{ID: "html", Put: after.HTML})
	}
	if !reflect.DeepEqual(before.Meta, after.Meta) {
		ops = append(ops, AppliedOp{ID: "meta", Put: after.Meta})
	}
	for _, id := range slices.Sorted(maps.Keys(after.Blocks)) {
		old, now := obj(before.Blocks[id]), obj(after.Blocks[id])
		if SameBlock(old, now) || reflect.DeepEqual(old, now) {
			continue
		}
		op := AppliedOp{ID: id, Put: now}
		move := func(cell string, from, to any) {
			if d := deltaBetween(stringOf(obj(from)["s"]), stringOf(obj(to)["s"])); len(d) > 0 {
				if op.Moves == nil {
					op.Moves = map[string]Delta{}
				}
				op.Moves[cell] = d
			}
		}
		if old != nil {
			move("", old["text"], now["text"])
			cells := obj(now["cells"])
			for cell, text := range obj(old["cells"]) {
				move(cell, text, cells[cell])
			}
		}
		ops = append(ops, op)
	}
	for _, id := range slices.Sorted(maps.Keys(before.Blocks)) {
		if after.Blocks[id] == nil {
			ops = append(ops, AppliedOp{ID: id, Gone: true})
		}
	}
	return ops
}

// SameBlock reports one block value held twice, without comparing contents.
func SameBlock(a, b map[string]any) bool {
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

// takesAway reports whether a change removed something a person could miss,
// beside text: a mark, a cell, a property or the type.
func takesAway(old, now fieldsMap) bool {
	marks := func(a, b any) bool {
		marked, _ := obj(a)["marks"].([]any)
		return len(marked) > 0 && obj(a)["s"] == obj(b)["s"] && !reflect.DeepEqual(a, b)
	}
	if old["type"] != now["type"] || marks(old["text"], now["text"]) {
		return true
	}
	cells := obj(now["cells"])
	for cell, value := range obj(old["cells"]) {
		if cells[cell] == nil || marks(value, cells[cell]) {
			return true
		}
	}
	props := obj(now["props"])
	for key, value := range obj(old["props"]) {
		if !reflect.DeepEqual(value, props[key]) {
			return true
		}
	}
	return false
}
