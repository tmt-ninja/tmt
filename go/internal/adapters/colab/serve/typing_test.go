package serve

import (
	"fmt"
	"testing"
)

// A browser sends an edit every few hundred milliseconds while a person types.
// However long they go on, their edits are combined as they come and never
// fill the page's limit of recent changes.
func TestTypingForLongNeverFillsThePage(t *testing.T) {
	f := start(t)
	must(t, f.owner.CreateIn(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Board", "pageType": "blocks"}, "blocks": object{}}, ""))
	f.register(t, 4)
	c := f.dial(t, 4)
	most := 0
	for n := 1; n <= 60; n++ {
		op := object{"op": "insert", "id": id(70), "type": "paragraph", "text": "1"}
		if n > 1 {
			op = object{"op": "text", "id": id(70), "base": fmt.Sprint(n - 1), "set": fmt.Sprint(n), "overlap": "both"}
		}
		f.send(t, c, "blocks", object{"operationId": id(1000 + n), "ops": []any{op}})
		if out := receive(t, c, "blocksresult"); out["state"] != "committed" {
			t.Fatalf("edit %d: %v", n, out)
		}
		usage, err := f.read(t, id(1)).Usage(f.local.ID)
		must(t, err)
		most = max(most, usage.Updates)
	}
	if most > 50 {
		t.Errorf("%d recent changes were kept: 200 of them fill the page", most)
	}
	text := f.read(t, id(1)).Content["blocks"].(object)[id(70)].(object)["text"].(object)["s"]
	if text != "60" {
		t.Fatalf("the block shows %v", text)
	}
}
