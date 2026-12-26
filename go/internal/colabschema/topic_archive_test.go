package colabschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func topicPage() fieldsMap {
	text := func(s string) fieldsMap { return fieldsMap{"s": s, "marks": []any{}} }
	gone := json.Number("5")
	return fieldsMap{
		testID(1): fieldsMap{"type": "topic", "parent": "root", "pos": "a1", "props": fieldsMap{"code": "T-" + topicDigits(testID(1))[:6]}, "text": text("Launch")},
		testID(2): fieldsMap{"type": "card", "parent": testID(1), "pos": "a1", "props": fieldsMap{}},
		testID(3): fieldsMap{"type": "question", "parent": testID(2), "pos": "a1", "props": fieldsMap{"description": "Why"}, "text": text("Ship?")},
		testID(4): fieldsMap{"type": "paragraph", "parent": testID(1), "pos": "a2", "props": fieldsMap{}, "text": text("Words")},
		testID(5): fieldsMap{"type": "paragraph", "parent": testID(1), "pos": "a3", "props": fieldsMap{}, "text": text("Removed"), "deleted": gone},
		testID(6): fieldsMap{"type": "paragraph", "parent": "root", "pos": "a2", "props": fieldsMap{}, "text": text("After")},
	}
}

func TestATopicIsArchivedAndBroughtBack(t *testing.T) {
	attr := func(at string) fieldsMap { return fieldsMap{"writerId": testID(7), "timeMs": json.Number(at)} }
	must := func(blocks fieldsMap, err error) fieldsMap {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err = ValidateBlocks(blocks); err != nil {
			t.Fatal(err, blocks)
		}
		return blocks
	}
	edit := func(blocks fieldsMap, action string, body fieldsMap, at string) (fieldsMap, error) {
		content, err := EditContent(fieldsMap{"html": "", "meta": fieldsMap{"title": "Plan", "pageType": "blocks"}, "blocks": blocks}, "", nil, nil, nil,
			fieldsMap{"kind": "topic", "action": action, "body": body, "attribution": attr(at)}, nil)
		return obj(content["blocks"]), err
	}
	base := topicPage()
	own := must(ArchivedTopic(base, testID(1)))
	if len(own) != 3 || obj(own[testID(2)])["parent"] != blockRoot || obj(own[testID(3)])["parent"] != testID(2) || obj(own[testID(4)])["parent"] != blockRoot {
		t.Fatal(own)
	}
	away := must(edit(base, "topic.archive", fieldsMap{"id": testID(1), "by": "Ada"}, "100"))
	if got := obj(obj(obj(away[testID(1)])["props"])["archived"]); got["by"] != "Ada" || got["at"] != json.Number("100") {
		t.Fatal(got)
	}
	if !BlockHidden(away, testID(3)) || obj(away[testID(5)])["deleted"] != json.Number("5") || BlockHidden(away, testID(6)) {
		t.Fatal(away)
	}
	back := func(from fieldsMap, line fieldsMap) fieldsMap {
		t.Helper()
		return must(edit(from, "topic.unarchive", fieldsMap{"id": testID(1), "line": line, "blocks": own}, "200"))
	}
	line := obj(away[testID(1)])
	if got := back(away, line); !reflect.DeepEqual(got, base) {
		t.Fatal(got)
	}
	// The originals and the line can be cleaned up.
	late := uint64(200 + PurgeAfterMillis)
	purged := PurgeBlocks(away, late, false)
	if len(purged) != 2 {
		t.Fatal(purged)
	}
	whole := PurgeBlocks(base, late, false)
	if got := back(purged, line); !reflect.DeepEqual(got, whole) {
		t.Fatal(got)
	}
	delete(purged, testID(1))
	got := back(purged, line)
	if order := inOrder(got, blockRoot); order[0] != testID(6) || order[1] != testID(1) || len(got) != len(whole) {
		t.Fatal(got)
	}
	// A deleted line comes back in its place.
	hidden := must(applyBlocks(away, fieldsMap{"ops": []any{fieldsMap{"op": "delete", "id": testID(1)}}}, fieldsMap{}, attr("150"), nil))
	if got := back(hidden, line); !reflect.DeepEqual(got, base) {
		t.Fatal(got)
	}
	// Somebody took a removed block out of it meanwhile: it stays where it is.
	taken := must(applyBlocks(away, fieldsMap{"ops": []any{
		fieldsMap{"op": "move", "id": testID(2), "parent": "root"}, fieldsMap{"op": "restore", "id": testID(2)},
	}}, fieldsMap{}, attr("150"), nil))
	got = back(taken, line)
	if obj(got[testID(2)])["parent"] != blockRoot || len(got) != len(base)+2 {
		t.Fatal(got)
	}
	cards := 0
	for _, child := range childrenOf(got, testID(1), false) {
		if b := obj(got[child.id]); b["type"] == "card" && len(childrenOf(got, child.id, false)) == 1 {
			cards++
		}
	}
	if cards != 1 || len(childrenOf(got, testID(1), false)) != 2 {
		t.Fatal(got)
	}

	for name, try := range map[string]func() (fieldsMap, error){
		"archive a paragraph": func() (fieldsMap, error) {
			return edit(base, "topic.archive", fieldsMap{"id": testID(4), "by": "Ada"}, "1")
		},
		"archive twice": func() (fieldsMap, error) {
			return edit(away, "topic.archive", fieldsMap{"id": testID(1), "by": "Ada"}, "1")
		},
		"bring an open one": func() (fieldsMap, error) {
			return edit(base, "topic.unarchive", fieldsMap{"id": testID(1), "line": line, "blocks": own}, "1")
		},
		"copy an archived one": func() (fieldsMap, error) { return ArchivedTopic(away, testID(1)) },
	} {
		var refused *BlockRefused
		if _, err := try(); !errors.As(err, &refused) || strings.TrimSpace(refused.Reason) == "" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
