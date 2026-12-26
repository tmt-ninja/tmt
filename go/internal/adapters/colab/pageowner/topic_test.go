package pageowner

import "testing"

// What was deleted is not on the page but in its trash. It goes into a topic and
// out of it with the blocks around it, and still belongs to whoever deleted it.
func TestDeletedBlocksGoWithTheirTopic(t *testing.T) {
	blocks := fourBlocks() // a heading, two texts, and the next heading
	for _, n := range []int{0, 3} {
		blocks[blockID(n)].(object)["type"] = "heading"
	}
	g := withGuest(t, blocks)
	do := func(from *Sub, op object) {
		t.Helper()
		must(t, g.change(from, blockOps(op)))
	}
	parent := func(n int) any {
		view, _ := g.page.View()
		b, _ := view.Blocks[blockID(n)].(object)
		return b["parent"]
	}
	topic, untopic := object{"op": "topic", "id": blockID(0)}, object{"op": "untopic", "id": blockID(0)}

	do(g.guest, object{"op": "delete", "id": blockID(2)})
	g.refused("a topic made", topic)
	do(g.owner, topic)
	if parent(1) != blockID(0) || parent(2) != nil || parent(3) != "root" {
		t.Fatal(parent(1), parent(2), parent(3))
	}
	do(g.guest, object{"op": "restore", "id": blockID(2)})
	if parent(2) != blockID(0) {
		t.Fatal("deleted before, back beside the topic:", parent(2))
	}

	do(g.owner, object{"op": "delete", "id": blockID(2)})
	g.refused("a topic undone", untopic)
	do(g.owner, untopic)
	g.page = reopen(t, g.store) // as it was stored
	sub, joined, err := g.page.Join(t.Context(), "laptop", "Laptop", ownerTab, false, 0, start)
	must(t, err)
	g.owner, g.numbers[sub] = sub, joined.Last
	if parent(1) != "root" {
		t.Fatal(parent(1))
	}
	// Undo names the last block that the topic held, a deleted one here.
	do(g.owner, object{"op": "topic", "id": blockID(0), "through": blockID(2)})
	do(g.owner, untopic)
	do(g.owner, object{"op": "restore", "id": blockID(2)})
	if parent(2) != "root" {
		t.Fatal("deleted in the topic, back in a heading:", parent(2))
	}
}
