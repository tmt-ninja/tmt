//go:build colabshare

package serve

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageops"
)

func (f *fixture) convert(t *testing.T, operation string, check bool, want int) (TopicsConverted, string) {
	t.Helper()
	code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, TopicAsk{Version: 1, Operation: operation, Page: id(1), Check: check}))
	must(t, err)
	if code != want {
		t.Fatal(code, string(raw))
	}
	var out TopicsConverted
	if code == 200 {
		must(t, json.Unmarshal(raw, &out))
	}
	return out, string(raw)
}

// markedPage has two marked headings with blocks, a deleted block, a file, a
// question and a comment, a plain heading after them, and a marked one in a card.
func markedPage(t *testing.T) *fixture {
	f, attach := withFiles(t)
	marked := object{"level": 2, "topic": true}
	file := attach("plan.txt", []byte("plan"))
	for _, op := range []object{
		{"op": "insert", "id": id(71), "type": "heading", "text": "Launch", "props": marked},
		{"op": "insert", "id": id(72), "type": "card"},
		{"op": "insert", "id": id(73), "type": "paragraph", "parent": id(72), "text": "Two levels down."},
		{"op": "insert", "id": id(74), "type": "question", "text": "Ship?", "props": object{"description": "Why"}},
		{"op": "insert", "id": id(75), "type": "image", "props": fileProps(file)},
		{"op": "insert", "id": id(76), "type": "paragraph", "text": "Gone"},
		{"op": "insert", "id": id(77), "type": "heading", "text": "Search", "props": object{"level": 2, "topic": true, "progress": "off"}},
		{"op": "insert", "id": id(78), "type": "paragraph", "text": "It finds words."},
		{"op": "insert", "id": id(79), "type": "heading", "text": "Notes", "props": object{"level": 2}},
		{"op": "insert", "id": id(80), "type": "card"},
		{"op": "insert", "id": id(81), "type": "heading", "parent": id(80), "text": "Inside", "props": marked},
		{"op": "delete", "id": id(76)},
	} {
		f.command(t, op)
	}
	f.commentOn(t, id(73), 90)
	return f
}

func (f *fixture) order(t *testing.T) (ids []string) {
	for _, row := range pageops.List(f.blocks(t), false) {
		ids = append(ids, row["id"].(string))
	}
	return ids
}

func TestAPagesMarkedHeadingsBecomeTopicsAndGoBack(t *testing.T) {
	f := markedPage(t)
	before, order, own := f.blocks(t), f.order(t), f.contentOf(t, id(1))["meta"]
	would, _ := f.convert(t, "convert", true, 200)
	if !would.Changed || would.Topics != 2 || len(would.InCards) != 1 || would.Threads != 1 || would.Questions != 1 || would.Files != 1 || would.Blocks != len(before) {
		t.Fatal(would)
	}
	if !reflect.DeepEqual(f.blocks(t), before) {
		t.Fatal("a check changed the page")
	}
	done, _ := f.convert(t, "convert", false, 200)
	if !reflect.DeepEqual(done, would) {
		t.Fatal(done, would)
	}
	now := f.blocks(t)
	for topic, held := range map[string][]string{id(71): {id(72), id(74), id(75), id(76)}, id(77): {id(78)}} {
		if b := now[topic].(object); b["type"] != "topic" || b["parent"] != "root" || b["props"].(object)["code"] != before[topic].(object)["props"].(object)["code"] {
			t.Fatal(b)
		}
		for _, one := range held {
			if now[one].(object)["parent"] != topic {
				t.Fatal(one, now[one])
			}
		}
	}
	if now[id(79)].(object)["parent"] != "root" || now[id(81)].(object)["type"] != "heading" || !slices.Equal(f.order(t), order) || !reflect.DeepEqual(f.contentOf(t, id(1))["meta"], own) {
		t.Fatal(now)
	}
	for key, value := range now {
		was, is := maps.Clone(before[key].(object)), maps.Clone(value.(object))
		for _, field := range []string{"type", "parent", "props"} {
			delete(was, field)
			delete(is, field)
		}
		if !reflect.DeepEqual(was, is) {
			t.Fatal(key, was, is)
		}
	}
	// Again changes nothing.
	if again, _ := f.convert(t, "convert", false, 200); again.Changed || again.List != done.List {
		t.Fatal(again)
	}
	if back, _ := f.convert(t, "revert", false, 200); !back.Changed || back.Topics != 2 || back.List != done.List {
		t.Fatal(back, done)
	}
	if after := f.blocks(t); !reflect.DeepEqual(after, before) {
		t.Fatal(string(wire(t, after)), string(wire(t, before)))
	}
}

// What people do between the two is kept, and what cannot go back is said.
func TestTopicsGoBackAfterThePageChanged(t *testing.T) {
	f := markedPage(t)
	f.convert(t, "convert", false, 200)
	f.command(t, object{"op": "insert", "id": id(85), "type": "paragraph", "parent": id(77), "text": "New"})
	f.command(t, object{"op": "move", "id": id(78), "parent": id(71)})
	f.command(t, object{"op": "props", "id": id(77), "set": object{"owner": object{"id": id(5), "name": "Ada"}}, "unset": []any{}})
	order := f.order(t)
	back, _ := f.convert(t, "revert", false, 200)
	if !back.Changed || back.Owned != 1 || back.Stay != 0 || !slices.Equal(f.order(t), order) {
		t.Fatal(back, f.order(t), order)
	}
	for key, value := range f.blocks(t) {
		if b := value.(object); b["type"] == "topic" || b["parent"] == id(71) || b["parent"] == id(77) {
			t.Fatal(key, b)
		}
	}
}

func TestTopicsAreNotConvertedWhereThatCannotBeDone(t *testing.T) {
	f := markedPage(t)
	f.register(t, 2)
	ask := TopicAsk{Version: 1, Operation: "convert", Page: id(1)}
	f.request(t, "POST", browserTopicsPath, wire(t, ask), device(t, 2), 400)
	f.convert(t, "convert", false, 200)
	// An archived topic has no blocks here, so it stays.
	f.topic(t, "archive", false, 200)
	back, _ := f.convert(t, "revert", false, 200)
	if back.Topics != 1 || back.Stay != 1 || f.blocks(t)[id(71)].(object)["type"] != "topic" {
		t.Fatal(back)
	}
	ask.Page = id(71)
	code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, ask))
	must(t, err)
	if code == 200 || !strings.Contains(string(raw), "COLAB_TOPIC_UNKNOWN") {
		t.Fatal(code, string(raw))
	}
	must(t, f.owner.Create(t.Context(), id(99), f.local, object{"html": "plan", "meta": object{"title": "Plan"}}))
	ask.Page = id(99)
	code, raw, err = Post(t.Context(), f.root, TopicsPath, wire(t, ask))
	must(t, err)
	if code != 409 || !strings.Contains(string(raw), "COLAB_NOT_STRUCTURED") {
		t.Fatal(code, string(raw))
	}
}
