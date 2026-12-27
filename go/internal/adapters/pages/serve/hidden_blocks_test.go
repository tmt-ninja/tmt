package serve

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
)

// A deleted card hides what is under it (#8106): a to-do there is no work
// left, and a question there waits for nobody.
func TestBlocksUnderADeletedCardCountNowhere(t *testing.T) {
	text := func(s string) object { return object{"s": s, "marks": []any{}} }
	f := start(t)
	view := func(n int, card object) *page.View {
		t.Helper()
		must(t, f.owner.CreateIn(t.Context(), id(n), f.local, object{"html": "", "meta": object{"title": "Board", "pageType": "blocks"}, "blocks": object{
			id(1): card,
			id(2): object{"type": "todo", "parent": id(1), "pos": "a1", "props": object{"checked": true}, "text": text("done")},
			id(3): object{"type": "todo", "parent": "root", "pos": "a2", "props": object{}, "text": text("open")},
			id(4): object{"type": "question", "parent": id(1), "pos": "a3", "props": object{}, "text": text("which")},
		}}, ""))
		v, err := f.owner.Read(t.Context(), id(n))
		must(t, err)
		return v
	}
	for i, c := range []struct {
		card        object
		done, total int
		questions   bool
	}{
		{object{"type": "card", "parent": "root", "pos": "a1", "props": object{}}, 1, 2, true},
		{object{"type": "card", "parent": "root", "pos": "a1", "props": object{}, "deleted": json.Number("5")}, 0, 1, false},
	} {
		v := view(50+i, c.card)
		if done, total := workCounts(nil, v.Content["blocks"].(object)); done != c.done || total != c.total {
			t.Error("work counts", done, total)
		}
		summary := blockActivity(v, v.TodoIDs(), nil, 0)
		if count := summary["todoCount"].(object); count["done"] != c.done || count["total"] != c.total || len(summary["todos"].([]object)) != c.total {
			t.Error("summary", summary)
		}
		if hasQuestions(v) != c.questions {
			t.Error("questions", !c.questions)
		}
	}
}
