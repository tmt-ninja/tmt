package colabschema

import (
	"bytes"
	"cmp"
	"slices"
)

// HiddenBlock says where a deleted block belongs. Restoring Root brings it
// back, until Until has passed. Zero means that it has no end.
type HiddenBlock struct {
	Root  string `json:"root"`
	Until uint64 `json:"until,omitempty"`
}

// HiddenBlocks returns the deleted blocks and those under them, by the same
// times and the same exception for an Ask's to-do as PurgeBlocks.
func HiddenBlocks(blocks map[string]any) map[string]HiddenBlock {
	hidden := map[string]HiddenBlock{}
	if !anyDeleted(blocks) {
		return hidden
	}
	for id := range blocks {
		h := HiddenBlock{}
		for at := id; at != blockRoot && blocks[at] != nil; at = stringOf(obj(blocks[at])["parent"]) {
			if deleted, ok := jsonUint(obj(blocks[at])["deleted"]); ok {
				h.Root = cmp.Or(h.Root, at)
				until := deleted + PurgeAfterMillis
				if h.Until == 0 || until < h.Until {
					h.Until = until
				}
			}
		}
		if h.Root != "" {
			hidden[id] = h
		}
	}
	for id := range hidden {
		b := obj(blocks[id])
		if b["type"] != "todo" || stringOf(obj(b["props"])["thread"]) == "" {
			continue
		}
		for at := id; ; at = stringOf(obj(blocks[at])["parent"]) {
			h, ok := hidden[at]
			if !ok {
				break
			}
			h.Until = 0
			hidden[at] = h
		}
	}
	return hidden
}

func anyDeleted(blocks fieldsMap) bool {
	for _, b := range blocks {
		if has(obj(b), "deleted") {
			return true
		}
	}
	return false
}

// DeletedFor says what a change needs from the page's trash, of which count
// blocks are there and held tells that some have no end. Names are blocks the
// change names and the page does not show. With all set, only the whole trash
// can tell: for the codes of earlier topics, what a topic holds, the rows of a full table, and
// where a to-do that stays may hold its deleted card.
func DeletedFor(p PageState, ops []PageOp, count int, held bool) (names []string, all bool) {
	if count == 0 {
		return nil, false
	}
	name := func(id string) {
		if id != "" && id != blockRoot && p.Blocks[id] == nil && !slices.Contains(names, id) {
			names = append(names, id)
		}
	}
	for _, op := range ops {
		name(op.ID)
		if op.Split != nil {
			name(op.Split.New)
		}
		if op.Edit["kind"] != "blocks" {
			continue
		}
		list, _ := obj(op.Edit["body"])["ops"].([]any)
		for _, raw := range list {
			o := obj(raw)
			for _, key := range []string{"id", "parent", "after", "row"} {
				name(stringOf(o[key]))
			}
			for _, key := range []string{"props", "set"} {
				all = all || hasAny(obj(o[key]), "topic", "level")
			}
			all = all || o["type"] == blockTopic || o["op"] == "topic" || o["op"] == "untopic" // they take deleted blocks along
			all = all || has(o, "level") || held && (o["op"] == "delete" || o["action"] == "remove-row")
			all = all || o["action"] == "add-row" && tableRows(p.Blocks, stringOf(o["id"]))+count >= blockTableRows
		}
	}
	return names, all
}

func tableRows(blocks fieldsMap, table string) (n int) {
	for _, b := range blocks {
		if obj(b)["type"] == blockRow && obj(b)["parent"] == table {
			n++
		}
	}
	return n
}

// WithinPageLimits refuses a page with too many blocks or too much in them,
// deleted ones included, as ValidateBlocks
// does. A page that is larger already may shrink.
func WithinPageLimits(blocks, size, before int) error {
	if blocks > maxBlocks {
		return tooManyBlocks(blocks)
	}
	if size > max(before, blockDocumentBytes) {
		return errBlockLimit
	}
	return nil
}

// markBytes is what a mark counts for besides its encoding: it takes more room
// and time to write back than text of its length, so a page can hold fewer.
const markBytes = 128

// PartBytes is what a block on the page adds to its size.
func PartBytes(id string, encoded []byte) int {
	return partBytes(id, encoded, markBytes)
}

// TrashBytes is what a deleted block still adds to it. Its marks are written
// back as well, but count half, so that deleting makes room.
func TrashBytes(id string, encoded []byte) int { return partBytes(id, encoded, markBytes/2) }

func partBytes(id string, encoded []byte, mark int) int {
	return len(encoded) + len(id) + len(`"":,`) + mark*bytes.Count(encoded, []byte(`"mark":`))
}
