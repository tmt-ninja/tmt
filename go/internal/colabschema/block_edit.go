package colabschema

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func stringOf(v any) string { s, _ := v.(string); return s }

const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func digit(s string, missing int) int {
	if len(s) == 0 {
		return missing
	}
	return strings.IndexByte(digits, s[0])
}
func midpoint(a, b string) string {
	low, high := digit(a, 0), digit(b, len(digits))
	switch {
	case low == high:
		return b[:1] + midpoint(a[min(1, len(a)):], b[1:])
	case high-low > 1:
		return string(digits[(low+high)/2])
	case len(b) > 1:
		return b[:1]
	default:
		return string(digits[low]) + midpoint(a[min(1, len(a)):], "")
	}
}
func between(a, b string) string {
	if a == "" && b == "" {
		return "V"
	}
	if b <= a {
		if strings.HasSuffix(a, "z") {
			return a + "1"
		}
		return a[:len(a)-1] + string(digits[digit(a[len(a)-1:], 0)+1])
	}
	if a == "" {
		rest := strings.TrimLeft(b, "0")
		prefix := b[:len(b)-len(rest)]
		if rest[0] == '1' {
			return prefix + "0z"
		}
		return prefix + string(digits[digit(rest, 0)-1])
	}
	return midpoint(a, b)
}
func place(blocks fieldsMap, id, parent string, op fieldsMap) string {
	var ids []string
	for k, v := range blocks {
		if k != id && obj(v)["parent"] == parent {
			ids = append(ids, k)
		}
	}
	pos := func(k string) string { return stringOf(obj(blocks[k])["pos"]) }
	slices.SortFunc(ids, func(a, b string) int { return cmp.Or(cmp.Compare(pos(a), pos(b)), cmp.Compare(a, b)) })
	index := len(ids)
	if after, found := op["after"]; found {
		index = 0
		if after != nil {
			index = slices.Index(ids, stringOf(after)) + 1
			if index == 0 {
				return ""
			}
		}
	}
	var a, b string
	if index > 0 {
		a = pos(ids[index-1])
	}
	if index < len(ids) {
		b = pos(ids[index])
	}
	return between(a, b)
}
func plain(s string) fieldsMap { return fieldsMap{"s": s, "marks": []any{}} }

// BlockReceipt is produced by the owner while computing the expected
// projection. The decoder cannot supply or modify an operation receipt.
type BlockReceipt struct {
	Ops     []map[string]string `json:"ops"`
	Dropped []map[string]any    `json:"droppedHunks"`
}

func (r *BlockReceipt) note(id string, op fieldsMap) {
	if r == nil {
		return
	}
	name := stringOf(op["op"])
	if name == "table" {
		action := stringOf(op["action"])
		name += "." + action
		switch action {
		case "add-row", "remove-row", "set-cell":
			id = stringOf(op["row"])
		}
	}
	r.Ops = append(r.Ops, map[string]string{"op": name, "id": id})
}

