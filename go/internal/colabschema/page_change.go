package colabschema

import (
	"encoding/json"
	"maps"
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
//   - Version: a block's content as it was before that revision's change;
//   - Edit: any other edit, as EditContent takes it.
//
// One with only an ID is the rest of a change whose place is gone.
type PageOp struct {
	ID      string         `json:"id,omitempty"`
	Cell    string         `json:"cell,omitempty"`
	Text    Delta          `json:"text,omitempty"`
	Format  *TextFormat    `json:"format,omitempty"`
	Version uint64         `json:"version,omitempty"`
	Edit    map[string]any `json:"edit,omitempty"`
}

// TextFormat sets one mark on a range, or clears it.
type TextFormat struct {
	From  int    `json:"from"`
	To    int    `json:"to"`
	Mark  string `json:"mark"`
	Value any    `json:"value"`
}

// PageChange is what a writer sends. Number counts its changes from 1, and
// Base is the revision its operations were made on.
type PageChange struct {
	Number uint64   `json:"number"`
	Base   uint64   `json:"base"`
	Ops    []PageOp `json:"ops"`
}

// AppliedChange is a change as the owner made it, at its place in the page's
// order.
type AppliedChange struct {
	Revision uint64      `json:"revision"`
	Writer   string      `json:"writer,omitempty"`
	Number   uint64      `json:"number,omitempty"`
	Ops      []AppliedOp `json:"ops"`
}

// AppliedOp takes a reader from one revision to the next. Put is a whole part
// of the page: "html", "meta" or a block. Moves says how its texts changed, by
// cell, for changes that were made on the text before. A Gone block left the
// page. A Hidden operation is on a block that is gone: it is not applied, and
// only moves operations that a reader still has on the way to that block.
type AppliedOp struct {
	ID     string           `json:"id"`
	Cell   string           `json:"cell,omitempty"`
	Text   Delta            `json:"text,omitempty"`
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
func Rebase(ops []PageOp, writer string, since []AppliedChange) []PageOp {
	for _, c := range since {
		for _, theirs := range c.Ops {
			ops, _ = Over(ops, theirs, writer < c.Writer)
		}
	}
	return ops
}

// Over moves operations over one applied one, and that one over them.
func Over(ops []PageOp, theirs AppliedOp, left bool) ([]PageOp, AppliedOp) {
	moves := maps.Clone(theirs.Moves)
	if theirs.Text != nil {
		moves = map[string]Delta{theirs.Cell: theirs.Text}
	}
	if len(moves) == 0 {
		return ops, theirs
	}
	out := slices.Clone(ops)
	for i, op := range out {
		move := moves[op.Cell]
		if op.ID != theirs.ID || len(move) == 0 {
			continue
		}
		switch {
		case op.Text != nil:
			out[i].Text = op.Text.Over(move, left)
			moves[op.Cell] = move.Over(op.Text, !left)
		case op.Format != nil:
			f := *op.Format
			f.From, f.To = move.Place(f.From, true), move.Place(f.To, false)
			out[i].Format = &f
		}
	}
	if theirs.Text != nil {
		theirs.Text = moves[theirs.Cell]
	} else {
		theirs.Moves = moves
	}
	return out, theirs
}

// PageResult is a page after one change.
type PageResult struct {
	Page     PageState
	Hidden   map[string]HiddenBlock // deleted blocks, which are off the page
	Off      map[string]any         // the same blocks
	Ops      []AppliedOp
	Replaced map[string]any  // blocks as they were, where the change took content away
	Typed    map[string]bool // of those, the ones that only typing changed
}

// ApplyChange makes a change on a page: all of it, or nothing. trash is the
// page's deleted blocks if the change needs them, see DeletedFor, and versions
// are the earlier blocks its Version operations bring back, in their order.
// The limits of the whole page are the caller's.
func ApplyChange(p PageState, trash map[string]any, ops []PageOp, attribution map[string]any, versions []map[string]any) (PageResult, error) {
	if len(ops) == 0 || len(ops) > 256 || !validProjectionAttribution(attribution) {
		return PageResult{}, ErrInvalid
	}
	before := p
	before.Blocks = maps.Clone(p.Blocks)
	maps.Copy(before.Blocks, trash)
	now, edited := before, map[string]bool{}
	var done []AppliedOp
	for _, op := range ops {
		was := now
		var err error
		switch {
		case op.Edit != nil:
			now, err = editPage(now, op.Edit, attribution)
		case op.Version > 0 && len(versions) > 0:
			now.Blocks, err = withBlock(now.Blocks, op.ID, func(b fieldsMap) error { return bringBack(b, versions[0]) })
			versions = versions[1:]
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
		case op.ID != "" && op.Version == 0:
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
	return settle(p, before, now, done, edited), nil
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
		next, _, err := editText(value, fieldsMap{"format": format}, "", nil)
		target[field] = next
		return err
	}
	hunks, err := op.Text.hunks(len([]rune(stringOf(value["s"]))))
	if err == nil {
		target[field] = spliceText(value, hunks)
	}
	return err
}

// keptProps belong to a block, not to one version of it: a topic's code, and
// the rounds of a question that people answered.
var keptProps = []string{"code", "round", "rounds"}

// bringBack gives a block its earlier type, properties and text.
func bringBack(block, old fieldsMap) error {
	if (block["type"] == "card") != (old["type"] == "card") || (block["type"] == "table") != (old["type"] == "table") {
		return ErrInvalid // it has blocks under it
	}
	props := maps.Clone(obj(old["props"]))
	for _, key := range keptProps {
		put(props, key, obj(block["props"])[key])
	}
	block["type"], block["props"] = old["type"], props
	put(block, "text", old["text"])
	put(block, "cells", old["cells"])
	return nil
}

// editPage makes a structured edit. Only changed blocks are checked again.
func editPage(p PageState, structured, attribution fieldsMap) (PageState, error) {
	body := obj(structured["body"])
	switch structured["kind"] {
	case "conversion", "purge", nil:
		return p, ErrInvalid
	case "blocks":
		blocks, err := changeBlocks(p.Blocks, body, attribution, nil)
		if err != nil {
			return p, err
		}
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
