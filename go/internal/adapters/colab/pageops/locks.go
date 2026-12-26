package pageops

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// The rule that an agent locks a block before it changes it, for the command and
// for the serve that makes the change.

const rootBlock = "root"

// ParentOf names the block that a block is in.
func ParentOf(blocks object, id string) string {
	block, _ := blocks[id].(object)
	parent, _ := block["parent"].(string)
	return parent
}

// Covers reports whether a lock on ids holds block: the block itself or one it is in.
func Covers(blocks object, ids map[string]bool, block string) bool {
	for range len(blocks) + 1 {
		if ids[block] {
			return true
		}
		if block = ParentOf(blocks, block); block == "" || block == rootBlock {
			return false
		}
	}
	return false
}

// TargetBlocks lists the blocks that a lock names.
func TargetBlocks(target object) map[string]bool {
	ids := map[string]bool{}
	named, _ := target["blocks"].([]any)
	for _, raw := range named {
		id, _ := raw.(string)
		ids[id] = true
	}
	return ids
}

// Siblings lists the blocks drawn in one container, in page order.
func Siblings(blocks object, parent string) []string {
	ids := []string{}
	for id, raw := range blocks {
		block, _ := raw.(object)
		if block["parent"] == parent && block["deleted"] == nil && block["type"] != "row" {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		x, _ := blocks[a].(object)["pos"].(string)
		y, _ := blocks[b].(object)["pos"].(string)
		return cmp.Or(cmp.Compare(x, y), cmp.Compare(a, b))
	})
	return ids
}

// lockedFor lists the blocks an op needs a lock on, before the batch itself
// adds any: those it names or takes into a topic, and for an insert the one it
// goes next to.
func lockedFor(blocks object, ops []any, attachments object) []string {
	needed := []string{}
	added := map[string]bool{}
	need := func(id string) {
		if id != "" && id != rootBlock && !added[id] && blocks[id] != nil && !slices.Contains(needed, id) {
			needed = append(needed, id)
		}
	}
	for _, raw := range ops {
		op, _ := raw.(object)
		id, _ := op["id"].(string)
		if op["op"] != "insert" {
			need(id)
			if op["op"] == "topic" {
				// It takes these in, as a move would.
				through, _ := op["through"].(string)
				held, _ := colabschema.TopicHolds(blocks, id, through)
				for _, held := range held {
					if block, _ := blocks[held].(object); block["deleted"] == nil {
						need(held)
					}
				}
			}
			if op["op"] != "move" {
				continue
			}
		}
		parent, _ := op["parent"].(string)
		after, placed := op["after"]
		switch near, _ := after.(string); {
		case near != "":
			need(near)
		case parent != "" && parent != rootBlock:
			need(parent)
		case op["op"] == "insert":
			if top := Siblings(blocks, rootBlock); len(top) > 0 {
				if placed {
					need(top[0])
				} else {
					need(top[len(top)-1])
				}
			}
		}
		if op["op"] == "insert" {
			added[id] = true
		}
	}
	removed, _ := attachments["remove"].([]any)
	for _, raw := range removed {
		file, _ := raw.(string)
		for id, block := range blocks {
			if text, err := json.Marshal(block); err == nil && file != "" && strings.Contains(string(text), file) {
				need(id)
			}
		}
	}
	return needed
}

// Locked reports whether holder's locks hold every block that the ops need a
// lock on. release lists those locks, which the change releases.
func Locked(locks []object, holder string, blocks object, ops []any, attachments object) (release, needed []string, held bool) {
	ids := map[string]bool{}
	release = []string{}
	whole := false
	for _, lock := range locks {
		if lock["released"] == true || lock["holder"].(object)["id"] != holder {
			continue
		}
		release = append(release, lock["lockId"].(string))
		target := lock["target"].(object)
		whole = whole || target["whole"] == true
		for block := range TargetBlocks(target) {
			ids[block] = true
		}
	}
	needed = lockedFor(blocks, ops, attachments)
	missing := slices.ContainsFunc(needed, func(block string) bool { return !whole && !Covers(blocks, ids, block) })
	return release, needed, !missing
}

// Clash reports whether a lock is on one of the blocks in ids, around it or
// inside it.
func Clash(blocks, lock object, ids map[string]bool) bool {
	target := lock["target"].(object)
	clash := target["whole"] == true
	theirs := TargetBlocks(target)
	for block := range ids {
		clash = clash || Covers(blocks, theirs, block)
	}
	for block := range theirs {
		clash = clash || Covers(blocks, ids, block)
	}
	return clash
}
