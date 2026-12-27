package pageschema

import (
	"encoding/json"
	"maps"
	"slices"
)

// A page's marked headings become topic blocks in one batch, and topic blocks
// marked headings again (#9479). Neither gives a block another ID, text or place.

// TopicsToConvert are the operations that make a topic block of each heading that
// is marked as one, and the codes of those in a card, which stay headings.
func TopicsToConvert(blocks map[string]any) (ops []any, inCards []string) {
	codes := TopicCodes(blocks)
	for _, id := range slices.Sorted(maps.Keys(codes)) {
		if b := obj(blocks[id]); b["type"] == blockTopic {
			continue
		} else if b["parent"] != blockRoot {
			inCards = append(inCards, codes[id])
			continue
		}
		ops = append(ops, fieldsMap{"op": "topic", "id": id})
	}
	return ops, inCards
}

// TopicsToRevert are the operations that make a marked heading of each open
// topic. owned counts those with an agent of their own, which a heading cannot
// have, and stay the topics that are archived or deleted.
func TopicsToRevert(blocks map[string]any) (ops []any, owned, stay int) {
	for _, id := range slices.Sorted(maps.Keys(blocks)) {
		b := obj(blocks[id])
		if b["type"] != blockTopic {
			continue
		}
		props := obj(b["props"])
		if has(b, "deleted") || has(props, "archived") {
			stay++
			continue
		}
		if has(props, "owner") {
			owned++
		}
		ops = append(ops, fieldsMap{"op": "untopic", "id": id},
			fieldsMap{"op": "props", "id": id, "set": fieldsMap{"topic": true, "level": json.Number("2")}, "unset": []any{}})
	}
	return ops, owned, stay
}

// TopicsApplied are the blocks as ops would leave them.
func TopicsApplied(blocks map[string]any, ops []any) (map[string]any, error) {
	return changeBlocks(blocks, fieldsMap{"ops": ops}, fieldsMap{"timeMs": uint64(1)}, new(batchWork), nil)
}

// AsideFromTopics is all that is in blocks except what a conversion changes: what
// marks a topic, and whether its blocks are in it or follow it. The order is that
// of the live blocks as a person reads them.
func AsideFromTopics(blocks map[string]any) map[string]any {
	codes, same := TopicCodes(blocks), fieldsMap{}
	for id, raw := range blocks {
		b, props := maps.Clone(obj(raw)), maps.Clone(obj(obj(raw)["props"]))
		if codes[id] != "" || b["type"] == blockTopic {
			b["type"] = blockTopic
			delete(props, "topic")
			delete(props, "level")
			delete(props, "owner")
			if codes[id] != "" {
				props["code"] = codes[id]
			}
		}
		if obj(blocks[stringOf(b["parent"])])["type"] == blockTopic {
			b["parent"] = blockRoot
		}
		b["props"] = props
		delete(b, "pos")
		same[id] = b
	}
	order := []any{}
	var read func(string)
	read = func(parent string) {
		for _, s := range childrenOf(blocks, parent, false) {
			order = append(order, s.id)
			read(s.id)
		}
	}
	read(blockRoot)
	return fieldsMap{"blocks": same, "order": order}
}
