//go:build colabshare

package serve

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A heading of a page becomes a topic through the serve, in one change, and back.
func TestTheServeMakesATopicOfAHeading(t *testing.T) {
	f := typedFixture(t)
	must(t, f.try(t, object{"op": "insert", "id": id(71), "type": "heading", "text": "Launch"}))
	must(t, f.try(t, object{"op": "insert", "id": id(72), "type": "todo", "text": "Ship it", "after": id(71)}))
	was := f.blocks(t)
	must(t, f.try(t, object{"op": "topic", "id": id(71)}))
	made := f.blocks(t)
	if made[id(71)].(object)["type"] != "topic" || made[id(72)].(object)["parent"] != id(71) || made[id(72)].(object)["pos"] != was[id(72)].(object)["pos"] {
		t.Fatal(made)
	}
	must(t, f.try(t, object{"op": "untopic", "id": id(71)}))
	back := f.blocks(t)
	if back[id(71)].(object)["type"] != "heading" || back[id(72)].(object)["parent"] != "root" || back[id(72)].(object)["pos"] != was[id(72)].(object)["pos"] {
		t.Fatal(back)
	}
}

// A copy of a topic is one batch: the topic, and then what is in it. It has a code of its own.
func TestTheServeMakesACopyOfATopic(t *testing.T) {
	f := typedFixture(t)
	must(t, f.try(t, object{"op": "insert", "id": id(71), "type": "heading", "text": "Launch"}))
	must(t, f.try(t, object{"op": "topic", "id": id(71)}))
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(t.Context(), f.root, exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{
			object{"op": "insert", "id": id(73), "type": "topic", "parent": "root", "after": id(71), "props": object{}, "text": "Launch"},
			object{"op": "insert", "id": id(74), "type": "card", "parent": id(73), "after": nil, "props": object{}},
			object{"op": "insert", "id": id(75), "type": "todo", "parent": id(74), "after": nil, "props": object{}, "text": "Ship it"},
		}}}}, nil
	})
	must(t, err)
	made := f.blocks(t)
	code := func(n int) any { return made[id(n)].(object)["props"].(object)["code"] }
	if made[id(73)].(object)["type"] != "topic" || made[id(74)].(object)["parent"] != id(73) || made[id(75)].(object)["parent"] != id(74) ||
		code(71) == nil || code(73) == nil || code(71) == code(73) {
		t.Fatal(made)
	}
}
