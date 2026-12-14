package colabdecoder

import (
	"encoding/json"
	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

type object = map[string]any

func asObject(v any) object { m, _ := v.(object); return m }

// Plan with unlocked reads. The transaction holds ygo's write lock, including
// when it attaches a preliminary map or text to its parent.
type mutation func(*crdt.Transaction)

func patchMap(m *crdt.YMap, kind string, before, after object) ([]mutation, error) {
	var ops []mutation
	for _, k := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[k]; !ok {
			ops = append(ops, func(tx *crdt.Transaction) { m.Delete(tx, k) })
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
		case kind == "blocks" || kind == "block" && (k == "props" || k == "cells"):
			child, _ := current.(*crdt.YMap)
			if child == nil {
				child = crdt.NewMapPrelim()
				ops = append(ops, func(tx *crdt.Transaction) { m.Set(tx, k, child) })
			}
			sub := k
			if kind == "blocks" {
				sub = "block"
			}
			changes, err := patchMap(child, sub, asObject(old), asObject(v))
			if err != nil {
				return nil, err
			}
			ops = append(ops, changes...)
		case kind == "cells" || kind == "block" && k == "text":
			text, _ := current.(*crdt.YText)
			if text == nil {
				text = crdt.NewTextPrelim()
				ops = append(ops, func(tx *crdt.Transaction) { m.Set(tx, k, text) })
			}
			ops = append(ops, patchText(text, asObject(old), asObject(v)))
		default:
			value, ok := anyFromJSON(v)
			if !ok {
				return nil, ErrInvalidInput
			}
			ops = append(ops, func(tx *crdt.Transaction) { m.Set(tx, k, value) })
		}
	}
	return ops, nil
}

func patchText(text *crdt.YText, old, next object) mutation {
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
	removed := len(utf16.Encode(a[left : len(a)-right]))
	inserted := string(b[left : len(b)-right])
	reset := crdt.Attributes{}
	previous, _ := old["marks"].([]any)
	for _, mark := range previous {
		reset[asObject(mark)["mark"].(string)] = nil
	}
	return func(tx *crdt.Transaction) {
		if removed > 0 {
			text.Delete(tx, offsets[left], removed)
		}
		if inserted != "" {
			text.Insert(tx, offsets[left], inserted, crdt.Attributes{})
		}
		if len(reset) > 0 && len(b) > 0 {
			text.Format(tx, 0, offsets[len(b)], reset)
		}
		for _, raw := range next["marks"].([]any) {
			mark := asObject(raw)
			from, _ := mark["from"].(json.Number).Int64()
			to, _ := mark["to"].(json.Number).Int64()
			value := mark["value"]
			if value == nil {
				value = true
			}
			text.Format(tx, offsets[from], offsets[to]-offsets[from], crdt.Attributes{mark["mark"].(string): value})
		}
	}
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

// Replay every emitted delta in a second fresh document before release.
func changeContent(d *crdt.Doc, inputs [][]byte, before, next object, chunk int) ([][]byte, error) {
	if colabschema.ValidateContent(next) != nil || chunk < 1024 || chunk > updateBytes-1024 {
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
	html := d.GetText("html")
	source := next["html"].(string)
	if before["html"] != source {
		length := len(utf16.Encode([]rune(before["html"].(string))))
		offset := 0
		if strings.HasPrefix(source, before["html"].(string)) {
			offset = length
			source = source[len(before["html"].(string)):]
		} else if length > 0 {
			ops = append(ops, func(tx *crdt.Transaction) { html.Delete(tx, 0, length) })
		}
		for len(source) > 0 {
			n := min(len(source), chunk)
			for n < len(source) && !utf8.RuneStart(source[n]) {
				n--
			}
			part, index := source[:n], offset
			ops = append(ops, func(tx *crdt.Transaction) { html.Insert(tx, index, part, nil) })
			source = source[n:]
			offset += len(utf16.Encode([]rune(part)))
		}
	}
	if len(ops) > 1 && len(next["html"].(string)) <= chunk {
		changes := ops
		ops = []mutation{func(tx *crdt.Transaction) {
			for _, op := range changes {
				op(tx)
			}
		}}
	}
	var updates [][]byte
	total := 0
	for _, op := range ops {
		state := d.StateVector()
		d.Transact(op, nil)
		raw, err := canonicalUpdate(crdt.EncodeStateAsUpdateV1(d, state))
		total += len(raw)
		if err != nil || len(raw) > updateBytes || total > 4<<20 || len(updates) >= 200 {
			return nil, ErrRejected
		}
		updates = append(updates, raw)
	}
	_, view, err := contentDoc(append(slices.Clone(inputs), updates...))
	if err != nil || !reflect.DeepEqual(view, next) {
		return nil, ErrRejected
	}
	return updates, nil
}
