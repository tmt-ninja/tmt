package colabschema

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type sibling struct {
	id  string
	pos string
}

// childrenOf are the blocks right in a parent in page order. With deleted ones
// it has also those that somebody can bring back.
func childrenOf(blocks fieldsMap, parent string, deleted bool) []sibling {
	var list []sibling
	for id, value := range blocks {
		if b := obj(value); b["parent"] == parent && (deleted || !has(b, "deleted")) {
			list = append(list, sibling{id, stringOf(b["pos"])})
		}
	}
	slices.SortFunc(list, func(a, b sibling) int { return cmp.Or(cmp.Compare(a.pos, b.pos), cmp.Compare(a.id, b.id)) })
	return list
}

// TopicHolds are the blocks that a heading of the page takes with it when it
// becomes a topic: up to the next heading of level 2 or topic, or with through up
// to that block, and none when that is the heading itself. Deleted blocks among
// them go along, so that they come back where they were; a deleted topic stays on
// the page. It is false when the heading cannot become one that way.
func TopicHolds(blocks map[string]any, id, through string) ([]string, bool) {
	b := obj(blocks[id])
	if !topicHeading(b) || b["parent"] != blockRoot {
		return nil, false
	}
	ids := []string{}
	if through == id {
		return ids, true
	}
	list := childrenOf(blocks, blockRoot, true)
	for _, s := range list[slices.IndexFunc(list, func(s sibling) bool { return s.id == id })+1:] {
		next := obj(blocks[s.id])
		if next["type"] == blockTopic && has(next, "deleted") {
			continue
		}
		if next["type"] == blockTopic || through == "" && topicHeading(next) {
			break
		}
		ids = append(ids, s.id)
		if s.id == through {
			return ids, true
		}
	}
	return ids, through == ""
}

func topicHeading(b fieldsMap) bool {
	level, _ := jsonUint(obj(b["props"])["level"])
	return b["type"] == "heading" && level != 3 && !has(b, "deleted")
}

// makeTopic turns a heading into a topic that holds what follows it. No block
// gets another ID or place in the order.
func makeTopic(blocks, op fieldsMap, id string) error {
	if err := onlyKeys(op, "op id through"); err != nil {
		return err
	}
	through := stringOf(op["through"])
	if has(op, "through") && (through == "" || blocks[through] == nil) {
		return notFound(through)
	}
	held, ok := TopicHolds(blocks, id, through)
	if !ok {
		return refuse("only a heading of level 2 that stands on the page itself becomes a topic, and it holds blocks that follow it, up to the next topic")
	}
	topic, props := maps.Clone(obj(blocks[id])), fieldsMap{}
	for _, key := range []string{"code", "progress"} {
		put(props, key, obj(topic["props"])[key])
	}
	topic["type"], topic["props"] = blockTopic, props
	blocks[id] = topic
	for _, child := range held {
		b := maps.Clone(obj(blocks[child]))
		b["parent"] = id
		blocks[child] = b
	}
	return nil
}

// unmakeTopic turns a topic back into a heading that the blocks it held follow.
// They keep their places in the order, and their positions where those say so.
func unmakeTopic(blocks, op fieldsMap, id string) error {
	if err := onlyKeys(op, "op id"); err != nil {
		return err
	}
	b := obj(blocks[id])
	if b["type"] != blockTopic || hasAny(b, "deleted") {
		return refuse("the block is not a topic on the page")
	}
	if has(obj(b["props"]), "archived") {
		return refuse("the topic is archived; unarchive it first")
	}
	held := childrenOf(blocks, id, true)
	from, next := stringOf(b["pos"]), ""
	for _, s := range childrenOf(blocks, blockRoot, true) {
		after := obj(blocks[s.id])
		if s.pos > from && !(after["type"] == blockTopic && has(after, "deleted")) {
			next = s.pos
			break
		}
	}
	places, last := make(map[string]string, len(held)), from
	for _, s := range held {
		if s.pos <= last || next != "" && s.pos >= next {
			places = make(map[string]string, len(held))
			ids := make([]string, len(held))
			for i := range held {
				ids[i] = held[i].id
			}
			spread(places, ids, from, next)
			break
		}
		places[s.id], last = s.pos, s.pos
	}
	for _, s := range held {
		if !validPos(places[s.id]) {
			return errBlockLimit
		}
		child := maps.Clone(obj(blocks[s.id]))
		child["parent"], child["pos"] = blockRoot, places[s.id]
		blocks[s.id] = child
	}
	heading, props := maps.Clone(b), fieldsMap{}
	for _, key := range []string{"code", "progress"} {
		put(props, key, obj(b["props"])[key])
	}
	heading["type"], heading["props"] = "heading", props
	blocks[id] = heading
	return nil
}

// TopicChatID is the ID of a writer's Chat thread of a topic (#9479), an
// ordinary thread on the topic's block: the digits of both IDs, one XOR the
// other, as a version 4 UUID.
func TopicChatID(writer, topic string) string {
	if !colabmodel.ValidGeneratedID(writer) || !colabmodel.ValidGeneratedID(topic) {
		return ""
	}
	const digits = "0123456789abcdef"
	id := []byte(writer)
	for i, c := range id {
		switch i {
		case 8, 13, 14, 18, 23: // the hyphens and the version
			continue
		}
		digit := strings.IndexByte(digits, c) ^ strings.IndexByte(digits, topic[i])
		if i == 19 {
			digit |= 8 // the variant
		}
		id[i] = digits[digit]
	}
	return string(id)
}