// editText applies one text edit and returns the spans it wrote, where they
// landed, so a writer's Markdown and bare URLs convert only there.
func editText(value, op fieldsMap, id string, receipt *BlockReceipt) (fieldsMap, [][2]int, error) {
	current := stringOf(value["s"])
	text := []rune(current)
	attrs := make([][]string, len(marks))
	list, _ := value["marks"].([]any)
	for _, raw := range list {
		m := obj(raw)
		i := slices.Index(marks, stringOf(m["mark"]))
		from, _ := jsonUint(m["from"])
		to, _ := jsonUint(m["to"])
		if attrs[i] == nil {
			attrs[i] = make([]string, len(text))
		}
		for j := from; j < to; j++ {
			attrs[i][j] = cmp.Or(stringOf(m["value"]), "true")
		}
	}
	if has(op, "format") {
		format := obj(op["format"])
		if len(format) != 4 || !hasAll(format, "from", "to", "mark", "value") || hasAny(op, "replace", "set", "base", "overlap") {
			return nil, nil, ErrInvalid
		}
		name := stringOf(format["mark"])
		kind := slices.Index(marks, name)
		start, ok := jsonUint(format["from"])
		end, valid := jsonUint(format["to"])
		if !ok || !valid || start >= end || end > uint64(len(text)) || kind < 0 {
			return nil, nil, ErrInvalid
		}
		val := ""
		if IsFlagMark(name) {
			enabled, ok := format["value"].(bool)
			if !ok {
				return nil, nil, ErrInvalid
			}
			if enabled {
				val = "true"
			}
		} else if format["value"] != nil {
			val = stringOf(format["value"])
			if !ValidMarkValue(name, val) {
				return nil, nil, ErrInvalid
			}
		}
		if attrs[kind] == nil {
			attrs[kind] = make([]string, len(text))
		}
		for j := start; j < end; j++ {
			attrs[kind][j] = val
		}
		return markedText(current, attrs), nil, nil
	}
	var hunks []Hunk
	if has(op, "replace") {
		replace := obj(op["replace"])
		find, with := stringOf(replace["find"]), stringOf(replace["with"])
		if hasAny(op, "base", "set", "overlap") || !shape(replace, "find with", "") || find == "" || replace["with"] != with || strings.Count(current, find) != 1 {
			return nil, nil, ErrInvalid
		}
		from := utf8.RuneCountInString(current[:strings.Index(current, find)])
		hunks = []Hunk{{from, from + utf8.RuneCountInString(find), with}}
	} else {
		base, ok := op["base"].(string)
		set, valid := op["set"].(string)
		if !ok || !valid || len(base) > blockTextBytes || len(set) > blockTextBytes || has(op, "overlap") && op["overlap"] != "both" && op["overlap"] != "remote" {
			return nil, nil, ErrInvalid
		}
		merged, dropped := MergeText(base, current, set, op["overlap"] == "both")
		if receipt != nil {
			for _, h := range dropped {
				receipt.Dropped = append(receipt.Dropped, fieldsMap{"id": id, "from": h.From, "to": h.To, "text": h.Text})
			}
		}
		hunks = TextHunks(current, merged)
	}
	var written [][2]int
	shift := 0
	for _, h := range hunks {
		n := utf8.RuneCountInString(h.Text)
		written = append(written, [2]int{h.From + shift, h.From + shift + n})
		shift += n - (h.To - h.From)
	}
	for _, h := range slices.Backward(hunks) {
		piece := []rune(h.Text)
		text = slices.Replace(text, h.From, h.To, piece...)
		for i, r := range attrs {
			if r != nil {
				attrs[i] = slices.Replace(r, h.From, h.To, make([]string, len(piece))...)
			}
		}
	}
	return markedText(string(text), attrs), written, nil
}
func applyBlocks(base, body, meta, attr fieldsMap, receipt *BlockReceipt) (fieldsMap, error) {
	ops, ok := body["ops"].([]any)
	if !ok || !shape(body, "ops", "attachments") || len(ops) == 0 && len(obj(body["attachments"])) == 0 || len(ops) > 256 || !projectionWithinBytes(body, 1<<20) || !validProjectionMillis(attr["timeMs"]) {
		return nil, ErrInvalid
	}
	if receipt != nil {
		*receipt = BlockReceipt{Ops: []map[string]string{}, Dropped: []map[string]any{}}
	}
	blocks := maps.Clone(base)
	persistTopicCodes(blocks)
	for _, raw := range ops {
		op := obj(raw)
		id, ok := generatedProjectionID(op["id"])
		if !ok {
			return nil, ErrInvalid
		}
		block := maps.Clone(obj(blocks[id]))
		kind := stringOf(block["type"])
		if block == nil && op["op"] != "insert" {
			return nil, ErrInvalid
		}
		props := maps.Clone(obj(block["props"]))
		if block != nil {
			block["props"] = props
		}
		switch op["op"] {
		case "insert", "move":
			parent := cmp.Or(stringOf(op["parent"]), stringOf(block["parent"]), blockRoot)
			if has(op, "parent") && op["parent"] != parent || parent == id {
				return nil, ErrInvalid
			}
			pos := place(blocks, id, parent, op)
			if !validPos(pos) {
				return nil, ErrInvalid
			}
			if op["op"] == "insert" {
				if block != nil || !keysOf(op, "op id type parent after props text markdown autolink") {
					return nil, ErrInvalid
				}
				kind = stringOf(op["type"])
				props = fieldsMap{}
				if has(op, "props") {
					props = maps.Clone(obj(op["props"]))
					if props == nil || hasAny(props, "code", "round", "rounds") {
						return nil, ErrInvalid
					}
				}
				block = fieldsMap{"type": kind, "props": props}
				if blockTypes[kind].hasText {
					s := stringOf(op["text"])
					if has(op, "text") && op["text"] != s {
						return nil, ErrInvalid
					}
					if kind == "question" && strings.TrimSpace(s) != "" && strings.TrimSpace(stringOf(props["description"])) == "" {
						return nil, ErrInvalid
					}
					markdown, autolink, err := inlineFlags(op)
					if err != nil {
						return nil, err
					}
					// A written quote or divider marker changes the paragraph's kind.
					if markdown && kind == "paragraph" {
						switch blockMarker([]rune(s), func(int) bool { return false }, [][2]int{{0, utf8.RuneCountInString(s)}}) {
						case markerQuote:
							s, kind, props = s[2:], "quote", fieldsMap{}
						case markerDivider:
							kind, props = "divider", fieldsMap{}
						}
						block = fieldsMap{"type": kind, "props": props}
					}
					if blockTypes[kind].hasText {
						block["text"] = plain(s)
						if (markdown || autolink) && RichBlock(kind) {
							if block["text"], err = inlineWritten(op, plain(s), [][2]int{{0, utf8.RuneCountInString(s)}}); err != nil {
								return nil, err
							}
						}
					}
				} else if has(op, "text") || has(op, "markdown") || has(op, "autolink") {
					return nil, ErrInvalid
				}
			} else if kind == blockRow || !keysOf(op, "op id parent after") {
				return nil, ErrInvalid
			}
			block["parent"] = parent
			block["pos"] = pos
		case "delete", "restore":
			if len(op) != 2 {
				return nil, ErrInvalid
			}
			if op["op"] == "restore" {
				delete(block, "deleted")
			} else if !has(block, "deleted") {
				block["deleted"] = attr["timeMs"]
			}
		case "props":
			if !keysOf(op, "op id set unset") || kind == blockRow {
				return nil, ErrInvalid
			}
			set := obj(op["set"])
			unset, ok := op["unset"].([]any)
			if has(op, "set") && set == nil || has(op, "unset") && !ok || len(set)+len(unset) == 0 || hasAny(set, "round", "rounds", "code") {
				return nil, ErrInvalid
			}
			for _, v := range unset {
				key := stringOf(v)
				if key == "" || has(set, key) || key == "round" || key == "rounds" || key == "code" {
					return nil, ErrInvalid
				}
				delete(props, key)
			}
			maps.Copy(props, set)
		case "text":
			if !keysOf(op, "op id cell replace set base overlap format markdown autolink") {
				return nil, ErrInvalid
			}
			target, field := block, "text"
			if has(op, "cell") {
				field = stringOf(op["cell"])
				target = maps.Clone(obj(block["cells"]))
				if kind != blockRow || !validColumnID(field) {
					return nil, ErrInvalid
				}
				block["cells"] = target
			} else if !blockTypes[kind].hasText {
				return nil, ErrInvalid
			}
			updated, written, err := editText(obj(target[field]), op, id, receipt)
			if err != nil {
				return nil, err
			}
			markdown, _, err := inlineFlags(op)
			if err != nil {
				return nil, err
			}
			if markdown && !has(op, "cell") && kind == "paragraph" && !has(block, "deleted") {
				r := richOf(updated)
				switch blockMarker(r.chars, func(at int) bool { return r.has("code", at) }, written) {
				case markerQuote:
					r.splice(0, 2)
					for i := range written {
						written[i] = [2]int{max(written[i][0]-2, 0), max(written[i][1]-2, 0)}
					}
					updated, kind = r.value(), "quote"
					block["type"], block["props"] = kind, fieldsMap{}
				case markerDivider:
					// The whole record is replaced, so no text stays on a divider.
					block = fieldsMap{"type": "divider", "parent": block["parent"], "pos": block["pos"], "props": fieldsMap{}}
				}
				if block["type"] == "divider" {
					break
				}
			}
			if has(op, "cell") || RichBlock(kind) {
				if updated, err = inlineWritten(op, updated, written); err != nil {
					return nil, err
				}
			}
			target[field] = updated
		case "retype":
			types := strings.Fields("paragraph heading list todo quote callout code question")
			to := stringOf(op["type"])
			if !keysOf(op, "op id type props level") || !slices.Contains(types, kind) || !slices.Contains(types, to) || to == kind || has(block, "deleted") || kind == "code" && to == "question" || kind == "question" && to == "code" {
				return nil, ErrInvalid
			}
			for k, v := range props {
				test := blockTypes[to].props[k]
				if test == nil || !test(v) {
					delete(props, k)
				}
			}
			maps.Copy(props, obj(op["props"]))
			if has(op, "level") {
				props["level"] = op["level"]
			}
			if !RichBlock(to) {
				block["text"] = plain(stringOf(obj(block["text"])["s"]))
			}
			block["type"] = to
		case "reask":
			if kind != "question" || has(block, "deleted") || !keysOf(op, "op id text props") || !keysOf(obj(op["props"]), "kind choices other otherMax description") {
				return nil, ErrInvalid
			}
			round, _ := jsonUint(props["round"])
			round = max(1, round)
			title := stringOf(obj(block["text"])["s"])
			if round >= questionRounds || strings.TrimSpace(title) == "" {
				return nil, ErrInvalid
			}
			asked := fieldsMap{"round": json.Number(strconv.FormatUint(round, 10)), "title": title, "kind": cmp.Or(stringOf(props["kind"]), "single")}
			put(asked, "description", props["description"])
			if asked["kind"] != "short" {
				put(asked, "choices", props["choices"])
				if props["other"] == true {
					asked["other"] = true
				}
			}
			rounds, _ := props["rounds"].([]any)
			props["rounds"] = append(slices.Clone(rounds), asked)
			props["round"] = json.Number(strconv.FormatUint(round+1, 10))
			if obj(op["props"])["kind"] == "short" {
				delete(props, "choices")
				delete(props, "other")
			}
			maps.Copy(props, obj(op["props"]))
			if strings.TrimSpace(stringOf(props["description"])) == "" {
				return nil, ErrInvalid
			}
			if has(op, "text") {
				title = stringOf(op["text"])
				if strings.TrimSpace(title) == "" {
					return nil, ErrInvalid
				}
				block["text"] = plain(title)
			}
		case "table":
			if kind != "table" || !tableEdit(blocks, id, props, op, attr["timeMs"], receipt) {
				return nil, ErrInvalid
			}
		default:
			return nil, ErrInvalid
		}
		receipt.note(id, op)
		blocks[id] = block
		if !validBlock(id, block, blocks) || block["type"] == "question" && utf8.RuneCountInString(stringOf(obj(block["text"])["s"])) > questionTitlePoints {
			return nil, ErrInvalid
		}
	}
	persistTopicCodes(blocks)
	if ValidateBlocks(blocks) != nil {
		return nil, ErrInvalid
	}
	if err := checkDiagramChanges(base, blocks, ops); err != nil {
		return nil, err
	}
	return blocks, registerQuestions(base, blocks, meta, attr)
}
func keysOf(m fieldsMap, allowed string) bool {
	names := strings.Fields(allowed)
	for k := range m {
		if !slices.Contains(names, k) {
			return false
		}
	}
	return true
}

