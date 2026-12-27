package colabdecoder

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"maps"
	"math"
	"reflect"
	"slices"
	"unicode/utf16"
	"unicode/utf8"
)

type object = map[string]any

func asObject(v any) object { m, _ := v.(object); return m }

// Plan with unlocked reads. The transaction holds ygo's write lock, including
// when it attaches a preliminary map or text to its parent.
type mutation struct {
	// size estimates the bytes this change adds to an update.
	size  int
	apply func(*crdt.Transaction)
	// apart says that a block is valid without this change to it, so another
	// update may bring it.
	apart bool
}

func joined(ops []mutation) mutation {
	all := mutation{apply: func(tx *crdt.Transaction) {
		for _, op := range ops {
			op.apply(tx)
		}
	}}
	for _, op := range ops {
		all.size += op.size
	}
	return all
}

// itemBytes is a generous allowance for one struct's IDs and parent.
const itemBytes = 64

// patchBlocks changes the blocks so that between any two changes the page is
// valid: a browser takes each update by itself and stops at a page with half a
// block, or with a block in one that is not there (#9118).
func patchBlocks(m *crdt.YMap, before, after object) ([]mutation, error) {
	const deepest = 4 // a row of a table of a card of a topic
	depth := func(all object, id string) (n int) {
		for n < deepest && all[id] != nil {
			id, _ = asObject(all[id])["parent"].(string)
			n++
		}
		return n
	}
	// What holds others comes before them, and goes or changes its type after
	// they left.
	archived := func(b object) bool { return b["type"] == "topic" && asObject(b["props"])["archived"] != nil }
	rank := func(id string) int {
		was, is := asObject(before[id]), asObject(after[id])
		if is != nil && archived(is) && !archived(was) {
			return deepest + 1 // it holds nothing any more
		}
		if was != nil && was["type"] != is["type"] && (was["type"] == "topic" || was["type"] == "card" || was["type"] == "table") {
			return 10 - depth(before, id)
		}
		return depth(after, id)
	}
	ids := slices.AppendSeq(slices.Collect(maps.Keys(before)), maps.Keys(after))
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a, b))
	})
	var ops []mutation
	for _, id := range slices.Compact(ids) {
		was, is := asObject(before[id]), asObject(after[id])
		if is == nil {
			ops = append(ops, mutation{size: itemBytes, apply: func(tx *crdt.Transaction) { m.Delete(tx, id) }})
			continue
		}
		if reflect.DeepEqual(was, is) {
			continue
		}
		var child *crdt.YMap
		if was != nil {
			current, _ := m.Get(id)
			child, _ = current.(*crdt.YMap)
		}
		var block, apart []mutation
		if child == nil {
			child = crdt.NewMapPrelim()
			block = append(block, mutation{size: itemBytes + len(id), apply: func(tx *crdt.Transaction) { m.Set(tx, id, child) }})
		}
		changes, err := patchMap(child, "block", was, is)
		if err != nil {
			return nil, err
		}
		for _, op := range changes {
			// Another type may not take the marks that the text had.
			if op.apart && (was == nil || was["type"] == is["type"]) {
				apart = append(apart, op)
			} else {
				block = append(block, op)
			}
		}
		if whole := joined(block); whole.size <= updateBytes/2 {
			block = []mutation{whole}
		}
		ops = append(append(ops, block...), apart...)
	}
	return ops, nil
}

