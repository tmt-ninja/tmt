package serve

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	pageowner "github.com/tmt-ninja/tmt/go/internal/proof"
)

// BenchmarkTrash compares the page with its deleted blocks on it, and with them
// in the trash. Each step ends when the disk has it.
func BenchmarkTrash(b *testing.B) {
	root := growthFixtures(b, "deleted")[32]
	s := openBench(b, root)
	blocks := s.view(b).Content["blocks"].(object)
	usage, err := s.view(b).Usage(s.local.ID)
	must(b, err)
	live, gone := object{}, object{}
	for k, v := range blocks {
		if v.(object)["deleted"] == nil {
			live[k] = v
		} else {
			gone[k] = v
		}
	}
	b.Logf("%d blocks on the page, %d deleted, %d KB stored today", len(live), len(gone), usage.StateBytes/1000)
	for _, trash := range []bool{false, true} {
		b.Run(fmt.Sprintf("trash=%v", trash), func(b *testing.B) {
			path := filepath.Join(b.TempDir(), "p.db")
			store, err := pageowner.OpenSafe(b.Context(), path, [32]byte{1})
			must(b, err)
			defer store.Close()
			now := time.Now().UnixMilli()
			if trash {
				must(b, store.Create(b.Context(), "p", live, "d"))
				must(b, store.Fill(b.Context(), "p", gone, now))
			} else {
				must(b, store.Create(b.Context(), "p", blocks, "d"))
			}
			open := func() (*pageowner.Page, *pageowner.Sub) {
				p, err := pageowner.Open(b.Context(), store, "p")
				must(b, err)
				if trash {
					p.UseTrash()
				}
				sub, _, err := p.Join(b.Context(), "d", fmt.Sprint(time.Now().UnixNano()), true, 0)
				must(b, err)
				return p, sub
			}
			l, t, _, err := store.Sizes(b.Context(), "p")
			must(b, err)
			b.Logf("page rows %d KB, trash %d KB", l/1000, t/1000)
			b.Run("load", func(b *testing.B) {
				for b.Loop() {
					_, err := pageowner.Open(b.Context(), store, "p")
					must(b, err)
				}
			})
			b.Run("send", func(b *testing.B) { // the page as it goes to a tab
				p, _ := open()
				n := 0
				for b.Loop() {
					view, _ := p.View()
					n = len(wire(b, view))
				}
				b.ReportMetric(float64(n)/1000, "KB")
			})
			var block string
			for _, k := range sortedKeys(live) {
				if live[k].(object)["type"] == "paragraph" {
					block = k
					break
				}
			}
			p, sub := open()
			seq := uint64(0)
			step := func(b *testing.B, ops ...pageowner.Op) {
				seq++
				_, rev := p.View()
				_, err := p.Change(b.Context(), sub, pageowner.Change{Seq: seq, Base: rev, Ops: ops}, now)
				must(b, err)
				<-sub.Out
			}
			timed := func(b *testing.B, do func(n int)) {
				var took []float64
				for n := 0; b.Loop(); n++ {
					at := time.Now()
					do(n)
					took = append(took, time.Since(at).Seconds()*1000)
				}
				slices.Sort(took)
				b.ReportMetric(took[len(took)/2], "median-ms")
				b.ReportMetric(took[len(took)*95/100], "p95-ms")
			}
			b.Run("type", func(b *testing.B) {
				timed(b, func(int) { step(b, pageowner.Op{ID: block, Text: pageowner.Delta{{Keep: 1}, {Insert: "x"}}}) })
			})
			b.Run("rewrite", func(b *testing.B) {
				timed(b, func(n int) {
					view, _ := p.View()
					old := len([]rune(view[block].(object)["text"].(object)["s"].(string)))
					step(b, pageowner.Op{ID: block, Text: pageowner.Delta{{Delete: old}, {Insert: strings.Repeat(string(rune('a'+n%26)), 400)}}})
				})
			})
			b.Run("delete-and-restore", func(b *testing.B) {
				timed(b, func(int) {
					step(b, pageowner.Op{ID: block, Block: object{"op": "delete", "id": block}})
					step(b, pageowner.Op{ID: block, Block: object{"op": "restore", "id": block}})
				})
			})
			if trash {
				at := time.Now()
				n, err := store.Purge(b.Context(), now+1)
				must(b, err)
				b.Logf("purge of %d rows: %.1f ms", n, time.Since(at).Seconds()*1000)
			}
		})
	}
}

// TestVersionSizes says what replaced text costs when every one of 1,860
// rewrites of 400 B keeps the block as it was.
func TestVersionSizes(t *testing.T) {
	if os.Getenv("TMT_COLAB_BENCH_FIXTURES") == "" {
		t.Skip("measures only")
	}
	store, err := pageowner.OpenStore(t.Context(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	blocks := object{}
	r := rand.New(rand.NewSource(1))
	for i := range 60 {
		blocks[id(10000+i)] = object{"type": "paragraph", "parent": "root", "pos": fmt.Sprintf("%02da", i), "props": object{}, "text": object{"s": strings.Repeat("a", 400), "marks": []any{}}}
	}
	if err = store.Create(t.Context(), "p", maps.Clone(blocks), "d"); err != nil {
		t.Fatal(err)
	}
	p, err := pageowner.Open(t.Context(), store, "p")
	if err != nil {
		t.Fatal(err)
	}
	p.UseTrash()
	sub, _, err := p.Join(t.Context(), "d", "w", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	for n := range 1860 {
		if _, err = p.Change(t.Context(), sub, pageowner.Change{Seq: uint64(n + 1), Base: uint64(n + 1), Ops: []pageowner.Op{{ID: id(10000 + r.Intn(60)), Text: pageowner.Delta{{Delete: 400}, {Insert: strings.Repeat(string(rune('a'+n%26)), 400)}}}}}, 0); err != nil {
			t.Fatal(err)
		}
		<-sub.Out
	}
	live, _, versions, err := store.Sizes(t.Context(), "p")
	t.Logf("page rows %d KB, 1860 versions %d KB, %v", live/1000, versions/1000, err)
}
