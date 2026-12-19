package serve

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// BenchmarkPageGrowth runs the operations of BenchmarkPagePath on one page
// whose visible content stays the same size while its history grows to 4, 16
// and 32 times that content. An operation whose cost rises along the curve
// pays for the past. The tmt-colab skill's references/performance.md has the
// commands.
func BenchmarkPageGrowth(b *testing.B) {
	for _, kind := range []string{"private", "shared", "deleted"} {
		b.Run(kind, func(b *testing.B) {
			fixtures := growthFixtures(b, kind)
			for _, point := range growthCurve {
				b.Run(fmt.Sprintf("%02dx", point.times), func(b *testing.B) {
					for _, op := range benchOperations {
						b.Run(op.name, func(b *testing.B) { op.run(b, openBench(b, fixtures[point.times])) })
					}
				})
			}
		})
	}
}

// Each edit writes 400 B beside the normal page's 24 KB of text.
var growthCurve = []struct{ times, edits int }{{1, 0}, {4, 180}, {16, 900}, {32, 1860}}

// growthFixtures makes one page and keeps a copy of its space at every point of
// the curve. A private page drops replaced text when its tail is combined and a
// shared one keeps it. In "deleted" every second edit adds a paragraph of 800 B
// and deletes the one before, which stays restorable for seven days.
func growthFixtures(b *testing.B, kind string) map[int]string {
	b.Helper()
	parent := os.Getenv("TMT_COLAB_BENCH_FIXTURES")
	if parent == "" {
		parent = b.TempDir()
	}
	roots := map[int]string{}
	missing := false
	for _, point := range growthCurve {
		roots[point.times] = filepath.Join(parent, fmt.Sprintf("growth-%s-%d", kind, point.times))
		if _, err := os.Stat(roots[point.times]); err != nil {
			missing = true
		}
	}
	if !missing {
		return roots
	}
	work, err := os.MkdirTemp("/tmp", "cb-")
	must(b, err)
	defer os.RemoveAll(work)
	buildBench(b, work, func(b *testing.B, s *benchServe) {
		s.manage(b, "page.create", object{"pageId": id(1), "title": "Growth", "pageType": "blocks", "source": ""})
		if kind == "shared" {
			s.manage(b, "page.share", object{"pageId": id(1), "mode": "link"})
		}
		s.fill(b, benchPages[0])
		random := rand.New(rand.NewSource(2))
		prose := func(size int) string {
			var text strings.Builder
			for text.Len() < size {
				fmt.Fprintf(&text, "%x ", random.Int63n(1<<(8+random.Intn(28))))
			}
			return text.String()
		}
		done := 0
		for _, point := range growthCurve {
			for ; done < point.edits; done++ {
				switch {
				case kind != "deleted":
					s.grow(b, done, func(blocks object) []any {
						block := id(10000 + random.Intn(benchPages[0].blocks))
						old := blocks[block].(object)["text"].(object)["s"]
						return []any{object{"op": "text", "id": block, "base": old, "set": prose(400)}}
					})
				case done%2 == 0:
					s.grow(b, done, func(object) (ops []any) {
						if done > 0 {
							ops = append(ops, object{"op": "delete", "id": id(500000 + done - 2)})
						}
						return append(ops, object{"op": "insert", "type": "paragraph", "id": id(500000 + done), "text": prose(800)})
					})
				}
			}
			copyRoot(b, work, roots[point.times])
		}
	})
	return roots
}

// grow commits one edit and combines the tail when the serve would.
func (s *benchServe) grow(b *testing.B, n int, ops func(blocks object) []any) {
	b.Helper()
	v, err := s.owner.Read(b.Context(), id(1))
	must(b, err)
	edit, err := structuredEdit(frame{Type: "blocks", Ops: wire(b, ops(v.Content["blocks"].(object)))})
	must(b, err)
	attribute(edit.Structured, s.local.ID)
	edit.Receipt = &colabschema.BlockReceipt{}
	pub, err := s.owner.PrepareContent(b.Context(), v, s.local, id(600000+n), edit)
	must(b, err)
	_, _, err = s.owner.Commit(b.Context(), pub)
	must(b, err)
	s.combineLocal(b.Context(), id(1))()
}