func registerQuestions(base, blocks, meta, attr fieldsMap) error {
	live := func(all fieldsMap, id string) bool {
		b := obj(all[id])
		return b["type"] == "question" && !has(b, "deleted") && !has(obj(all[stringOf(b["parent"])]), "deleted")
	}
	registry, _ := meta["questions"].([]any)
	var added []string
	for _, id := range slices.Sorted(maps.Keys(blocks)) {
		if !live(blocks, id) {
			continue
		}
		exists := slices.ContainsFunc(registry, func(r any) bool { return obj(r)["id"] == id })
		if !exists && !live(base, id) {
			added = append(added, id)
			continue
		}
		old := obj(obj(base[id])["props"])
		updated := obj(obj(blocks[id])["props"])
		if exists && old["round"] != updated["round"] {
			var err error
			registry, err = applyQuestion(registry, "question.reopen", fieldsMap{"id": id}, attr)
			if err != nil {
				return err
			}
			meta["questions"] = registry
		}
	}
	if len(added) == 0 {
		return nil
	}
	excess := len(added) + len(registry) - questionsPerPage
	registry = slices.DeleteFunc(slices.Clone(registry), func(v any) bool {
		if excess <= 0 || live(blocks, stringOf(obj(v)["id"])) {
			return false
		}
		excess--
		return true
	})
	for _, id := range added {
		var err error
		registry, err = applyQuestion(registry, "question.add", fieldsMap{"id": id}, attr)
		if err != nil {
			return err
		}
	}
	meta["questions"] = registry
	return nil
}

