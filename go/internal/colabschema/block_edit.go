package colabschema

import (
	"cmp"
	"encoding/json"
	"fmt"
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
	from, next, ok := neighbours(blocks, id, parent, op)
	if !ok {
		return ""
	}
	return between(from, next)
}

// neighbours are the positions that an operation puts a block between, each
// empty at an open end. It is false when after names no child of the parent.
func neighbours(blocks fieldsMap, id, parent string, op fieldsMap) (string, string, bool) {
	type sibling struct{ pos, id string }
	order := func(a, b sibling) int { return cmp.Or(cmp.Compare(a.pos, b.pos), cmp.Compare(a.id, b.id)) }
	at := func(k string) sibling { return sibling{stringOf(obj(blocks[k])["pos"]), k} }
	after, found := op["after"]
	var from sibling // the zero value is before every block
	if found && after != nil {
		from = at(stringOf(after))
		if from.id == id || blocks[from.id] == nil || obj(blocks[from.id])["parent"] != parent {
			return "", "", false
		}
	}
	var next, last sibling
	for k, v := range blocks {
		if k == id || obj(v)["parent"] != parent {
			continue
		}
		b := at(k)
		if order(b, last) > 0 {
			last = b
		}
		if order(b, from) > 0 && (next.id == "" || order(b, next) < 0) {
			next = b
		}
	}
	if !found {
		from, next = last, sibling{}
	}
	return from.pos, next.pos, true
}

