package serve

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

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
	row := blockActivity(v, nil, nil, needsYou)
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		return nil
	}
	addHTMLSections(row, parts, states, nil)
	raw, err := json.Marshal(row)
	if err != nil {
		return nil
	}
	return raw
}

// excerpt is one line of inert text: control characters and whitespace runs
// become single spaces, clipped to points code points.
func excerpt(text string, points int) string {
	spaced := []rune(strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)), " "))
	if len(spaced) > points {
		spaced = spaced[:points]
	}
	return strings.TrimRight(string(spaced), " ")
}

// htmlNeeds names each pending item for the reader, reviews first, then
// questions, then readings, in page order, at most 20, as Rust's
// summary_passages::needs does.
func htmlNeeds(report pagecheck.Report, pending []pendingItem, states []any) []object {
	rank := map[string]int{"review": 0, "question": 1, "reading": 2}
	var needs []object
	add := func(kind, id, title, agent, why string) {
		title = excerpt(title, 200)
		if title == "" {
			return
		}
		n := object{"kind": kind, "id": id, "title": title}
		if a := excerpt(agent, 64); a != "" {
			n["agent"] = a
		}
		if w := excerpt(why, 200); w != "" {
			n["why"] = w
		}
		needs = append(needs, n)
	}
	for _, item := range pending {
		switch item.Kind {
		case "review":
			if i := slices.IndexFunc(report.Reviews, func(r pagecheck.Review) bool { return r.ID == item.ID }); i >= 0 {
				add("review", item.ID, report.Reviews[i].Title, report.Reviews[i].Agent, "")
			}
		case "answer":
			i := slices.IndexFunc(states, func(q any) bool { m, _ := q.(object); return m["id"] == item.ID })
			if i < 0 {
				g := slices.IndexFunc(report.Groups, func(g pagecheck.Group) bool { return g.ID == item.ID })
				if g < 0 {
					continue
				}
				group := report.Groups[g]
				for _, id := range group.Questions {
					if q := slices.IndexFunc(report.Questions, func(q pagecheck.Question) bool { return q.ID == id }); q >= 0 {
						title := report.Questions[q].Title
						if group.Title != nil {
							title = *group.Title
						}
						add("question", item.ID, title, report.Questions[q].Agent, "")
						break
					}
				}
				continue
			}
			q, _ := states[i].(object)
			title, ok := q["title"].(string)
			if !ok {
				title = item.ID
				if k := slices.IndexFunc(report.Questions, func(x pagecheck.Question) bool { return x.ID == item.ID }); k >= 0 {
					title = report.Questions[k].Title
				}
			}
			agent, _ := q["agent"].(object)
			name, _ := agent["name"].(string)
			add("question", item.ID, title, name, "")
		case "reading":
			if i := slices.IndexFunc(report.Readings, func(r pagecheck.Reading) bool { return r.ID == item.ID }); i >= 0 {
				r := report.Readings[i]
				add("reading", item.ID, r.Title, r.Agent, r.Why)
			}
		}
	}
	slices.SortStableFunc(needs, func(a, b object) int { return rank[a["kind"].(string)] - rank[b["kind"].(string)] })
	if len(needs) > 20 {
		needs = needs[:20]
	}
	return needs
}

// htmlReadings describe each anchored reading and whether it waits, as
// Rust's summary_readings::descriptors does.
func htmlReadings(report pagecheck.Report, anchors map[string][]string, pending []pendingItem) []object {
	out := []object{}
	for _, r := range report.Readings {
		if _, ok := anchors[r.ID]; !ok || slices.ContainsFunc(pending, func(p pendingItem) bool { return p.ID == r.ID && p.Kind != "reading" }) {
			continue
		}
		state := "read"
		if slices.ContainsFunc(pending, func(p pendingItem) bool { return p.ID == r.ID && p.Kind == "reading" }) {
			state = "unread"
		}
		out = append(out, object{"id": r.ID, "title": r.Title, "agent": r.Agent, "why": r.Why, "state": state})
	}
	return out
}

