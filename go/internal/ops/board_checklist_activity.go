package ops

import (
	"slices"
	"sort"
	"strconv"
	"time"
)

// Public checklist events held by the selected-list owner, with no request
// or unread authority (board/conversation_checklist/activity.rs).

const (
	notesActivityPage  = 500
	notesActivityPages = 2
	notesHeldEvents    = 1000
)

// notesActivityRead keeps its results independent: a failed preview must
// not erase acquired events, or the reverse.
type notesActivityRead struct {
	observed bool
	user     *string
	pages    []ChecklistPage
	failure  *string
}

func readNotesActivity(core *Core, service *ChecklistService, after uint64) notesActivityRead {
	read := notesActivityRead{observed: true}
	if me, err := CurrentUser(core); err == nil && me != nil {
		read.user = &me.ID
	}
	if service == nil {
		failure := "Checklist activity unavailable"
		read.failure = &failure
		return read
	}
	read.pages, read.failure = notesActivityPagesOf(after, func(cursor uint64) (ChecklistPage, *string) {
		page, err := service.Events(cursor, notesActivityPage)
		if err != nil {
			return page, &err.Message
		}
		return page, nil
	})
	return read
}

func notesActivityPagesOf(after uint64, read func(uint64) (ChecklistPage, *string)) ([]ChecklistPage, *string) {
	var pages []ChecklistPage
	for range notesActivityPages {
		page, failure := read(after)
		if failure != nil {
			return nil, failure
		}
		if page.NextCursor < after || page.More && page.NextCursor == after {
			failure := "Checklist activity cursor did not advance"
			return nil, &failure
		}
		after = page.NextCursor
		pages = append(pages, page)
		if !page.More {
			break
		}
	}
	return pages, nil
}

// notesHeld is one list's acquired events.
type notesHeld struct {
	events   []ChecklistEvent
	cursor   uint64
	gap      string
	more     bool
	failed   bool
	observed bool
	user     *string
	snapshot *notesActivity
}

// notesActivity is the acquired facts and current labels, refreshed only
// on lane completion, never per frame.
type notesActivity struct {
	events []ChecklistEvent
	user   *string
	titles map[string]string
	names  map[string]string
	gap    string
	more   bool
	failed bool
}

func (h *notesHeld) adopt(read notesActivityRead) {
	if !read.observed {
		return
	}
	h.observed, h.user = true, read.user
	if read.failure != nil {
		h.failed = true
		return
	}
	h.failed = false
	for _, page := range read.pages {
		if page.Gap != "" {
			h.gap = page.Gap
		}
		h.more, h.cursor = page.More, page.NextCursor
		h.events = append(h.events, page.Events...)
	}
	sort.SliceStable(h.events, func(i, j int) bool { return h.events[i].ID < h.events[j].ID })
	h.events = slices.CompactFunc(h.events, func(a, b ChecklistEvent) bool { return a.ID == b.ID })
	if len(h.events) > notesHeldEvents {
		h.events = slices.Clone(h.events[len(h.events)-notesHeldEvents:])
		h.gap = "pruned"
	}
}

func (h *notesHeld) present(preview *ChecklistPreview) {
	if !h.observed {
		return
	}
	// Labels only for IDs in the held activity, so unrelated list or roster
	// edits do not change it.
	items, deleted, actors := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, event := range h.events {
		if event.ItemID != nil {
			items[*event.ItemID] = true
			// Events can confirm deletion while a failed preview still holds
			// the old item.
			if event.Action == "delete" {
				deleted[*event.ItemID] = true
			}
		}
		actors[event.ActorID] = true
	}
	snapshot := &notesActivity{events: slices.Clone(h.events), user: h.user, gap: h.gap, more: h.more, failed: h.failed,
		titles: map[string]string{}, names: map[string]string{}}
	if preview != nil {
		for _, view := range preview.Current.Items {
			if id := string(view.Item.ID); items[id] && !deleted[id] {
				snapshot.titles[id] = view.Item.Content.Title
			}
		}
		for _, member := range preview.Members {
			if actors[string(member.ID)] {
				snapshot.names[string(member.ID)] = member.Name
			}
		}
	}
	if h.snapshot == nil || !h.snapshot.equal(snapshot) {
		h.snapshot = snapshot
	}
}

func (s *notesActivity) equal(o *notesActivity) bool {
	return slices.Equal(s.events, o.events) && equalString(s.user, o.user) && s.gap == o.gap && s.more == o.more &&
		s.failed == o.failed && mapsEqual(s.titles, o.titles) && mapsEqual(s.names, o.names)
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, ok := b[key]; !ok || other != value {
			return false
		}
	}
	return true
}

// noteSource is a note's descriptive message provenance
// (board/conversation/note_source.rs); it never grants request authority.
type noteSource struct {
	// kind is "" (unavailable), "mixed", or the message kind: "final",
	// "message" or "turn output".
	kind      string
	author    string
	atMS      *uint64
	reference string
}

func (s noteSource) label() string {
	switch s.kind {
	case "":
		return "source unavailable"
	case "mixed":
		return "multiple messages / missing source"
	}
	at := "time unavailable"
	if s.atMS != nil {
		at = requestAge(nowMS(), *s.atMS) + " ago"
	}
	return s.author + " · " + s.kind + " · " + at
}

// body is stable text, without an age that would go stale on disk.
func (s noteSource) body() string {
	switch s.kind {
	case "":
		return "Source: unavailable"
	case "mixed":
		return "Source: multiple messages / missing source"
	}
	at := "time unavailable"
	if s.atMS != nil {
		if *s.atMS <= 1<<62 {
			at = time.UnixMilli(int64(*s.atMS)).UTC().Format("2006-01-02T15:04:05.999Z")
		} else {
			at = strconv.FormatUint(*s.atMS, 10) + " ms since Unix epoch"
		}
	}
	return "Source: " + singleLine(s.author) + " · " + s.kind + " · " + singleLine(s.reference) + " · " + at
}
