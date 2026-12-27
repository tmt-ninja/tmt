package colabschema

import (
	"fmt"
	"maps"
	"reflect"
)

// A guest is a person of another household on one page of the owner's. They edit
// its text and its blocks. What runs code, what owners and agents act on, and
// what is not on the page already stays as it is. This looks at what a change
// did, not at the operations that did it, so no operation leads around it.

// guestEdits are the blocks whose content is a guest's to edit. Every other one
// they may move, and nothing else: HTML runs in everyone's page, a question or
// a work item is a decision, and a type that is not named here is one of those
// until someone says otherwise.
var guestEdits = map[string]bool{
	"paragraph": true, "quote": true, "divider": true, "heading": true, "list": true, "todo": true,
	"table": true, "row": true, "card": true, "callout": true, "code": true, "image": true,
	"page-view": true, "chart": true, "diagram": true, blockTopic: true,
}

// GuestMakes reports a type of block that a guest may add. A row comes with a
// table's own operation, and a topic is the owner's to make.
func GuestMakes(kind string) bool { return guestEdits[kind] && kind != blockRow && kind != blockTopic }

func guestOnlyMoves(block fieldsMap) bool {
	return block != nil && !guestEdits[stringOf(block["type"])]
}

func refuseGuest(id, why string) error {
	return &BlockRefused{ID: id, Code: "COLAB_GUEST", Reason: why}
}

// GuestMay checks the result of a guest's change on a page. trash is what was
// off the page before it, and theirs says whether this guest deleted a block
// there: they bring nothing else back, or they could read it. With addsFiles
// their blocks may show every file that the page has.
func GuestMay(before PageState, trash map[string]any, r PageResult, theirs func(id string) bool, addsFiles bool) error {
	if r.Page.HTML != before.HTML || !reflect.DeepEqual(guestFixed(before.Meta), guestFixed(r.Page.Meta)) {
		return refuseGuest("", "a guest changes the page's title and its blocks only")
	}
	files := references(before.Blocks, false)
	for id, now := range r.Page.Blocks {
		old := before.Blocks[id]
		if old == nil && trash[id] != nil {
			if !theirs(id) {
				return refuseGuest(id, "a guest brings back only what they deleted")
			}
			old = trash[id]
		}
		if err := guestBlock(id, obj(old), obj(now), files, addsFiles); err != nil {
			return err
		}
	}
	for id, now := range r.Off {
		if old := before.Blocks[id]; old != nil {
			if guestKeeps(obj(old)) {
				return refuseGuest(id, "a guest does not delete this block")
			}
			if err := guestBlock(id, obj(old), obj(now), files, addsFiles); err != nil {
				return err
			}
		}
	}
	for id, old := range before.Blocks {
		if r.Page.Blocks[id] == nil && r.Off[id] == nil && guestKeeps(obj(old)) {
			return refuseGuest(id, "a guest does not delete this block")
		}
	}
	return nil
}

func guestBlock(id string, old, now fieldsMap, files map[string]bool, addsFiles bool) error {
	if SameBlock(old, now) {
		return nil
	}
	if guestOnlyMoves(old) || guestOnlyMoves(now) {
		if old == nil || !reflect.DeepEqual(unplaced(old), unplaced(now)) {
			return refuseGuest(id, "a guest only moves this block")
		}
		return nil
	}
	was, is := guestGiven(old), guestGiven(now)
	if was.topic && was.code == "" {
		was.code = is.code // the serve gives an old topic its code with any change
	}
	if was != is {
		return refuseGuest(id, "a guest does not set a topic or give a to-do to someone")
	}
	had := references(fieldsMap{id: old}, true)
	for token := range references(fieldsMap{id: now}, true) {
		if !addsFiles && !files[token] && !had[token] {
			return refuseGuest(id, "a guest adds no file")
		}
	}
	return nil
}

// given is what makes a heading a ticket and a to-do someone's work. That is the
// owner's to say, while the text and the tick are the page's.
type given struct {
	topic          bool
	code, assignee string
	fields         string // a topic block's owner and archive
}

func guestGiven(block fieldsMap) given {
	props := obj(block["props"])
	g := given{topic: props["topic"] == true, code: stringOf(props["code"]), assignee: stringOf(props["assignee"])}
	if block["type"] == blockTopic {
		g.topic, g.fields = true, fmt.Sprint(props["owner"], props["archived"])
	}
	return g
}

// guestKeeps are the blocks that a guest does not delete.
func guestKeeps(block fieldsMap) bool {
	return guestOnlyMoves(block) || guestGiven(block) != given{}
}

func unplaced(block fieldsMap) fieldsMap {
	block = maps.Clone(block)
	delete(block, "parent")
	delete(block, "pos")
	return block
}

func guestFixed(meta map[string]any) map[string]any {
	meta = maps.Clone(meta)
	delete(meta, "title")
	return meta
}

// GuestMeta is what a guest gets of a page's metadata: how the page looks, and
// the files that its blocks show.
func GuestMeta(meta, blocks map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"title", "icon", "pageType"} {
		if has(meta, key) {
			out[key] = meta[key]
		}
	}
	list, _ := meta["attachments"].([]any)
	shown := []any{}
	for _, file := range list {
		if GuestFile(blocks, stringOf(obj(file)["attachmentId"])) {
			shown = append(shown, file)
		}
	}
	if len(shown) > 0 {
		out["attachments"] = shown
	}
	return out
}

// GuestFile reports whether a block on the page shows this file.
func GuestFile(blocks map[string]any, id string) bool {
	if id == "" {
		return false
	}
	for token := range references(blocks, false) {
		if matches(token, id) {
			return true
		}
	}
	return false
}

// ShowsExactly reports whether the blocks show each of these files, and no
// other file of the page.
func ShowsExactly(blocks map[string]any, ids []string) bool {
	shown := map[string]bool{}
	for token := range references(blocks, false) {
		found := false
		for _, id := range ids {
			if matches(token, id) {
				shown[id], found = true, true
			}
		}
		if !found {
			return false
		}
	}
	return len(shown) == len(ids)
}
