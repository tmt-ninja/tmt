//go:build colabshare

package serve

import (
	"testing"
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
