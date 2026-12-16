package serve

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
)

// The HTML page summary's pending items, ported from Rust's
// page_check::anchors and summary_pending: a reading, an answer group or a
// review section waits for the reader until its canonical thread, found by
// its quote in the page text, says it was done.

type pendingItem struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// threadQuotes are the live threads' HTML quote anchors.
func threadQuotes(threads []page.Thread) []pagecheck.ThreadQuote {
	var out []pagecheck.ThreadQuote
	for _, t := range threads {
		if q, ok := t.Anchor.(*page.Quote); ok && q != nil && !t.Deleted {
			out = append(out, pagecheck.ThreadQuote{Key: t.Writer + ":" + t.Id, Exact: q.Exact, Prefix: q.Prefix, Suffix: q.Suffix})
		}
	}
	return out
}

func deviceComments(comments []page.Comment, writers map[string]bool) []page.Comment {
	var out []page.Comment
	for _, c := range comments {
		if !c.Deleted && writers[c.Writer] {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b page.Comment) int {
		x, _ := strconv.ParseUint(a.Sequence, 10, 64)
		y, _ := strconv.ParseUint(b.Sequence, 10, 64)
		return cmp.Or(cmp.Compare(x, y), strings.Compare(a.Writer, b.Writer), strings.Compare(a.Id, b.Id))
	})
	return out
}

func closedThread(t *page.Thread) bool {
	return t.Resolved && t.Status != nil && t.Status["resolved"] == true && t.Status["actor"] == "person"
}

func sectionAction(title, body string) string {
	for _, a := range [][2]string{{"confirmed", "Confirmed"}, {"changes", "Needs change to"}, {"answered", "Answered"}} {
		if rest, ok := strings.CutPrefix(body, a[1]+" “"+title+"”"); ok && (rest == "" || rest[0] == ':' || rest[0] == '\n') {
			return a[0]
		}
	}
	return ""
}

func readingComment(id, title, body string) bool {
	rest, ok := strings.CutPrefix(body, "Read “"+title+"”\nReading: "+id+"\nPage: ")
	if !ok {
		return false
	}
	lines := strings.Split(rest, "\n")
	return len(lines) == 1 || len(lines) == 2 && strings.HasPrefix(lines[1], "@") && len(lines[1]) > 1 && !strings.Contains(lines[1], "\r")
}

func associatedThreads(c page.Conversations, anchors map[string][]string, id string) []*page.Thread {
	keys := anchors[id]
	var out []*page.Thread
	for i := range c.Threads {
		t := &c.Threads[i]
		if !t.Deleted && slices.Contains(keys, t.Writer+":"+t.Id) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b *page.Thread) int {
		return cmp.Or(strings.Compare(a.Writer, b.Writer), strings.Compare(a.Id, b.Id))
	})
	return out
}

// canonicalThread is the browser's choice: a thread with a recorded device
// action wins; otherwise the first by writer and thread ID.
func canonicalThread(threads []*page.Thread, writers map[string]bool, matches func(string) bool) *page.Thread {
	for _, t := range threads {
		for _, c := range deviceComments(t.Comments, writers) {
			if matches(c.Body) {
				return t
			}
		}
	}
	if len(threads) > 0 {
		return threads[0]
	}
	return nil
}

// pendingItems lists what waits for the reader: readings, then answers,
// then reviews. With a registry (states non-nil) its open questions own
// the answer count; otherwise the markup groups do.
func pendingItems(report pagecheck.Report, anchors map[string][]string, c page.Conversations, writers map[string]bool, states []any) []pendingItem {
	var items []pendingItem
	seen := map[[2]any]bool{}
	add := func(kind, id string) {
		key := [2]any{states != nil && kind == "answer", id}
		if !seen[key] {
			seen[key] = true
			items = append(items, pendingItem{kind, id})
		}
	}
	for _, r := range report.Readings {
		if _, ok := anchors[r.ID]; !ok {
			continue
		}
		var thread *page.Thread
		for _, t := range associatedThreads(c, anchors, r.ID) {
			if slices.ContainsFunc(deviceComments(t.Comments, writers), func(m page.Comment) bool { return readingComment(r.ID, r.Title, m.Body) }) {
				thread = t
				break
			}
		}
		if thread == nil || !closedThread(thread) {
			add("reading", r.ID)
		}
	}
	if states != nil {
		for _, item := range states {
			q, _ := item.(object)
			if id, ok := q["id"].(string); ok && q["state"] == "open" {
				add("answer", id)
			}
		}
	} else {
		for _, g := range report.Groups {
			if !slices.ContainsFunc(g.Questions, func(id string) bool { _, ok := anchors[id]; return !ok }) {
				for _, id := range g.Questions {
					i := slices.IndexFunc(report.Questions, func(q pagecheck.Question) bool { return q.ID == id })
					unanswered := i < 0
					if !unanswered {
						prefix := "Answer to “" + report.Questions[i].Title + "”: "
						starts := func(body string) bool { return strings.HasPrefix(body, prefix) }
						t := canonicalThread(associatedThreads(c, anchors, id), writers, starts)
						unanswered = t == nil || !slices.ContainsFunc(deviceComments(t.Comments, writers), func(m page.Comment) bool { return starts(m.Body) })
					}
					if unanswered {
						add("answer", g.ID)
					}
				}
			}
		}
	}
	for _, r := range report.Reviews {
		if _, ok := anchors[r.ID]; !ok {
			continue
		}
		acts := func(body string) bool { return sectionAction(r.Title, body) != "" }
		t := canonicalThread(associatedThreads(c, anchors, r.ID), writers, acts)
		waiting := true
		if t != nil && closedThread(t) {
			waiting = false
		} else if t != nil {
			device := deviceComments(t.Comments, writers)
			var latest *page.Comment
			for i := len(device) - 1; i >= 0; i-- {
				if acts(device[i].Body) {
					latest = &device[i]
					break
				}
			}
			if latest != nil && sectionAction(r.Title, latest.Body) == "changes" {
				waiting = slices.ContainsFunc(c.Asks, func(a page.Ask) bool {
					return a.Reply != nil && slices.Contains(a.MessageIDs, latest.Id) && (a.Thread == t.Id || len(a.MessageIDs) > 1 && a.Writer == latest.Writer)
				})
			}
		}
		if waiting {
			add("review", r.ID)
		}
	}
	return items
}

// htmlSummary is an HTML page's list row: pending readings, answers and
// reviews, with the open registered questions counted from verified
// states. A projection over budget has no row rather than a false zero.
func htmlSummary(v *page.View, states []any) json.RawMessage {
	source, _ := v.Content["html"].(string)
	report, err := pagecheck.Check(source)
	if err != nil {
		return nil
	}
	c := v.Conversations()
	anchors, err := pagecheck.SummaryAnchors(source, report, threadQuotes(c.Threads))
	if err != nil {
		return nil
	}
	writers := v.OwnerWriters()
	needsYou := len(pendingItems(report, anchors, c, writers, states))
	raw, err := json.Marshal(blockActivity(v, nil, nil, needsYou))
	if err != nil {
		return nil
	}
	return raw
}
