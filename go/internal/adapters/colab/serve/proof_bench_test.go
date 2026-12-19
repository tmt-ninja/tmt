package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	pageowner "github.com/tmt-ninja/tmt/go/internal/proof"
)

// BenchmarkProof compares today's path with the page-owner proof (#8101) on
// the same pages, end to end through a Unix socket and a WebSocket.
func BenchmarkProof(b *testing.B) {
	for _, kind := range []string{"private", "shared", "deleted"} {
		for times, root := range growthFixtures(b, kind) {
			edits := map[int]int{1: 0, 4: 180, 16: 900, 32: 1860}[times]
			b.Run(fmt.Sprintf("%s/%02dx", kind, times), func(b *testing.B) { compare(b, root, edits) })
		}
	}
	for _, spec := range benchPages {
		b.Run(spec.name+"/00x", func(b *testing.B) { compare(b, benchFixture(b, spec), 1000) })
	}
}

func compare(b *testing.B, root string, edits int) {
	s := openBench(b, root)
	blocks := s.view(b).Content["blocks"].(object)
	var block string
	for _, id := range sortedKeys(blocks) {
		if v := blocks[id].(object); v["type"] == "paragraph" && v["deleted"] == nil {
			block = id
			break
		}
	}
	current := func() string { return blocks[block].(object)["text"].(object)["s"].(string) }
	b.Run("text-today", func(b *testing.B) {
		c := s.dial(b, 4)
		defer c.CloseNow()
		text, n := current(), 0
		var took []float64
		defer func() {
			slices.Sort(took)
			b.ReportMetric(took[len(took)*95/100], "p95-ms")
		}()
		for b.Loop() {
			n++
			sent := time.Now()
			next := text[:1] + "x" + text[1:]
			s.send(b, c, "blocks", object{"operationId": id(90000 + b.N*1000 + n), "ops": []any{object{"op": "text", "id": block, "base": text, "set": next, "overlap": "both"}}})
			if got := receive(b, c, "blocksresult"); got["state"] != "committed" {
				b.Fatal(got)
			}
			text = next
			took = append(took, time.Since(sent).Seconds()*1000)
		}
	})
	b.Run("yjs-owner", func(b *testing.B) {
		live, err := s.owner.Decoder.ProofLive(block)
		must(b, err)
		for b.Loop() {
			b.StopTimer()
			live.Type()
			b.StartTimer()
			if _, err := live.Arrive(); err != nil {
				b.Fatal(err)
			}
		}
	})

	dir, err := os.MkdirTemp("/tmp", "pb-")
	must(b, err)
	b.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "p.db")
	store, err := pageowner.OpenSafe(b.Context(), path, [32]byte{1})
	must(b, err)
	must(b, store.Create(b.Context(), "p", blocks, "past", "tab"))
	page, err := pageowner.Open(b.Context(), store, "p")
	must(b, err)
	past, _, err := page.Join(b.Context(), "past", "past", true, 0)
	must(b, err)
	for n := range min(edits, 1000) { // the past it keeps: paragraphs of 400 B written again
		_, rev := page.View()
		view, _ := page.View()
		old := len([]rune(view[block].(object)["text"].(object)["s"].(string)))
		_, err := page.Change(b.Context(), past, pageowner.Change{Seq: uint64(n + 1), Base: rev, Ops: []pageowner.Op{{ID: block, Text: pageowner.Delta{{Delete: old}, {Insert: strings.Repeat(string(rune('a'+n%26)), 400)}}}}}, 0)
		must(b, err)
		<-past.Out
	}
	held, log, err := store.Size(b.Context(), "p")
	must(b, err)
	usage, err := s.view(b).Usage(s.local.ID)
	must(b, err)
	b.Run("size", func(b *testing.B) {
		for b.Loop() {
		}
		b.ReportMetric(float64(usage.StateBytes)/1000, "today-KB")
		b.ReportMetric(float64(held)/1000, "owner-KB")
		b.ReportMetric(float64(log)/1000, "kept-changes-KB")
	})
	b.Run("restart-owner", func(b *testing.B) {
		for b.Loop() {
			_, err := pageowner.Open(b.Context(), store, "p")
			must(b, err)
		}
	})
	page, err = pageowner.Open(b.Context(), store, "p")
	must(b, err)
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	must(b, err)
	server := &http.Server{Handler: pageowner.Handler(page)}
	go server.Serve(l)
	b.Cleanup(func() { server.Close(); store.Close() })
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	read := func(b *testing.B, c *websocket.Conn) (f pageowner.Frame) {
		_, raw, err := c.Read(b.Context())
		must(b, err)
		must(b, json.Unmarshal(raw, &f))
		if f.Error != "" {
			b.Fatal(f.Error)
		}
		return f
	}
	dial := func(b *testing.B) (*websocket.Conn, pageowner.Frame) {
		c, _, err := websocket.Dial(b.Context(), fmt.Sprintf("ws://page/?device=tab&fresh=true&writer=w%d", time.Now().UnixNano()), &websocket.DialOptions{HTTPClient: client})
		must(b, err)
		c.SetReadLimit(64 << 20)
		return c, read(b, c)
	}
	b.Run("open-owner", func(b *testing.B) {
		for b.Loop() {
			c, f := dial(b)
			if len(f.Joined.Page) != len(blocks) {
				b.Fatal(len(f.Joined.Page))
			}
			c.CloseNow()
		}
	})
	change := func(b *testing.B, op func(n int) pageowner.Op) {
		c, f := dial(b)
		defer c.CloseNow()
		seq, rev, n := uint64(0), f.Joined.Rev, 0
		var took []float64
		defer func() {
			slices.Sort(took)
			b.ReportMetric(took[len(took)*95/100], "p95-ms")
		}()
		for b.Loop() {
			n++
			seq++
			sent := time.Now()
			must(b, c.Write(b.Context(), websocket.MessageText, wire(b, pageowner.Frame{Change: &pageowner.Change{Seq: seq, Base: rev, Ops: []pageowner.Op{op(n)}}})))
			got := read(b, c)
			if got.Applied == nil || got.Applied.Seq != seq {
				b.Fatal(got)
			}
			rev = got.Applied.Rev
			took = append(took, time.Since(sent).Seconds()*1000)
		}
	}
	b.Run("text-owner", func(b *testing.B) {
		change(b, func(int) pageowner.Op {
			return pageowner.Op{ID: block, Text: pageowner.Delta{{Keep: 1}, {Insert: "x"}}}
		})
	})
	b.Run("insert-owner", func(b *testing.B) {
		change(b, func(n int) pageowner.Op {
			name := id(8000000 + b.N*10000 + n)
			return pageowner.Op{ID: name, Block: object{"op": "insert", "type": "paragraph", "id": name, "text": "One more line."}}
		})
	})
}

func sortedKeys(m object) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