func patchMap(m *crdt.YMap, kind string, before, after object) ([]mutation, error) {
	if kind == "blocks" {
		return patchBlocks(m, before, after)
	}
	var ops []mutation
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[k]; !ok {
			ops = append(ops, mutation{size: itemBytes, apart: kind == "cells", apply: func(tx *crdt.Transaction) { m.Delete(tx, k) }})
		}
	}
	for _, k := range slices.Sorted(maps.Keys(after)) {
		v := after[k]
		old, exists := before[k]
		if exists && reflect.DeepEqual(old, v) {
			continue
		}
		var current any
		if exists {
			current, _ = m.Get(k)
		}
		switch {
		case kind == "block" && (k == "props" || k == "cells"):
			child, _ := current.(*crdt.YMap)
			if child == nil {
				child = crdt.NewMapPrelim()
				ops = append(ops, mutation{size: itemBytes + len(k), apply: func(tx *crdt.Transaction) { m.Set(tx, k, child) }})
			}
			changes, err := patchMap(child, k, asObject(old), asObject(v))
			if err != nil {
				return nil, err
			}
			ops = append(ops, changes...)
		case kind == "cells" || kind == "block" && k == "text":
			text, _ := current.(*crdt.YText)
			if text == nil {
				text = crdt.NewTextPrelim()
				ops = append(ops, mutation{size: itemBytes + len(k), apart: kind == "cells", apply: func(tx *crdt.Transaction) { m.Set(tx, k, text) }})
			}
			for _, op := range patchText(text, asObject(old), asObject(v)) {
				op.apart = op.apart || kind == "cells" // an empty cell is one too
				ops = append(ops, op)
			}
		default:
			value, ok := anyFromJSON(v)
			if !ok {
				return nil, ErrInvalidInput
			}
			ops = append(ops, mutation{size: itemBytes + len(k) + len(appendJSON(nil, v)), apply: func(tx *crdt.Transaction) { m.Set(tx, k, value) }})
		}
	}
	return ops, nil
}

// patchText changes the text first and then the marks that differ after that, a
// limited number at a time, so that a text with very many marks can be written
// in several updates and one letter typed into it does not set them all again.
func patchText(text *crdt.YText, old, next object) []mutation {
	marks := next["marks"].([]any)
	if old == nil && len(marks) == 0 {
		// Fresh plain text needs neither a diff nor a UTF-16 mark index.
		s := next["s"].(string)
		return []mutation{{size: itemBytes + len(s), apply: func(tx *crdt.Transaction) {
			if s != "" {
				text.Insert(tx, 0, s, crdt.Attributes{})
			}
		}}}
	}
	prev, _ := old["s"].(string)
	a, b := []rune(prev), []rune(next["s"].(string))
	left, right := 0, 0
	for left < min(len(a), len(b)) && a[left] == b[left] {
		left++
	}
	for right < min(len(a), len(b))-left && a[len(a)-1-right] == b[len(b)-1-right] {
		right++
	}
	offsets := make([]int, len(b)+1)
	for i, r := range b {
		offsets[i+1] = offsets[i] + utf16.RuneLen(r)
	}
	var ops []mutation
	if string(a) != string(b) {
		removed := len(utf16.Encode(a[left : len(a)-right]))
		inserted := string(b[left : len(b)-right])
		ops = append(ops, mutation{size: itemBytes + len(inserted), apply: func(tx *crdt.Transaction) {
			if removed > 0 {
				text.Delete(tx, offsets[left], removed)
			}
			if inserted != "" {
				text.Insert(tx, offsets[left], inserted, crdt.Attributes{})
			}
		}})
	}
	previous, _ := old["marks"].([]any)
	had, want := markSpans(previous), markSpans(marks)
	names := slices.Collect(maps.Keys(want))
	for name := range had {
		if want[name] == nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		// Applying each update walks the formatted text again. A new flag
		// only opens and closes a range (true/null), with no previous value
		// to restore. Estimate 32 bytes per end for the V1 origins and
		// framing. Packing still leaves half the update for splits.
		overhead := itemBytes
		if len(had[name]) == 0 && colabschema.IsFlagMark(name) {
			overhead = 32
		}
		changes := changedSpans(had[name], want[name], left, len(a)-right, len(b)-right)
		for len(changes) > 0 {
			var delta []crdt.Delta
			at, size := 0, 0
			for len(changes) > 0 && size < 16<<10 {
				c := changes[0]
				changes = changes[1:]
				if offsets[c.from] > at {
					delta = append(delta, crdt.Delta{Op: crdt.DeltaOpRetain, Retain: offsets[c.from] - at})
				}
				at = offsets[c.to]
				delta = append(delta, crdt.Delta{Op: crdt.DeltaOpRetain, Retain: at - offsets[c.from], Attributes: crdt.Attributes{name: c.value}})
				// A mark is two structs, one at each end, that both name its value.
				size += 2 * (overhead + len(name) + len(appendJSON(nil, c.value)))
			}
			ops = append(ops, mutation{size: size, apart: true, apply: func(tx *crdt.Transaction) { text.ApplyDelta(tx, delta) }})
		}
	}
	return ops
}

// span is a stretch of a text, in characters, and the value one mark has there:
// nil where it has none.
type span struct {
	from, to int
	value    any
}

