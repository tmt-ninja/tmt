//go:build colabshare

package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A measurement, never to merge: the memory of a share service whose page is
// edited for hours, in a shorter time. One round is what comes in 30 seconds.
func TestMeasureMemoryOfALongEditedPage(t *testing.T) {
	out := os.Getenv("SHARE_MEMORY_OUT")
	rounds, _ := strconv.Atoi(os.Getenv("SHARE_MEMORY_ROUNDS"))
	if out == "" || rounds == 0 {
		t.Skip("a measurement")
	}
	const blocks, each, perRound = 600, 20, 90
	s := startShare(t, newShareFolder(t))
	first := strings.Repeat("word ", 40)
	var ops []any
	last := map[int]string{}
	for i := range blocks {
		ops = append(ops, object{"op": "insert", "id": id(1000 + i), "type": "paragraph", "text": first})
		last[i] = first
	}
	links := []givenAddress{}
	for k := range 4 {
		links = append(links, givenLink(50+k, true, "mcp", "A"+strconv.Itoa(k)))
	}
	if code, raw := s.post(sharedPageID, object{"title": "Hours", "blocks": blocksOf(t, ops...), "addresses": links}, nil); code != 204 {
		t.Fatal(code, string(raw))
	}
	profile := func(name string) {
		runtime.GC()
		runtime.GC()
		f, err := os.Create(filepath.Join(out, name))
		must(t, err)
		must(t, pprof.WriteHeapProfile(f))
		must(t, f.Close())
	}
	page, n, calls := id(sharedPageID), 0, 0
	for round := 1; round <= rounds; round++ {
		var took []time.Duration
		for range perRound {
			k := n % 3
			at := k*each + (n/3)%each
			n++
			word := fmt.Sprintf("w%d-%d ", k, n) + strings.Repeat("x", 190)
			started := time.Now()
			s.tool(mcpAddress(sharedPageID, 50+k), "edit_blocks", object{"ops": []any{object{"op": "text", "id": id(1000 + at), "replace": object{"find": last[at], "with": word}}}})
			took = append(took, time.Since(started))
			last[at] = word
			if calls++; n%18 == 0 {
				s.tool(mcpAddress(sharedPageID, 53), "read_page", object{})
				calls++
			}
		}
		s.writeBack(t.Context(), page)
		if round%10 != 0 && round != 1 {
			continue
		}
		slices.Sort(took)
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		metrics.Read(live)
		disk := map[string]int64{}
		_ = filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					disk[d.Name()] = info.Size() >> 10
				}
			}
			return nil
		})
		v, err := s.Server.owner.Read(t.Context(), page)
		must(t, err)
		usage, err := v.Usage(s.local.ID)
		must(t, err)
		stored, err := json.Marshal(usage)
		must(t, err)
		sizes, err := json.Marshal(disk)
		must(t, err)
		fmt.Printf("ROUND %d calls %d rssKiB %s live %d inuse %d idle-kept %d sys %d gc %d goroutines %d median %v DISK %s USAGE %s\n", round, calls, rss(), live[0].Value.Uint64()>>20,
			m.HeapInuse>>20, (m.HeapIdle-m.HeapReleased)>>20, m.Sys>>20, m.NumGC, runtime.NumGoroutine(), took[len(took)/2].Round(time.Millisecond), sizes, stored)
		if round == 20 {
			profile("first")
		}
	}
	profile("last")
	fmt.Println("AFTER GC rssKiB", rss())
	if rounds < 20 {
		return
	}
	time.Sleep(8 * time.Minute) // a page is tidied after five minutes without an edit
	fmt.Println("AFTER 8 MIN AT REST rssKiB", rss())
	profile("rest")
}

func rss() string {
	raw, _ := os.ReadFile("/proc/self/status")
	var got []string
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) > 1 && (f[0] == "VmHWM:" || f[0] == "RssAnon:" || f[0] == "RssFile:") {
			got = append(got, f[0]+f[1])
		}
	}
	return strings.Join(got, ",")
}