// spreadRun gives positions to the blocks that ops, from the first on, insert
// one after another. Placed one by one between two neighbours, each would
// halve what the one before it left, and a position would pass maxPosBytes
// after some 380 of them. It is nil when there is no such run: at an open end
// positions count up and stay short.
func spreadRun(blocks fieldsMap, ops []any) map[string]string {
	first := obj(ops[0])
	id, parent := stringOf(first["id"]), cmp.Or(stringOf(first["parent"]), blockRoot)
	if first["op"] != "insert" {
		return nil
	}
	run := []string{id}
	for _, value := range ops[1:] {
		op := obj(value)
		if op["op"] == "move" || op["op"] == "table" {
			break
		}
		if op["op"] != "insert" {
			continue // it moves nothing
		}
		if op["after"] != run[len(run)-1] || cmp.Or(stringOf(op["parent"]), blockRoot) != parent {
			break
		}
		run = append(run, stringOf(op["id"]))
	}
	if len(run) == 1 {
		return nil
	}
	from, next, ok := neighbours(blocks, id, parent, first)
	if !ok || next <= from {
		return nil
	}
	places := make(map[string]string, len(run))
	var spread func(ids []string, from, next string)
	spread = func(ids []string, from, next string) {
		if len(ids) == 0 {
			return
		}
		middle := len(ids) / 2
		pos := between(from, next)
		places[ids[middle]] = pos
		spread(ids[:middle], from, pos)
		spread(ids[middle+1:], pos, next)
	}
	spread(run, from, next)
	return places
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
	if has(op, "format") {
		length := utf8.RuneCountInString(current)
		attrs := markAttrs(value, length)
		if hasAny(op, "replace", "set", "base", "overlap") || !setMark(attrs, length, obj(op["format"])) {
			return nil, nil, ErrInvalid
		}
		return markedText(current, attrs), nil, nil
	}
	var hunks []Hunk
	if has(op, "replace") {
		replace := obj(op["replace"])
		find, with := stringOf(replace["find"]), stringOf(replace["with"])
		if hasAny(op, "base", "set", "overlap") || !shape(replace, "find with", "") || find == "" || replace["with"] != with {
			return nil, nil, ErrInvalid
		}
		if n := strings.Count(current, find); n == 0 {
			return nil, nil, &BlockRefused{Code: "COLAB_BLOCK_TEXT_NOT_FOUND", Reason: "the text to replace is not in the block"}
		} else if n > 1 {
			return nil, nil, &BlockRefused{Code: "COLAB_BLOCK_TEXT_AMBIGUOUS", Reason: fmt.Sprintf("the text to replace occurs %d times in the block; add context so it occurs once", n)}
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
	return spliceText(value, hunks), written, nil
}

// setMark sets one mark on the characters of a text, or takes it away.
func setMark(attrs [][]string, length int, format fieldsMap) bool {
	name := stringOf(format["mark"])
	kind := slices.Index(marks, name)
	start, ok := jsonUint(format["from"])
	end, valid := jsonUint(format["to"])
	if len(format) != 4 || !hasAll(format, "from", "to", "mark", "value") || !ok || !valid || start >= end || end > uint64(length) || kind < 0 {
		return false
	}
	val := ""
	if IsFlagMark(name) {
		enabled, ok := format["value"].(bool)
		if !ok {
			return false
		}
		if enabled {
			val = "true"
		}
	} else if format["value"] != nil {
		if val = stringOf(format["value"]); !ValidMarkValue(name, val) {
			return false
		}
	}
	if attrs[kind] == nil {
		attrs[kind] = make([]string, length)
	}
	for j := start; j < end; j++ {
		attrs[kind][j] = val
	}
	return true
}

// setMarks applies the operations that ops starts with, as long as each only
// sets a mark on the text of the same block, and returns how many they were. A
// long text is read and checked once for all of them.
func setMarks(blocks fieldsMap, ops []any, receipt *BlockReceipt) (int, error) {
	id := stringOf(obj(ops[0])["id"])
	count := 0
	for _, raw := range ops {
		if op := obj(raw); len(op) != 3 || op["op"] != "text" || op["id"] != id || !has(op, "format") {
			break
		}
		count++
	}
	block := maps.Clone(obj(blocks[id]))
	if count < 2 || !RichBlock(stringOf(block["type"])) {
		return 0, nil
	}
	text := obj(block["text"])
	length := utf8.RuneCountInString(stringOf(text["s"]))
	attrs := markAttrs(text, length)
	for n, raw := range ops[:count] {
		if !setMark(attrs, length, obj(obj(raw)["format"])) {
			return n, ErrInvalid
		}
		receipt.note(id, obj(raw))
	}
	block["text"] = markedText(stringOf(text["s"]), attrs)
	return count, putBlock(blocks, id, block, titlePoints(block))
}

// markAttrs is each mark's value at every character, nil for a mark the text
// does not have.
func markAttrs(value fieldsMap, length int) [][]string {
	attrs := make([][]string, len(marks))
	list, _ := value["marks"].([]any)
	for _, raw := range list {
		m := obj(raw)
		i := slices.Index(marks, stringOf(m["mark"]))
		from, _ := jsonUint(m["from"])
		to, _ := jsonUint(m["to"])
		if attrs[i] == nil {
			attrs[i] = make([]string, length)
		}
		for j := from; j < to; j++ {
			attrs[i][j] = cmp.Or(stringOf(m["value"]), "true")
		}
	}
	return attrs
}

// spliceText replaces ranges of a text. What it writes has no marks.
func spliceText(value fieldsMap, hunks []Hunk) fieldsMap {
	text := []rune(stringOf(value["s"]))
	attrs := markAttrs(value, len(text))
	for _, h := range slices.Backward(hunks) {
		piece := []rune(h.Text)
		text = slices.Replace(text, h.From, h.To, piece...)
		for i, r := range attrs {
			if r != nil {
				attrs[i] = slices.Replace(r, h.From, h.To, make([]string, len(piece))...)
			}
		}
	}
	return markedText(string(text), attrs)
}
func applyBlocks(base, body, meta, attr fieldsMap, receipt *BlockReceipt) (fieldsMap, error) {
	blocks, err := changeBlocks(base, body, attr, receipt)
	if err != nil {
		return nil, err
	}
	if len(blocks) > maxBlocks {
		return nil, tooManyBlocks(len(blocks))
	}
	if ValidateBlocks(blocks) != nil {
		return nil, errBlockLimit
	}
	if err := checkDiagramChanges(base, blocks, body["ops"].([]any)); err != nil {
		return nil, err
	}
	return blocks, registerQuestions(base, blocks, meta, attr)
}

func tooManyBlocks(n int) error {
	return &BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("the page would hold %d blocks, deleted ones included; the limit is %d", n, maxBlocks)}
}

func tooManyOps(n int) error {
	return &BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("it has %d operations and the limit is %d; send them in several batches", n, BlockBatchOps)}
}