// markSpans sorts the marks of a checked text by name and place. Those of one
// name never overlap.
func markSpans(marks []any) map[string][]span {
	spans := make(map[string][]span)
	for _, raw := range marks {
		mark := asObject(raw)
		from, _ := mark["from"].(json.Number).Int64()
		to, _ := mark["to"].(json.Number).Int64()
		value := mark["value"]
		if value == nil {
			value = true
		}
		name := mark["mark"].(string)
		spans[name] = append(spans[name], span{int(from), int(to), value})
	}
	for _, s := range spans {
		slices.SortFunc(s, func(a, b span) int { return a.from - b.from })
	}
	return spans
}

// changedSpans is what to set for one mark after the characters from left to
// oldEnd became those from left to newEnd. The new ones took over what stood
// before them, so all of them are set.
func changedSpans(had, want []span, left, oldEnd, newEnd int) []span {
	var kept []span
	for _, s := range had {
		if s.from < left {
			kept = append(kept, span{s.from, min(s.to, left), s.value})
		}
		if s.to > oldEnd {
			kept = append(kept, span{max(s.from, oldEnd) + newEnd - oldEnd, s.to + newEnd - oldEnd, s.value})
		}
	}
	cuts := []int{left, newEnd}
	for _, s := range slices.Concat(kept, want) {
		cuts = append(cuts, s.from, s.to)
	}
	slices.Sort(cuts)
	cuts = slices.Compact(cuts)
	// valueAt is asked from left to right.
	valueAt := func(spans *[]span, at int) any {
		for len(*spans) > 0 && (*spans)[0].to <= at {
			*spans = (*spans)[1:]
		}
		if len(*spans) > 0 && (*spans)[0].from <= at {
			return (*spans)[0].value
		}
		return nil
	}
	var changes []span
	for i := range len(cuts) - 1 {
		from, to := cuts[i], cuts[i+1]
		was, is := valueAt(&kept, from), valueAt(&want, from)
		if was == is && (from < left || from >= newEnd) {
			continue
		}
		if n := len(changes); n > 0 && changes[n-1].to == from && changes[n-1].value == is {
			changes[n-1].to = to
		} else {
			changes = append(changes, span{from, to, is})
		}
	}
	return changes
}

func contentDoc(inputs [][]byte) (*crdt.Doc, object, error) {
	d := crdt.New(crdt.WithGC(false))
	declare(d, "content")
	total := 0
	for _, raw := range inputs {
		total += len(raw)
		if total > MaxStateBytes || crdt.ApplyUpdateV1(d, raw, nil) != nil {
			return nil, nil, ErrRejected
		}
	}
	view, err := project(d, "content")
	return d, view, err
}

// htmlStep removes old text at a UTF-16 offset and inserts new text there.
type htmlStep struct {
	at, remove int
	text       string
}