// htmlDetails is an HTML page's summary-details projection: its row, the
// named passages that wait for the reader and its readings.
func htmlDetails(v *page.View, states []any) (object, []object, []object, bool) {
	source, _ := v.Content["html"].(string)
	report, err := pagecheck.Check(source)
	if err != nil {
		return nil, nil, nil, false
	}
	c := v.Conversations()
	anchors, err := pagecheck.SummaryAnchors(source, report, threadQuotes(c.Threads))
	if err != nil {
		return nil, nil, nil, false
	}
	pending := pendingItems(report, anchors, c, v.OwnerWriters(), states)
	needs := htmlNeeds(report, pending, states)
	if needs == nil {
		needs = []object{}
	}
	row := blockActivity(v, nil, nil, len(pending))
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		return nil, nil, nil, false
	}
	addHTMLSections(row, parts, states, nil)
	return row, needs, htmlReadings(report, anchors, pending), true
}

// A nested task counts toward every open heading. Keep the heading ordinal
// even when an earlier section has no work and is omitted from the summary.
func addHTMLSections(row object, parts []pagecheck.WorkPart, states []any, observed map[pullLink]*pullObservation) {
	type section struct {
		level, ordinal, done, total, questions int
		title                                  string
		facts                                  []*pullObservation
	}
	var sections []section
	var active []int
	open := map[string]bool{}
	for _, raw := range states {
		q, _ := raw.(object)
		if id, _ := q["id"].(string); id != "" && q["state"] == "open" {
			open[id] = true
		}
	}
	for _, part := range parts {
		if part.Heading > 0 {
			for len(active) > 0 && sections[active[len(active)-1]].level >= part.Heading {
				active = active[:len(active)-1]
			}
			title := part.Title
			if len(title) > 256 {
				n := 256
				for !utf8.RuneStart(title[n]) {
					n--
				}
				title = title[:n]
			}
			active = append(active, len(sections))
			sections = append(sections, section{level: part.Heading, ordinal: len(sections) + 1, title: title})
			continue
		}
		var links []pullLink
		if part.Href != "" || part.Text != "" {
			links, _ = pagePulls([]pagecheck.WorkPart{part}, nil)
		}
		for _, index := range active {
			s := &sections[index]
			if part.Task {
				s.total++
				if part.Checked {
					s.done++
				}
			}
			if open[part.Question] {
				s.questions++
			}
			for _, l := range links {
				s.facts = append(s.facts, observed[l])
			}
		}
	}
	var rows []object
	for _, s := range sections {
		if s.total == 0 && s.questions == 0 && len(s.facts) == 0 {
			continue
		}
		if len(rows) == 64 {
			row["sectionsOmitted"] = true
			break
		}
		state := workState(s.done, s.total, false, s.questions > 0, s.facts, nil)
		switch state {
		case "unknown":
			state = "unchecked"
		case "discussing":
			if s.done > 0 {
				state = "working"
			} else {
				state = "not-started"
			}
		}
		item := object{"id": "h" + strconv.Itoa(s.ordinal), "level": s.level, "title": s.title, "done": s.done, "total": s.total, "state": state}
		if s.questions > 0 {
			item["questions"] = s.questions
		}
		rows = append(rows, item)
	}
	if len(rows) > 0 {
		row["sections"] = rows
	}
}

// SectionProgress is the fold-only CLI projection. A PR needs a fresh
// observation before it can make a section complete.
func SectionProgress(v *page.View) map[string]int {
	if meta, _ := v.Content["meta"].(object); meta["pageType"] != nil {
		return nil
	}
	source, _ := v.Content["html"].(string)
	parts, err := pagecheck.WorkParts(source)
	if err != nil {
		return nil
	}
	row := object{}
	addHTMLSections(row, parts, nil, nil)
	sections, _ := row["sections"].([]object)
	if len(sections) == 0 {
		return nil
	}
	result := map[string]int{"total": len(sections), "done": 0, "inProgress": 0, "todo": 0, "unknown": 0}
	for _, s := range sections {
		switch s["state"] {
		case "done":
			result["done"]++
		case "not-started":
			result["todo"]++
		case "unchecked":
			result["unknown"]++
		default:
			result["inProgress"]++
		}
	}
	return result
}