func tableEdit(blocks fieldsMap, id string, props, op fieldsMap, at any, receipt *BlockReceipt) bool {
	columns, _ := props["columns"].([]any)
	columns = slices.Clone(columns)
	index := func(name any) int { return slices.IndexFunc(columns, func(v any) bool { return obj(v)["id"] == name }) }
	row := stringOf(op["row"])
	r := maps.Clone(obj(blocks[row]))
	col := stringOf(op["column"])
	action := op["action"]
	switch action {
	case "add-row":
		if !keysOf(op, "op id action row after cells markdown autolink") || r != nil || !propID(row) {
			return false
		}
		cells := fieldsMap{}
		for k, v := range obj(op["cells"]) {
			if index(k) < 0 || stringOf(v) != v {
				return false
			}
			cell, err := inlineWritten(op, plain(stringOf(v)), [][2]int{{0, utf8.RuneCountInString(stringOf(v))}})
			if err != nil {
				return false
			}
			cells[k] = cell
		}
		blocks[row] = fieldsMap{"parent": id, "type": "row", "pos": place(blocks, row, id, op), "props": fieldsMap{}, "cells": cells}
	case "remove-row", "set-cell":
		if r["type"] != "row" || r["parent"] != id {
			return false
		}
		if action == "remove-row" {
			if len(op) != 4 {
				return false
			}
			if !has(r, "deleted") {
				r["deleted"] = at
			}
		} else {
			if !keysOf(op, "op id action row column text base overlap markdown autolink") || index(col) < 0 {
				return false
			}
			cells := maps.Clone(obj(r["cells"]))
			old := obj(cells[col])
			edit := fieldsMap{"set": op["text"], "base": stringOf(old["s"])}
			if has(op, "base") {
				edit["base"] = op["base"]
			}
			put(edit, "overlap", op["overlap"])
			text, written, err := editText(old, edit, row, receipt)
			if err == nil {
				text, err = inlineWritten(op, text, written)
			}
			if err != nil {
				return false
			}
			cells[col] = text
			r["cells"] = cells
		}
		blocks[row] = r
	case "remove-column", "rename-column", "move-column", "add-column":
		if !keysOf(op, "op id action column name after") {
			return false
		}
		i := index(col)
		if action != "add-column" && i < 0 {
			return false
		}
		switch action {
		case "remove-column":
			columns = slices.Delete(columns, i, i+1)
		case "rename-column":
			c := maps.Clone(obj(columns[i]))
			c["name"] = op["name"]
			columns[i] = c
		default:
			value := op["column"]
			if action == "move-column" {
				value = columns[i]
				columns = slices.Delete(columns, i, i+1)
			}
			pos := len(columns)
			if after, ok := op["after"]; ok {
				pos = 0
				if after != nil {
					pos = index(after) + 1
					if pos == 0 {
						return false
					}
				}
			}
			columns = slices.Insert(columns, pos, value)
		}
		props["columns"] = columns
	default:
		return false
	}
	return true
}