// changeHTML rewrites only the regions that differ (native child.rs content
// edit): one step per region, last to first so that an edit never moves the
// offset of a region before it. A region's new text is cut into steps of at
// most chunk bytes, the first of which removes the old text. Steps share an
// update until their new text would pass the chunk size.
func changeHTML(html *crdt.YText, old, source string, chunk int) []mutation {
	hunks := colabschema.ContentHunks(old, source)
	starts := make([]int, len(hunks))
	at, units := 0, 0
	for i, hunk := range hunks {
		units += utf16Len(old[at:hunk.Start])
		starts[i], at = units, hunk.Start
	}
	var steps []htmlStep
	for i := len(hunks) - 1; i >= 0; i-- {
		hunk := hunks[i]
		step := htmlStep{at: starts[i], remove: utf16Len(old[hunk.Start : hunk.Start+hunk.Remove])}
		rest := hunk.Insert
		for {
			n := min(len(rest), chunk)
			for n < len(rest) && !utf8.RuneStart(rest[n]) {
				n--
			}
			step.text, rest = rest[:n], rest[n:]
			steps = append(steps, step)
			step = htmlStep{at: step.at + utf16Len(step.text)}
			if rest == "" {
				break
			}
		}
	}
	var ops []mutation
	var group []htmlStep
	inserted := 0
	flush := func() {
		apply := group
		ops = append(ops, mutation{size: inserted, apply: func(tx *crdt.Transaction) {
			for _, step := range apply {
				if step.remove > 0 {
					html.Delete(tx, step.at, step.remove)
				}
				if step.text != "" {
					html.Insert(tx, step.at, step.text, nil)
				}
			}
		}})
		group, inserted = nil, 0
	}
	for _, step := range steps {
		if inserted+len(step.text) > chunk && len(group) > 0 {
			flush()
		}
		inserted += len(step.text)
		group = append(group, step)
	}
	if len(group) > 0 {
		flush()
	}
	return ops
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// pack joins consecutive changes into groups of at most limit estimated
// bytes. A larger change stays alone.
func pack(ops []mutation, limit int) []mutation {
	var groups []mutation
	for start := 0; start < len(ops); {
		end, size := start+1, ops[start].size
		for end < len(ops) && size+ops[end].size <= limit {
			size += ops[end].size
			end++
		}
		groups = append(groups, joined(ops[start:end]))
		start = end
	}
	return groups
}

// errOverUpdate is ErrRejected for a change that one update may not hold.
var errOverUpdate = fmt.Errorf("%w: over one update", ErrRejected)

// changeContent replays every emitted delta in a second fresh document before
// release.
func changeContent(d *crdt.Doc, inputs [][]byte, before, next object, chunk int) ([][]byte, error) {
	return replayedChange(d, inputs, len(inputs) == 0, before, next, chunk)
}

// changeInSteps is changeContent for a change of blocks that may take several
// updates.
func changeInSteps(d *crdt.Doc, inputs [][]byte, before, next object, chunk int) ([][]byte, error) {
	return replayedChange(d, inputs, true, before, next, chunk)
}

func replayedChange(d *crdt.Doc, inputs [][]byte, steps bool, before, next object, chunk int) ([][]byte, error) {
	if colabschema.ValidateContent(next) != nil {
		return nil, ErrInvalidInput
	}
	updates, err := contentUpdates(d, len(inputs) == 0, steps, before, next, chunk)
	if errors.Is(err, errOverUpdate) && !steps && next["blocks"] != nil {
		// d has a part of the change by now.
		if d, _, err = contentDoc(inputs); err == nil {
			updates, err = contentUpdates(d, len(inputs) == 0, true, before, next, chunk)
		}
	}
	if err != nil {
		return nil, err
	}
	_, view, err := contentDoc(append(slices.Clone(inputs), updates...))
	if err != nil || !reflect.DeepEqual(view, next) {
		return nil, ErrRejected
	}
	return updates, nil
}

// contentUpdates makes the change from before to next, a checked view, in d,
// which shows before, and returns it as updates. An edit of blocks is one
// update, so a reader never shows half of it. With steps, a change of blocks
// over one update is written in several: nobody reads the steps of a fresh
// document, those of a write-back were edits of their own, and an edit that one
// update may not hold (errOverUpdate) has no other way.
func contentUpdates(d *crdt.Doc, fresh, steps bool, before, next object, chunk int) ([][]byte, error) {
	if chunk < 1024 || chunk > updateBytes-1024 {
		return nil, ErrInvalidInput
	}
	var ops []mutation
	for _, root := range []string{"meta", "blocks"} {
		if reflect.DeepEqual(before[root], next[root]) {
			continue
		}
		changes, err := patchMap(d.GetMap(root), root, asObject(before[root]), asObject(next[root]))
		if err != nil {
			return nil, err
		}
		ops = append(ops, changes...)
	}
	if old, source := before["html"].(string), next["html"].(string); old != source {
		ops = append(ops, changeHTML(d.GetText("html"), old, source, chunk)...)
	}
	limit := 4 << 20
	if fresh {
		limit = MaxStateBytes // the one baseline update, not a recent tail
	}
	if steps && next["blocks"] != nil {
		// Half the cap leaves room for what the estimate misses.
		ops = pack(ops, chunk/2)
	} else if len(next["html"].(string)) <= chunk {
		ops = pack(ops, math.MaxInt)
	}
	var updates [][]byte
	total := 0
	for _, op := range ops {
		raw, err := changeUpdate(d, op.apply)
		total += len(raw)
		if err == nil && len(raw) > updateBytes {
			return nil, errOverUpdate
		}
		if err != nil || total > limit || len(updates) >= 200 {
			return nil, ErrRejected
		}
		updates = append(updates, raw)
	}
	return updates, nil
}
