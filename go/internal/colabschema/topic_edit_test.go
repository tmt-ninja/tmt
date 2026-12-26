package colabschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// inOrder are the blocks of a page as somebody reads them.
func inOrder(blocks fieldsMap, parent string) (ids []string) {
	for _, s := range childrenOf(blocks, parent, false) {
		ids = append(append(ids, s.id), inOrder(blocks, s.id)...)
	}
	return ids
}

func topicTestPage(kinds ...string) fieldsMap {
	page := fieldsMap{}
	for i, kind := range kinds {
		b := fieldsMap{"type": kind, "parent": "root", "pos": fmt.Sprintf("b%02d5", i), "props": fieldsMap{}}
		switch kind {
		case "h3":
			b["type"], b["props"] = "heading", fieldsMap{"level": json.Number("3")}
		case "gone":
			b["type"], b["deleted"] = "paragraph", json.Number("50")
		}
		if b["type"] != "card" {
			b["text"] = plain(kind)
		}
		page[testID(i+1)] = b
	}
	return page
}

func TestAHeadingBecomesATopicAndBack(t *testing.T) {
	attr := fieldsMap{"writerId": testID(90), "timeMs": json.Number("100")}
	apply := func(page fieldsMap, ops ...any) (fieldsMap, error) {
		return applyBlocks(page, fieldsMap{"ops": ops}, fieldsMap{}, attr, nil)
	}
	must := func(page fieldsMap, ops ...any) fieldsMap {
		t.Helper()
		next, err := apply(page, ops...)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	held := func(page fieldsMap, topic int) (ids []string) {
		for _, s := range childrenOf(page, testID(topic), false) {
			ids = append(ids, s.id)
		}
		return ids
	}
	ids := func(of ...int) (list []string) {
		for _, n := range of {
			list = append(list, testID(n))
		}
		return list
	}
	page := topicTestPage("paragraph", "heading", "paragraph", "gone", "h3", "card", "heading", "paragraph")
	page[testID(9)] = fieldsMap{"type": "paragraph", "parent": testID(6), "pos": "b", "props": fieldsMap{}, "text": plain("in the card")}
	page[testID(2)].(fieldsMap)["props"] = fieldsMap{"progress": "off", "topic": true}

	made := must(page, fieldsMap{"op": "topic", "id": testID(2)})
	if got := held(made, 2); !slices.Equal(got, ids(3, 5, 6)) || !slices.Equal(inOrder(made, "root"), inOrder(page, "root")) {
		t.Fatal(got, inOrder(made, "root"))
	}
	props := obj(obj(made[testID(2)])["props"])
	if obj(made[testID(2)])["type"] != "topic" || props["progress"] != "off" || props["code"] == nil || has(props, "topic") {
		t.Fatal(made[testID(2)])
	}
	back := must(made, fieldsMap{"op": "untopic", "id": testID(2)})
	for id, b := range page {
		if id != testID(2) && !reflect.DeepEqual(back[id], b) {
			t.Error("not as it was:", id, back[id])
		}
	}
	// Undoing that names the last block, so a heading that was in the topic goes back in.
	// What was deleted in between goes along, and comes back in the topic.
	if obj(made[testID(4)])["parent"] != testID(2) || obj(must(made, fieldsMap{"op": "restore", "id": testID(4)})[testID(4)])["parent"] != testID(2) {
		t.Fatal(made[testID(4)])
	}
	if got := held(must(page, fieldsMap{"op": "topic", "id": testID(2), "through": testID(4)}), 2); !slices.Equal(got, ids(3)) {
		t.Fatal(got)
	}
	if got := held(must(page, fieldsMap{"op": "topic", "id": testID(2), "through": testID(2)}), 2); len(got) != 0 {
		t.Fatal(got)
	}
	// A deleted topic stays on the page, and is no end of another one.
	left := must(page, fieldsMap{"op": "topic", "id": testID(7)}, fieldsMap{"op": "delete", "id": testID(7)}, fieldsMap{"op": "topic", "id": testID(2)})
	if obj(left[testID(7)])["parent"] != "root" || !slices.Equal(held(left, 2), ids(3, 5, 6)) {
		t.Fatal(left[testID(7)], held(left, 2))
	}
	wide := must(page, fieldsMap{"op": "topic", "id": testID(2), "through": testID(8)})
	if got := held(wide, 2); !slices.Equal(got, ids(3, 5, 6, 7, 8)) {
		t.Fatal(got)
	}
	both := must(page, fieldsMap{"op": "topic", "id": testID(2)}, fieldsMap{"op": "topic", "id": testID(7)})
	if !slices.Equal(held(both, 7), ids(8)) || !slices.Equal(inOrder(both, "root"), inOrder(page, "root")) {
		t.Fatal(held(both, 7))
	}
	archived := maps.Clone(made)
	line := maps.Clone(obj(made[testID(2)]))
	line["props"] = fieldsMap{"archived": fieldsMap{"at": json.Number("1"), "by": "Ben"}}
	archived[testID(2)] = line
	for name, c := range map[string]struct {
		page fieldsMap
		op   fieldsMap
	}{
		"level 3":         {page, fieldsMap{"op": "topic", "id": testID(5)}},
		"text":            {page, fieldsMap{"op": "topic", "id": testID(3)}},
		"a topic again":   {made, fieldsMap{"op": "topic", "id": testID(2)}},
		"before it":       {page, fieldsMap{"op": "topic", "id": testID(2), "through": testID(1)}},
		"over a topic":    {both, fieldsMap{"op": "topic", "id": testID(2), "through": testID(8)}},
		"no such end":     {page, fieldsMap{"op": "topic", "id": testID(2), "through": testID(80)}},
		"another field":   {page, fieldsMap{"op": "topic", "id": testID(2), "props": fieldsMap{}}},
		"not a topic":     {page, fieldsMap{"op": "untopic", "id": testID(2)}},
		"an archived one": {archived, fieldsMap{"op": "untopic", "id": testID(2)}},
	} {
		var refused *BlockRefused
		if _, err := apply(c.page, c.op); !errors.As(err, &refused) && !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Whatever is made and unmade in whatever order, and moved about between, nobody
// reads the page in another order for it, and no block is lost.
func TestTopicsKeepTheOrderOfThePage(t *testing.T) {
	attr := fieldsMap{"writerId": testID(90), "timeMs": json.Number("100")}
	kinds := []string{"paragraph", "paragraph", "heading", "h3", "card", "gone"}
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 1))
		row := make([]string, 25)
		for i := range row {
			row[i] = kinds[r.IntN(len(kinds))]
		}
		page := topicTestPage(row...)
		for step := range 40 {
			id := testID(r.IntN(len(row)) + 1)
			op, moves := fieldsMap{"op": []string{"topic", "untopic", "move"}[r.IntN(3)], "id": id}, false
			if op["op"] == "move" {
				near := testID(r.IntN(len(row)) + 1)
				op["parent"], op["after"], moves = obj(page[near])["parent"], near, true
			}
			next, err := applyBlocks(page, fieldsMap{"ops": []any{op}}, fieldsMap{}, attr, nil)
			if err != nil {
				continue // refused: a card in a card, a block after itself, and the like
			}
			if len(next) != len(page) || !moves && !slices.Equal(inOrder(next, "root"), inOrder(page, "root")) {
				t.Fatalf("seed %d, step %d: %v", seed, step, op)
			}
			page = next
		}
	}
}

