package ops

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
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

func (s noteSource) label(clock *frameClock) string {
	switch s.kind {
	case "":
		return "source unavailable"
	case "mixed":
		return "multiple messages / missing source"
	}
	at := "time unavailable"
	if s.atMS != nil {
		at = clock.age(nowMS(), *s.atMS) + " ago"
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

// notesActivityRow is one inert event caption in the conversation
// (board/conversation/activity.rs); identity, source and read receipts stay
// with the exchange owner.
type notesActivityRow struct {
	id   uint64
	atMS uint64
	text string
}

// notesPresentation is the selected conversation's checklist events as the
// transcript shows them.
type notesPresentation struct {
	key      checklistKey
	rows     []notesActivityRow
	captions []string
}

func (p *notesPresentation) equal(o *notesPresentation) bool {
	if p == nil || o == nil {
		return p == o
	}
	return p.key == o.key && slices.Equal(p.rows, o.rows) && slices.Equal(p.captions, o.captions)
}

func (p *notesPresentation) anchor(index int) string {
	return "checklist:" + p.key.room + ":" + p.key.member + ":" + strconv.FormatUint(p.rows[index].id, 10)
}

var notesVerbs = map[string]string{"add": "added", "edit": "edited", "assign": "assigned", "unassign": "unassigned", "complete": "marked done",
	"reopen": "reopened", "archive": "archived", "restore": "restored", "delete": "removed", "reorder": "reordered the checklist"}

// notesPresentationOf is member's checklist events, when it is the
// selected conversation and its list holds observed activity.
func (a *boardApp) notesPresentationOf(member string) *notesPresentation {
	key := a.conversationChecklistKey()
	if key == nil || key.member != member {
		return nil
	}
	facts := a.notes.activitySnapshot(*key)
	if facts == nil {
		return nil
	}
	now := nowMS()
	presentation := &notesPresentation{key: *key}
	label := func(text *string, fallback string) string {
		if text != nil {
			if line := singleLine(*text); strings.TrimSpace(line) != "" {
				return line
			}
		}
		return fallback
	}
	if facts.user != nil {
		for _, event := range facts.events {
			verb, ok := notesVerbs[event.Action]
			if event.ActorID == *facts.user || !ok {
				continue
			}
			var actor *string
			if agent, ok := a.references.agents[event.ActorID]; ok {
				actor = &agent.name
			} else if name, ok := facts.names[event.ActorID]; ok {
				actor = &name
			}
			var title *string
			if event.Action != "delete" && event.ItemID != nil {
				if held, ok := facts.titles[*event.ItemID]; ok {
					title = &held
				}
			}
			action := verb + " " + label(title, "an item")
			if event.Action == "reorder" {
				action = verb
			}
			presentation.rows = append(presentation.rows, notesActivityRow{event.ID, event.AtMS,
				"≡ " + label(actor, "an agent") + " · checklist · " + action + " · " + ageStamp(a.clock.age(now, event.AtMS))})
		}
	}
	switch facts.gap {
	case "legacy":
		presentation.captions = append(presentation.captions, "○ earlier checklist activity unknown")
	case "pruned":
		presentation.captions = append(presentation.captions, "○ older checklist activity not kept")
	}
	if facts.failed {
		presentation.captions = append(presentation.captions, "✕ checklist activity unavailable")
	}
	if facts.user == nil {
		presentation.captions = append(presentation.captions, "○ checklist activity unavailable · user identity unresolved")
	}
	if facts.more {
		presentation.captions = append(presentation.captions, "◌ more checklist activity pending")
	}
	return presentation
}

// activitySource is one place in the merged order: an exchange, a pane
// answer or a checklist event.
type activitySource struct {
	pane, checklist bool
	index           int
}

// mergeActivity keeps each stream's own order; head times only choose
// between streams (activity.rs merge).
func (s *convSession) mergeActivity(times []uint64, items []recentItem) []activitySource {
	base := mergeSources(times, items)
	var rows []notesActivityRow
	if s.context.activity != nil {
		rows = s.context.activity.rows
	}
	order := make([]activitySource, 0, len(base)+len(rows))
	index, event := 0, 0
	for index < len(base) || event < len(rows) {
		if index < len(base) {
			source := base[index]
			var at uint64
			if source.pane {
				at = items[source.index].endedMS
			} else {
				at = times[source.index]
			}
			if event == len(rows) || at <= rows[event].atMS {
				order = append(order, activitySource{pane: source.pane, index: source.index})
				index++
				continue
			}
		}
		order = append(order, activitySource{checklist: true, index: event})
		event++
	}
	return order
}

// noteSourceAt is the provenance of the transcript row under point, if it
// is in the conversation's painted responses.
func (a *boardApp) noteSourceAt(point tui.Position) (noteSource, bool) {
	area := a.conversation.responseArea
	if area == nil || !area.Contains(point) || a.conversation.active == nil {
		return noteSource{}, false
	}
	session := a.conversation.sessions[*a.conversation.active]
	if session == nil || session.rendered == nil {
		return noteSource{}, false
	}
	return session.rendered.sourceAt(a.scrolls[PaneReplies] + int(point.Y-area.Y)), true
}

// sourceAt is a displayed line's provenance.
func (r *renderedTranscript) sourceAt(line int) noteSource {
	if line < 0 || line >= len(r.mapped.sources) {
		return noteSource{}
	}
	if row := r.mapped.sources[line]; row < len(r.sources) {
		return r.sources[row]
	}
	return noteSource{}
}

// selectedSource is the one source every selected message row shares, else
// mixed.
func (r *renderedTranscript) selectedSource(first, last int) noteSource {
	var found *noteSource
	for line := first; line <= last; line++ {
		if line < len(r.mapped.sources) && r.mapped.sources[line] < len(r.copy.rows) && r.copy.rows[r.mapped.sources[line]].chrome {
			continue
		}
		source := r.sourceAt(line)
		switch {
		case found == nil:
			found = &source
		case !found.equal(source):
			return noteSource{kind: "mixed"}
		}
	}
	if found == nil {
		return noteSource{}
	}
	return *found
}

func (s noteSource) equal(o noteSource) bool {
	return s.kind == o.kind && s.author == o.author && equalU64(s.atMS, o.atMS) && s.reference == o.reference
}

func equalU64(a, b *uint64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// notesLinkTitle is a link's last path segment, its address unchanged.
func notesLinkTitle(url string) string {
	address := url
	if at := strings.IndexAny(url, "?#"); at >= 0 {
		address = url[:at]
	}
	address = strings.TrimRight(address, "/")
	title := address
	if at := strings.LastIndex(address, "/"); at >= 0 && at+1 < len(address) {
		title = address[at+1:]
	}
	return singleLine(title)
}