var errBlockLimit = &BlockRefused{Code: "COLAB_CAPACITY", Reason: "the page's blocks would be over a limit: 4 MiB in all, with what was deleted in the last seven days, where each mark on a text counts for more than its text, or 512 rows in a table; remove formatting or split the page"}

// changeBlocks applies a batch of block operations. Each changed block is
// checked in its place; the limits of the whole page are the caller's.
func changeBlocks(base, body, attr fieldsMap, receipt *BlockReceipt) (fieldsMap, error) {
	ops, ok := body["ops"].([]any)
	if !ok || !shape(body, "ops", "attachments") || len(ops) == 0 && len(obj(body["attachments"])) == 0 || !validProjectionMillis(attr["timeMs"]) {
		return nil, ErrInvalid
	}
	if len(ops) > BlockBatchOps {
		return nil, tooManyOps(len(ops))
	}
	if !projectionWithinBytes(body, BlockBatchBytes) {
		return nil, &BlockRefused{Code: "COLAB_CAPACITY", Reason: "it is larger than 4 MiB, which is all that a page holds; send less text, or put a part of it on another page"}
	}
	if receipt != nil {
		*receipt = BlockReceipt{Ops: []map[string]string{}, Dropped: []map[string]any{}}
	}
	blocks := maps.Clone(base)
	persistTopicCodes(blocks)
	var places map[string]string
	for i := 0; i < len(ops); {
		done, err := setMarks(blocks, ops[i:], receipt)
		if done == 0 && err == nil {
			op := obj(ops[i])
			if op["op"] == "insert" && places[stringOf(op["id"])] == "" {
				places = spreadRun(blocks, ops[i:])
			}
			err = applyBlockOp(blocks, op, places, attr, receipt)
			done = 1
		} else if err != nil {
			i += min(done, len(ops)-i-1)
		}
		if err != nil {
			return nil, refuseOp(i+1, obj(ops[i]), err)
		}
		i += done
	}
	persistTopicCodes(blocks)
	return blocks, nil
}