// The code of a new topic names it in the whole space, so it is longer than that
// of a marked heading. A heading that has a code keeps it.
func TestANewTopicHasALongerCode(t *testing.T) {
	first, second := "8f4a1b2c-0000-4000-8000-000000000001", "8f4a1b2c-0000-4000-8000-000000000002"
	topic := func(props fieldsMap) fieldsMap { return fieldsMap{"type": "topic", "props": props} }
	mark := fieldsMap{"type": "heading", "props": fieldsMap{"topic": true}}
	for _, c := range []struct {
		blocks fieldsMap
		want   map[string]string
	}{
		{fieldsMap{first: mark}, map[string]string{first: "T-8F4A"}},
		{fieldsMap{first: topic(fieldsMap{})}, map[string]string{first: "T-8F4A1B"}},
		{fieldsMap{first: topic(fieldsMap{}), second: topic(fieldsMap{})}, map[string]string{first: "T-8F4A1B", second: "T-8F4A1B2"}},
		{fieldsMap{first: topic(fieldsMap{"code": "T-8F4A"}), second: topic(fieldsMap{})}, map[string]string{first: "T-8F4A", second: "T-8F4A1B"}},
	} {
		if got := TopicCodes(c.blocks); !maps.Equal(got, c.want) {
			t.Error(got, c.want)
		}
	}
}

// The browser has the same example (thread-records.test.ts).
func TestAWritersChatOfATopicHasItsOwnID(t *testing.T) {
	writer, topic := "0f1e2d3c-4b5a-4968-b777-8695a4b3c2d1", "a1b2c3d4-e5f6-4a7b-8c9d-0123456789ab"
	want := "aeaceee8-aeac-4313-bbea-87b6e1d44b7a"
	if got := TopicChatID(writer, topic); got != want || !colabmodel.ValidGeneratedID(got) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := TopicChatID("somebody", topic); got != "" {
		t.Fatalf("got %q for a writer that is none", got)
	}
}
