package serve

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// BenchmarkPageStore measures the page store (#8101) on the pages of the two
// benchmarks above, whose "read" and "edit" are today's way. A save ends when
// the disk has it.
func BenchmarkPageStore(b *testing.B) {
	pages := map[string]func(*testing.B) string{"normal": func(b *testing.B) string { return benchFixture(b, benchPages[0]) }, "heavy": func(b *testing.B) string { return benchFixture(b, benchPages[1]) }}
	for _, kind := range []string{"private", "shared", "deleted"} {
		pages[kind+"-32x"] = func(b *testing.B) string { return growthFixtures(b, kind)[32] }
	}
	for _, name := range slices.Sorted(maps.Keys(pages)) {
		b.Run(name, func(b *testing.B) { benchPageStore(b, openBench(b, pages[name](b))) })
	}
}

func benchPageStore(b *testing.B, s *benchServe) {
	content := s.view(b).Content
	root := filepath.Join(b.TempDir(), "data")
	key, err := pagestore.FindKeyFile(root, "space", func(string) string { return "" }, "/nonexistent")
	must(b, err)
	store, err := pagestore.Open(b.Context(), root, "space", key)
	must(b, err)
	fresh := func() *pageowner.Set { return pageowner.NewSet(store, s.owner, nil, func(err error) { b.Fatal(err) }) }
	at := time.Now()
	// As a serve that starts: its owner reads the page, which the set then follows.
	// The serve closes the store when it stops, after it has written the page back.
	follow := func() *pageowner.Page {
		s.owner.Pages = &page.Pages{Set: fresh(), Writer: s.local}
		_, err := s.owner.Read(b.Context(), id(1))
		must(b, err)
		p, err := s.owner.Pages.Open(b.Context(), id(1), at)
		must(b, err)
		return p
	}
	p := follow()
	view, _ := p.View()
	info, err := os.Stat(filepath.Join(root, "colab", "pages.db"))
	must(b, err)
	b.Logf("%d blocks on the page, %d deleted, %d KB sent to a tab, %d KB file", len(view.Blocks), len(content["blocks"].(object))-len(view.Blocks), len(wire(b, view))/1000, info.Size()/1000)
	timed := func(name string, do func(n int)) {
		b.Run(name, func(b *testing.B) {
			var took []float64
			for n := 0; b.Loop(); n++ {
				start := time.Now()
				do(n)
				took = append(took, time.Since(start).Seconds()*1000)
			}
			slices.Sort(took)
			b.ReportMetric(took[len(took)/2], "median-ms")
			b.ReportMetric(took[len(took)*95/100], "p95-ms")
		})
		if b.Failed() {
			b.FailNow() // the next part would only fail for this one's change
		}
	}
	timed("load", func(int) {
		_, err := fresh().Open(b.Context(), id(1), at)
		must(b, err)
	})
	p = follow() // the last to load it is its owner
	must(b, p.Admit(b.Context(), "laptop"))
	sub, _, err := p.Join(b.Context(), "laptop", "", "tab", true, 0, uint64(at.UnixMilli()))
	must(b, err)
	var block string
	for _, k := range slices.Sorted(maps.Keys(view.Blocks)) {
		if view.Blocks[k].(object)["type"] == "paragraph" {
			block = k
			break
		}
	}
	number := uint64(0)
	change := func(op colabschema.PageOp) {
		number++
		_, revision := p.View()
		_, err := p.Change(b.Context(), sub, colabschema.PageChange{Number: number, Base: revision, Ops: []colabschema.PageOp{op}},
			object{"writerId": id(2), "timeMs": json.Number(fmt.Sprint(at.UnixMilli()))})
		must(b, err)
		<-sub.Out
	}
	edit := func(op object) {
		change(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}})
	}
	timed("type", func(int) {
		change(colabschema.PageOp{ID: block, Text: colabschema.Delta{{Keep: 1}, {Insert: "x"}}})
	})
	timed("rewrite", func(n int) { // an agent's edit, which keeps the earlier text
		now, _ := p.View()
		edit(object{"op": "text", "id": block, "base": now.Blocks[block].(object)["text"].(object)["s"], "set": strings.Repeat(string(rune('a'+n%26)), 400)})
	})
	timed("delete-and-restore", func(int) {
		edit(object{"op": "delete", "id": block})
		edit(object{"op": "restore", "id": block})
	})
}