// TopicCodes returns live headings by ID. Even inactive headings reserve
// their assigned code. Legacy topics claim the shortest free prefix in ID order.
func TopicCodes(blocks map[string]any) map[string]string {
	used := map[string]bool{}
	active := map[string]string{}
	var missing []string
	for id, raw := range blocks {
		b := obj(raw)
		props := obj(b["props"])
		code := stringOf(props["code"])
		if code != "" {
			used[code] = true
		}
		level, _ := jsonUint(props["level"])
		if b["type"] != "heading" || props["topic"] != true || level == 3 || has(b, "deleted") {
			continue
		}
		if code != "" {
			active[id] = code
		} else {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	for _, id := range missing {
		digits := topicDigits(id)
		for n := 4; n <= len(digits); n++ {
			code := "T-" + digits[:n]
			if !used[code] {
				used[code] = true
				active[id] = code
				break
			}
		}
	}
	return active
}

func persistTopicCodes(blocks fieldsMap) {
	for id, code := range TopicCodes(blocks) {
		b := obj(blocks[id])
		props := obj(b["props"])
		if has(props, "code") {
			continue
		}
		next := maps.Clone(b)
		updated := maps.Clone(props)
		updated["code"] = code
		next["props"] = updated
		blocks[id] = next
	}
}
