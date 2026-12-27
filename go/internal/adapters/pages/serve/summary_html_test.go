package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
)

// The shared needs-you vectors Rust's summary_pending also passes: the
// markup rule without a registry, and an explicit empty registry that
// replaces the markup's answers.
func TestHTMLPendingItemsFollowTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/needs-you-v1.json")
	must(t, err)
	var v struct {
		Cases []struct {
			Name          string
			Source        string
			DeviceWriters []string
			Threads       []struct {
				Writer, ID string
				Anchor     *page.Quote
				Resolved   bool
				Deleted    bool
				Status     page.Object
				Comments   []page.Comment
			}
			Asks []struct {
				Writer, Thread string
				MessageIDs     []string
				Replied        bool
			}
			Expected []pendingItem
		}
	}
	must(t, json.Unmarshal(raw, &v))
	if len(v.Cases) != 31 {
		t.Fatal(len(v.Cases))
	}
	for _, c := range v.Cases {
		var conv page.Conversations
		for _, th := range c.Threads {
			thread := page.Thread{Writer: th.Writer, Id: th.ID, Resolved: th.Resolved, Deleted: th.Deleted, Status: th.Status, Comments: th.Comments}
			if th.Anchor != nil {
				thread.Anchor = th.Anchor
			}
			conv.Threads = append(conv.Threads, thread)
		}
		for _, a := range c.Asks {
			ask := page.Ask{Writer: a.Writer, Thread: a.Thread, MessageIDs: a.MessageIDs}
			if a.Replied {
				ask.Reply = &page.Reply{}
			}
			conv.Asks = append(conv.Asks, ask)
		}
		writers := map[string]bool{}
		for _, w := range c.DeviceWriters {
			writers[w] = true
		}
		report, err := pagecheck.Check(c.Source)
		must(t, err)
		anchors, err := pagecheck.SummaryAnchors(c.Source, report, threadQuotes(conv.Threads))
		must(t, err)
		got := pendingItems(report, anchors, conv, writers, nil)
		if fmt.Sprint(got) != fmt.Sprint(c.Expected) {
			t.Errorf("%s: got %v, want %v", c.Name, got, c.Expected)
		}
		for _, item := range pendingItems(report, anchors, conv, writers, []any{}) {
			if item.Kind == "answer" {
				t.Errorf("%s: an explicit empty registry kept a markup answer", c.Name)
			}
		}
	}
}

// An HTML page's summary details name its pending reading for the
// dashboard's passage list, with the count the list row shows.
func TestHTMLSummaryDetailsNameThePendingReading(t *testing.T) {
	f := start(t)
	f.create(t)
	const reading = "10000000-0000-4000-8000-000000000501"
	source := `<h1>Source</h1><tmt-read data-id="` + reading + `" data-agent="reader" data-why="Read before deciding"><h2 data-title>First decision</h2><p>Content.</p></tmt-read>`
	body := wire(t, Management{Space: f.Space(), Page: id(2), Revision: "2", ID: id(34), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(2), Title: "Reading source", Source: source}))})
	if code, _, err := Post(t.Context(), f.root, ManagementPath, body); err != nil || code != 200 {
		t.Fatal(code, err)
	}
	var ready object
	for i := 0; ; i++ {
		got, err := f.summaryDetails(t.Context(), id(2), true)
		must(t, err)
		if ready = got.(object); ready["state"] == "ready" || i == 50 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	needs, _ := ready["needs"].([]object)
	if ready["state"] != "ready" || len(needs) != 1 || needs[0]["kind"] != "reading" || needs[0]["title"] != "First decision" || needs[0]["why"] != "Read before deciding" {
		t.Fatal(ready)
	}
	if row := ready["summary"].(object); row["needsYou"] != 1 || row["waiting"] != true {
		t.Fatal(row)
	}
	if readings := ready["readings"].([]object); len(readings) != 1 || readings[0]["state"] != "unread" {
		t.Fatal(readings)
	}
}