// applyBlockOp applies one operation of a batch to blocks in place.
// An inserted block takes its position from places when it is there.
func applyBlockOp(blocks, op fieldsMap, places map[string]string, attr fieldsMap, receipt *BlockReceipt) error {
	id, ok := generatedProjectionID(op["id"])
	if !ok {
		return refuse("its id is missing or not a block ID")
	}
	block := maps.Clone(obj(blocks[id]))
	kind := stringOf(block["type"])
	if block == nil && op["op"] != "insert" {
		return notFound(id)
	}
	title := titlePoints(block)
	props := maps.Clone(obj(block["props"]))
	if block != nil {
		block["props"] = props
	}
	switch op["op"] {
	case "insert", "move":
		parent := cmp.Or(stringOf(op["parent"]), stringOf(block["parent"]), blockRoot)
		if has(op, "parent") && op["parent"] != parent || parent == id {
			return ErrInvalid
		}
		if parent != blockRoot && blocks[parent] == nil {
			return notFound(parent)
		}
		pos := places[id]
		if pos == "" || op["op"] != "insert" {
			pos = place(blocks, id, parent, op)
		}
		if pos == "" && has(op, "after") {
			return &BlockRefused{Code: "COLAB_BLOCK_BAD_AFTER", Reason: fmt.Sprintf("after names %q, which is not a child of the block's parent", stringOf(op["after"]))}
		}
		if !validPos(pos) {
			return ErrInvalid
		}
		if op["op"] == "insert" {
			if block != nil {
				return refuse("the page already has a block with this id")
			}
			if err := onlyKeys(op, "op id type parent after props text markdown autolink"); err != nil {
				return err
			}
			kind = stringOf(op["type"])
			props = fieldsMap{}
			if has(op, "props") {
				props = maps.Clone(obj(op["props"]))
				if props == nil || hasAny(props, "code", "round", "rounds") {
					return ErrInvalid
				}
			}
			block = fieldsMap{"type": kind, "props": props}
			if blockTypes[kind].hasText {
				s := stringOf(op["text"])
				if has(op, "text") && op["text"] != s {
					return ErrInvalid
				}
				if kind == "question" && strings.TrimSpace(s) != "" && strings.TrimSpace(stringOf(props["description"])) == "" {
					return refuse("a titled question needs props.description")
				}
				markdown, autolink, err := inlineFlags(op)
				if err != nil {
					return err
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
							return err
						}
					}
				}
			} else if has(op, "text") || has(op, "markdown") || has(op, "autolink") {
				return ErrInvalid
			}
		} else if kind == blockRow {
			return refuse("a table row cannot move; use a table operation")
		} else if err := onlyKeys(op, "op id parent after"); err != nil {
			return err
		}
		block["parent"] = parent
		block["pos"] = pos
	case "delete", "restore":
		if err := onlyKeys(op, "op id"); err != nil {
			return err
		}
		if op["op"] == "restore" {
			delete(block, "deleted")
		} else if !has(block, "deleted") {
			block["deleted"] = attr["timeMs"]
		}
	case "props":
		if err := onlyKeys(op, "op id set unset"); err != nil {
			return err
		}
		if kind == blockRow {
			return refuse("a table row has no props")
		}
		set := obj(op["set"])
		unset, ok := op["unset"].([]any)
		if has(op, "set") && set == nil || has(op, "unset") && !ok || len(set)+len(unset) == 0 || hasAny(set, "round", "rounds", "code") {
			return ErrInvalid
		}
		for _, v := range unset {
			key := stringOf(v)
			if key == "" || has(set, key) || key == "round" || key == "rounds" || key == "code" {
				return ErrInvalid
			}
			delete(props, key)
		}
		maps.Copy(props, set)
	case "text":
		if err := onlyKeys(op, "op id cell replace set base overlap format markdown autolink"); err != nil {
			return err
		}
		target, field := block, "text"
		if has(op, "cell") {
			field = stringOf(op["cell"])
			target = maps.Clone(obj(block["cells"]))
			if kind != blockRow || !validColumnID(field) {
				return ErrInvalid
			}
			block["cells"] = target
		} else if !blockTypes[kind].hasText {
			return refuse("a " + kind + " block has no text")
		}
		updated, written, err := editText(obj(target[field]), op, id, receipt)
		if err != nil {
			return err
		}
		markdown, _, err := inlineFlags(op)
		if err != nil {
			return err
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
				return err
			}
		}
		target[field] = updated
	case "retype":
		to := stringOf(op["type"])
		if err := onlyKeys(op, "op id type props level"); err != nil {
			return err
		}
		if has(block, "deleted") {
			return refuse("the block is deleted")
		}
		if !canRetype(kind, to) {
			return refuse(fmt.Sprintf("a %s block cannot turn into %q", kind, to))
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
			return ErrInvalid
		}
		round, _ := jsonUint(props["round"])
		round = max(1, round)
		title := stringOf(obj(block["text"])["s"])
		if round >= questionRounds || strings.TrimSpace(title) == "" {
			return ErrInvalid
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
			return ErrInvalid
		}
		if has(op, "text") {
			title = stringOf(op["text"])
			if strings.TrimSpace(title) == "" {
				return ErrInvalid
			}
			block["text"] = plain(title)
		}
	case "table":
		if kind != "table" || !tableEdit(blocks, id, props, op, attr["timeMs"], receipt) {
			return ErrInvalid
		}
	default:
		return refuse(fmt.Sprintf("%q is not a block operation", stringOf(op["op"])))
	}
	receipt.note(id, op)
	return putBlock(blocks, id, block, title)
}

// putBlock stores a changed block if it is valid in its place. title is the
// length of the question title it had.
func putBlock(blocks fieldsMap, id string, block fieldsMap, title int) error {
	blocks[id] = block
	if !validBlock(id, block, blocks) {
		if n := len(stringOf(obj(block["text"])["s"])); n > blockTextBytes {
			return refuse(fmt.Sprintf("the text of the %s block has %d bytes, and a block takes at most 64 KiB (%d bytes)", stringOf(block["type"]), n, blockTextBytes))
		}
		return refuse(fmt.Sprintf("the %s block would not be valid: check its parent, props and text against tmt colab block types", stringOf(block["type"])))
	}
	// A title from before the limit stays and can be shortened, moved or deleted.
	if n := titlePoints(block); n > questionTitlePoints && n > title {
		return refuse(fmt.Sprintf("a question's title is at most %d characters; put the background in props.description", questionTitlePoints))
	}
	return nil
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
