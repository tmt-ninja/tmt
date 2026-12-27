package colabschema

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestATopicOnThePage(t *testing.T) {
	text := func(s string) fieldsMap { return fieldsMap{"s": s, "marks": []any{}} }
	base := fieldsMap{
		testID(1): fieldsMap{"type": "topic", "parent": "root", "pos": "a1", "props": fieldsMap{}, "text": text("Launch")},
		testID(2): fieldsMap{"type": "card", "parent": testID(1), "pos": "a1", "props": fieldsMap{}},
		testID(3): fieldsMap{"type": "question", "parent": testID(2), "pos": "a1", "props": fieldsMap{"description": "Why"}, "text": text("Ship?")},
		testID(4): fieldsMap{"type": "paragraph", "parent": "root", "pos": "a2", "props": fieldsMap{}, "text": text("After")},
		testID(5): fieldsMap{"type": "topic", "parent": "root", "pos": "a3", "props": fieldsMap{}, "text": text("Next")},
		testID(6): fieldsMap{"type": "heading", "parent": "root", "pos": "a4", "props": fieldsMap{}, "text": text("Plan")},
	}
	if err := ValidateBlocks(base); err != nil {
		t.Fatal(err)
	}
	attr := fieldsMap{"writerId": testID(7), "timeMs": json.Number("100")}
	meta := fieldsMap{}
	apply := func(from fieldsMap, op fieldsMap) (fieldsMap, error) {
		return applyBlocks(from, fieldsMap{"ops": []any{op}}, meta, attr, nil)
	}
	for name, op := range map[string]fieldsMap{
		"made gone": {"op": "insert", "id": testID(9), "type": "topic", "text": "New", "props": fieldsMap{"archived": fieldsMap{"at": json.Number("1"), "by": "Ada"}}},
		"made in":   {"op": "insert", "id": testID(9), "type": "topic", "text": "New", "parent": testID(1)},
		"archive":   {"op": "props", "id": testID(1), "set": fieldsMap{"archived": fieldsMap{"at": json.Number("1"), "by": "Ada"}}},
		"unarchive": {"op": "props", "id": testID(1), "unset": []any{"archived"}},
		"no agent":  {"op": "props", "id": testID(1), "set": fieldsMap{"owner": "Ada"}},
		"retype":    {"op": "retype", "id": testID(6), "type": "topic"},
		"nested":    {"op": "move", "id": testID(5), "parent": testID(1)},
		"carded":    {"op": "move", "id": testID(5), "parent": testID(2)},
	} {
		var refused *BlockRefused
		if _, err := apply(base, op); !errors.As(err, &refused) || strings.TrimSpace(refused.Reason) == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What is on the page works as in a card: text, places, deleting, restoring.
	page := base
	for _, op := range []fieldsMap{
		{"op": "text", "id": testID(1), "set": "Launch week", "base": "Launch"},
		{"op": "props", "id": testID(1), "set": fieldsMap{"owner": fieldsMap{"id": "20000000-0000-4000-8000-000000000008", "name": "Ada"}}},
		{"op": "props", "id": testID(1), "unset": []any{"owner"}},
		{"op": "move", "id": testID(4), "parent": testID(1)},
		{"op": "move", "id": testID(2), "parent": "root"},
		{"op": "move", "id": testID(2), "parent": testID(1)},
	} {
		next, err := apply(page, op)
		if err != nil {
			t.Fatal(op, err)
		}
		page = next
	}
	if got := TopicCodes(page)[testID(1)]; got == "" || obj(obj(page[testID(1)])["props"])["code"] != got {
		t.Fatal("a topic without a code gets one with the next change", got)
	}
	// Two levels below it, a question goes with the topic and comes back with it.
	asks := func(blocks fieldsMap) bool {
		meta := fieldsMap{}
		if err := registerQuestions(fieldsMap{}, blocks, meta, attr); err != nil {
			t.Fatal(err)
		}
		list, _ := meta["questions"].([]any)
		return len(list) == 1
	}
	gone, err := apply(page, fieldsMap{"op": "delete", "id": testID(1)})
	if err != nil || !BlockHidden(gone, testID(3)) || asks(gone) {
		t.Fatal("a question in a deleted topic is still asked", err)
	}
	if back, err := apply(gone, fieldsMap{"op": "restore", "id": testID(1)}); err != nil || !asks(back) {
		t.Fatal("a question did not come back with its topic", err)
	}
	// Cut and paste of a whole topic keeps it: back and to another place at once.
	pasted, err := applyBlocks(gone, fieldsMap{"ops": []any{
		fieldsMap{"op": "restore", "id": testID(1)},
		fieldsMap{"op": "move", "id": testID(1), "parent": "root", "after": testID(6)},
	}}, fieldsMap{}, attr, nil)
	if err != nil || BlockHidden(pasted, testID(3)) || stringOf(obj(pasted[testID(1)])["pos"]) <= "a4" {
		t.Fatal("a cut topic was not pasted", err)
	}
}

func TestNothingGoesIntoAnArchivedTopic(t *testing.T) {
	page := fieldsMap{
		testID(1): fieldsMap{"type": "topic", "parent": "root", "pos": "a1", "props": fieldsMap{"archived": fieldsMap{"at": json.Number("1"), "by": "Ben"}}, "text": plain("Launch")},
		testID(2): fieldsMap{"type": "paragraph", "parent": testID(1), "pos": "a1", "props": fieldsMap{}, "text": plain("Gone"), "deleted": json.Number("1")},
		testID(3): fieldsMap{"type": "paragraph", "parent": "root", "pos": "a2", "props": fieldsMap{}, "text": plain("Here")},
	}
	attr := fieldsMap{"writerId": testID(7), "timeMs": json.Number("100")}
	for _, op := range []fieldsMap{
		{"op": "insert", "id": testID(4), "type": "paragraph", "parent": testID(1), "text": "Lost"},
		{"op": "move", "id": testID(3), "parent": testID(1)},
		{"op": "restore", "id": testID(2)},
	} {
		var refused *BlockRefused
		if _, err := applyBlocks(page, fieldsMap{"ops": []any{op}}, fieldsMap{}, attr, nil); !errors.As(err, &refused) || !strings.Contains(refused.Reason, "archived") {
			t.Errorf("%v: %v", op["op"], err)
		}
	}
	if _, err := applyBlocks(page, fieldsMap{"ops": []any{fieldsMap{"op": "text", "id": testID(1), "set": "Launched", "base": "Launch"}}}, fieldsMap{}, attr, nil); err != nil {
		t.Error(err)
	}
}
