package colabschema

import (
	"cmp"
	"maps"
	"slices"
)

// PurgeAfterMillis is how long a deleted block can be restored.
const PurgeAfterMillis = 7 * 24 * 60 * 60 * 1000

// PurgeBlocks returns blocks without those deleted longer ago than the
// retention, each with what is under it. With crowded, the oldest other
// deleted blocks go too while the page holds over three quarters of its
// limit. A to-do made from an Ask stays, with the blocks it is under: the
// browser adds it again to a page that lacks it.
func PurgeBlocks(blocks map[string]any, now uint64, crowded bool) map[string]any {
	kept := maps.Clone(blocks)
	children := map[string][]string{}
	var deleted []string
	holds := map[string]bool{}
	for id, value := range blocks {
		b := obj(value)
		parent := stringOf(b["parent"])
		children[parent] = append(children[parent], id)
		if has(b, "deleted") {
			deleted = append(deleted, id)
		}
		if b["type"] == "todo" && stringOf(obj(b["props"])["thread"]) != "" {
			for at := id; at != "" && at != blockRoot && !holds[at]; at = stringOf(obj(blocks[at])["parent"]) {
				holds[at] = true
			}
		}
	}
	at := func(id string) uint64 { n, _ := jsonUint(obj(blocks[id])["deleted"]); return n }
	slices.SortFunc(deleted, func(a, b string) int { return cmp.Or(cmp.Compare(at(a), at(b)), cmp.Compare(a, b)) })
	for _, id := range deleted {
		if now <= at(id)+PurgeAfterMillis && !(crowded && len(kept) > maxBlocks*3/4) {
			break
		}
		for todo := []string{id}; len(todo) > 0; todo = todo[1:] {
			k := todo[0]
			if kept[k] == nil {
				continue
			}
			todo = append(todo, children[k]...)
			if !holds[k] {
				delete(kept, k)
			}
		}
	}
	return kept
}

// NextPurge is when the next of these blocks passes its retention, or 0.
func NextPurge(blocks map[string]any, now uint64) uint64 {
	var next uint64
	for _, value := range blocks {
		if at, ok := jsonUint(obj(value)["deleted"]); ok {
			if due := at + PurgeAfterMillis + 1; due > now && (next == 0 || due < next) {
				next = due
			}
		}
	}
	return next
}
