package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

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
