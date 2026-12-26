package colabschema

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
)

// An archived topic is a line on its page and a page of its own with the same
// ID, which holds its blocks (#9479). The owner's serve writes both pages in one
// transaction; what each of them gets is here.

// ArchivedTopic is the content of a topic's own page: every block that somebody
// can see in the topic, with its ID and its place. What was deleted stays behind.
func ArchivedTopic(blocks map[string]any, id string) (map[string]any, error) {
	topic := obj(blocks[id])
	if err := openTopic(topic); err != nil {
		return nil, err
	}
	out := fieldsMap{}
	for todo := []string{id}; len(todo) > 0; todo = todo[1:] {
		for _, child := range childrenOf(blocks, todo[0], false) {
			block := maps.Clone(obj(blocks[child.id]))
			if todo[0] == id {
				block["parent"] = blockRoot
			}
			out[child.id] = block
			todo = append(todo, child.id)
		}
	}
	return out, nil
}

func openTopic(topic fieldsMap) error {
	if topic["type"] != blockTopic || has(topic, "deleted") {
		return refuse("the block is not a topic on the page")
	}
	if has(obj(topic["props"]), "archived") {
		return refuse("the topic is archived already")
	}
	return nil
}

// archiveTopic leaves the line. What the topic held is deleted here, as any
// block is: it can be cleaned up later, since the topic's own page has it.
func archiveTopic(blocks fieldsMap, id string, by any, attr fieldsMap) (fieldsMap, error) {
	topic := maps.Clone(obj(blocks[id]))
	if err := openTopic(topic); err != nil {
		return nil, err
	}
	next := maps.Clone(blocks)
	for _, child := range childrenOf(blocks, id, false) {
		block := maps.Clone(obj(blocks[child.id]))
		block["deleted"] = attr["timeMs"]
		next[child.id] = block
	}
	props := maps.Clone(obj(topic["props"]))
	props["archived"] = fieldsMap{"at": attr["timeMs"], "by": by}
	topic["props"] = props
	next[id] = topic
	// The code that the line and the topic's page both name.
	persistTopicCodes(next)
	return next, nil
}

// bringTopicBack opens the topic again with these blocks, which come from its
// own page. They take the place of what was deleted here when it was archived. A
// line that somebody deleted comes back too, and at the end of the page when
// nothing is left of it. An ID that is in use on the page by now stays there, and
// the block that comes back gets another one.
func bringTopicBack(blocks fieldsMap, id string, line, held, attr fieldsMap) (fieldsMap, error) {
	next := maps.Clone(blocks)
	topic := maps.Clone(obj(blocks[id]))
	if topic == nil {
		topic = maps.Clone(line)
		if topic["type"] != blockTopic {
			return nil, ErrInvalid
		}
		last := ""
		if there := childrenOf(blocks, blockRoot, true); len(there) > 0 {
			last = there[len(there)-1].pos
		}
		topic["parent"], topic["pos"] = blockRoot, between(last, "")
	}
	props := maps.Clone(obj(topic["props"]))
	if topic["type"] != blockTopic || !has(props, "archived") {
		return nil, refuse("the topic is not archived")
	}
	delete(props, "archived")
	delete(topic, "deleted")
	topic["props"] = props
	next[id] = topic

	names := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(held)) {
		names[key] = key
		if was := obj(blocks[key]); was != nil && !wasIn(blocks, was, id) {
			for n := 0; blocks[names[key]] != nil || held[names[key]] != nil; n++ {
				names[key] = derivedID(id, key, n)
			}
		}
	}
	for key, value := range held {
		block := maps.Clone(obj(value))
		parent := stringOf(block["parent"])
		switch {
		case parent == blockRoot:
			block["parent"] = id
		case names[parent] != "":
			block["parent"] = names[parent]
		default:
			return nil, ErrInvalid
		}
		next[names[key]] = block
	}
	return next, nil
}

// wasIn reports whether a block of the page may give its ID back to the topic
// that it was in: it is deleted, or under something that is, in that topic.
func wasIn(blocks, block fieldsMap, topic string) bool {
	hidden := has(block, "deleted")
	for depth := 0; depth < 5; depth++ {
		parent := stringOf(block["parent"])
		if parent == topic {
			return hidden
		}
		if block = obj(blocks[parent]); block == nil {
			return hidden
		}
		hidden = hidden || has(block, "deleted")
	}
	return false
}

func derivedID(topic, block string, n int) string {
	b := sha256.Sum256(fmt.Appendf(nil, "tmt-colab/topic-back/v1\x00%s\x00%s\x00%d", topic, block, n))
	b[6], b[8] = b[6]&15|64, b[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// editTopicArchive is the write on the page that has the line.
func editTopicArchive(blocks, meta fieldsMap, action string, body, attr fieldsMap) (fieldsMap, error) {
	id := stringOf(body["id"])
	var next fieldsMap
	var err error
	switch {
	case action == "topic.archive" && shape(body, "id by", ""):
		next, err = archiveTopic(blocks, id, body["by"], attr)
	case action == "topic.unarchive" && shape(body, "id line blocks", "") && obj(body["blocks"]) != nil:
		if next, err = bringTopicBack(blocks, id, obj(body["line"]), obj(body["blocks"]), attr); err == nil {
			persistTopicCodes(next)
			err = registerQuestions(blocks, next, meta, attr)
		}
	default:
		return nil, ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	if len(next) > maxBlocks {
		return nil, tooManyBlocks(len(next))
	}
	return next, nil
}

// TopicRecord is the name of the file with the comments that an archived topic
// had, in the form of an export's conversations.
const TopicRecord = "conversations.json"

// TopicRecordOf is the ID of that file on a topic's own page, or empty. A file
// that a block shows is somebody's own, whatever its name.
func TopicRecordOf(content map[string]any) string {
	meta := obj(content["meta"])
	list, _ := meta["attachments"].([]any)
	if !has(meta, "topicOf") {
		return ""
	}
	for _, value := range list {
		if file := obj(value); file["filename"] == TopicRecord && !GuestFile(obj(content["blocks"]), stringOf(file["attachmentId"])) {
			return stringOf(file["attachmentId"])
		}
	}
	return ""
}
