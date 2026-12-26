package ops

import (
	"reflect"
	"slices"
)

// Cursor-chain acquisition of pane output (recent_responses/paging.rs). No
// transcript or retention policy lives here.

// conversationKey is the viewer and the agent a conversation belongs to.
type conversationKey struct {
	viewer *string
	agent  string
}

func (k conversationKey) equal(other conversationKey) bool {
	return k.agent == other.agent && sameOptional(k.viewer, other.viewer)
}

// answerRead is one admitted pane-output read; the held page is shared.
type answerRead struct {
	key     conversationKey
	before  *recentCursor
	held    *recentPage
	rebuild bool
	// messages asks for the messages that wait, too; far reads back to the
	// oldest held one of them.
	messages, far bool
	// newest: only the change watch asks, for the newest page alone.
	newest bool
}

func cursorsEqual(a, b *recentCursor) bool {
	return reflect.DeepEqual(a, b)
}

func (r answerRead) equal(other answerRead) bool {
	return r.key.equal(other.key) && cursorsEqual(r.before, other.before) && r.rebuild == other.rebuild && r.held == other.held
}

type apiCall func(operation string, input *Object) any

// read acquires the page: the committed timeline when Core offers it, else
// recent responses.
func (r answerRead) read(call apiCall) paneObservation {
	unavailable := paneObservation{kind: observationUnavailable}
	if !canonicalIdentity(r.key.agent) {
		return unavailable
	}
	capabilities := call("capabilities", Obj())
	if capabilities == nil {
		return unavailable
	}
	operations, _ := Arr(Path(capabilities, "operations"))
	offers := func(name string) bool {
		return slices.ContainsFunc(operations, func(op any) bool { return op == name })
	}
	var page *recentPage
	switch {
	case offers("responses.timeline"):
		page = r.acquireTimeline(call)
	case offers("responses.recent"):
		page = r.acquire(call)
	}
	if page == nil {
		return unavailable
	}
	return paneObservation{kind: observationObserved, page: page}
}

func recentPageWith(identity string, before *uint64, call apiCall) *recentPage {
	input := Obj("identityId", identity, "limit", Num(recentMaxItems))
	if before != nil {
		input.Set("before", Num(*before))
	}
	value := call("responses.recent", input)
	if value == nil {
		return nil
	}
	page := parseRecent(identity, value)
	if page == nil || before != nil && page.nextBefore != nil && *page.nextBefore >= *before || page.nextBefore != nil && page.empty() {
		return nil
	}
	return page
}

func (r answerRead) acquire(call apiCall) *recentPage {
	var before *uint64
	if r.before != nil {
		if r.before.timeline != nil {
			return nil
		}
		before = r.before.recent
	}
	first := recentPageWith(r.key.agent, before, call)
	if first == nil {
		return nil
	}
	if r.before != nil {
		if r.held == nil || !cursorsEqual(r.before, r.held.cursor()) {
			return nil
		}
		first.items = append(first.items, r.held.items...)
		return first
	}
	pages := []*recentPage{first}
	held := r.held
	align := !r.rebuild && held != nil && !held.empty()
	for {
		page := pages[len(pages)-1]
		if align {
			if len(held.items) == 0 {
				return nil
			}
			anchor := held.items[len(held.items)-1]
			var matches []int
			for index, item := range page.items {
				if reflect.DeepEqual(item, anchor) {
					matches = append(matches, index)
				}
			}
			if len(matches) == 1 {
				position := matches[0]
				// Align once, rather than deleting repeated text throughout history.
				if len(pages) == 1 && position+1 == len(page.items) && reflect.DeepEqual(held.capture, pages[0].capture) &&
					reflect.DeepEqual(held.coverage, pages[0].coverage) && (pages[0].nextBefore != nil || held.nextBefore == nil) {
					return held
				}
				result := *held
				result.items = append(slices.Clone(held.items), page.items[position+1:]...)
				for index := len(pages) - 2; index >= 0; index-- {
					result.items = append(result.items, pages[index].items...)
				}
				result.capture, result.coverage = pages[0].capture, pages[0].coverage
				if pages[0].nextBefore == nil {
					result.nextBefore = nil
				}
				if reflect.DeepEqual(&result, held) {
					return held
				}
				return &result
			}
			if len(matches) > 1 {
				// Indistinguishable turns require a rebuild, not a later splice.
				align = false
			}
		}
		// A missing or ambiguous anchor, or a refresh, rebuilds the held window.
		covered := held == nil
		if !covered {
			total := 0
			for _, page := range pages {
				total += len(page.items)
			}
			covered = total >= len(held.items) || len(page.items) > 0 && len(held.items) > 0 && page.items[0].endedMS <= held.items[0].endedMS
		}
		if covered || page.nextBefore == nil {
			return joinRecent(pages)
		}
		if len(pages) == 20 {
			return nil
		}
		older := recentPageWith(r.key.agent, page.nextBefore, call)
		if older == nil {
			return nil
		}
		pages = append(pages, older)
	}
}

func joinRecent(pages []*recentPage) *recentPage {
	joined := &recentPage{capture: pages[0].capture, coverage: pages[len(pages)-1].coverage, nextBefore: pages[len(pages)-1].nextBefore}
	for index := len(pages) - 1; index >= 0; index-- {
		joined.items = append(joined.items, pages[index].items...)
	}
	return joined
}

func (r answerRead) acquireTimeline(call apiCall) *recentPage {
	var before *string
	if r.before != nil {
		if r.before.recent != nil {
			return nil
		}
		before = r.before.timeline
	}
	var held *timelinePage
	if r.held != nil {
		held = r.held.timeline
	}
	// An older Core refuses the question for messages that wait. Its answer
	// without them stands until the chat is opened again; a Core that once
	// told them has only failed this time.
	messages := r.messages && (held == nil || held.messages)
	read := func(before *string) *timelinePage {
		input := Obj("identityId", r.key.agent, "limit", Num(recentMaxItems))
		if before != nil {
			input.Set("before", *before)
		}
		var value any
		if messages {
			asked := input.Clone()
			asked.Set("includeWaiting", true)
			if value = call("responses.timeline", asked); value == nil && held == nil && before == nil {
				messages = false
			}
		}
		if !messages {
			value = call("responses.timeline", input)
		}
		if value == nil {
			return nil
		}
		page := parseTimeline(r.key.agent, value)
		if page != nil {
			page.messages = messages
		}
		if page == nil || before != nil && page.nextBefore != nil && *page.nextBefore == *before || len(page.entries) == 0 && page.nextBefore != nil {
			return nil
		}
		return page
	}
	page := read(before)
	if page == nil {
		return nil
	}
	if before != nil {
		if r.held == nil || r.held.timeline == nil || !cursorsEqual(r.before, r.held.cursor()) {
			return nil
		}
		joined := joinTimeline(page, cloneTimeline(r.held.timeline))
		if joined == nil {
			return nil
		}
		return timelineObservation(joined)
	}
	cursors := map[string]bool{}
	for turn := range 20 {
		if !r.rebuild && held != nil && len(held.entries) > 0 {
			last := held.entries[len(held.entries)-1].id
			if slices.ContainsFunc(page.entries, func(entry timelineEntry) bool { return entry.id == last }) {
				// Entry IDs align the two. From the first one that both hold,
				// the page is what Core has now: a message that was on its way
				// to the agent comes in before entries that are held already.
				from := 0
				for _, entry := range page.entries {
					if from = slices.IndexFunc(held.entries, func(old timelineEntry) bool { return old.id == entry.id }); from >= 0 {
						break
					}
				}
				if r.far && from > 0 && turn < 19 && page.nextBefore != nil && slices.ContainsFunc(held.entries[:from], timelineEntry.canGoOn) {
					// What waited further up can have gone on since.
					if page = older(read, page, cursors); page == nil {
						return nil
					}
					continue
				}
				result := cloneTimeline(held)
				result.entries = append(result.entries[:from:from], page.entries...)
				if from == 0 {
					result.nextBefore = page.nextBefore
				}
				for id, item := range page.responses {
					result.responses[id] = item
				}
				result.coverage, result.capture = page.coverage, page.capture
				if page.nextBefore == nil {
					result.nextBefore = nil
				}
				observed := timelineObservation(result)
				if reflect.DeepEqual(observed, r.held) {
					return r.held
				}
				return observed
			}
		}
		if held == nil || len(page.entries) >= len(held.entries) || page.nextBefore == nil {
			return timelineObservation(page)
		}
		if page = older(read, page, cursors); page == nil {
			return nil
		}
	}
	return nil
}

// older puts the page before this one in front of it.
func older(read func(*string) *timelinePage, page *timelinePage, cursors map[string]bool) *timelinePage {
	cursor := *page.nextBefore
	if cursors[cursor] {
		return nil
	}
	cursors[cursor] = true
	before := read(&cursor)
	if before == nil {
		return nil
	}
	return joinTimeline(before, page)
}

func (e timelineEntry) waits() bool { return e.kind == timelineInputKind && e.input.waits }

// canGoOn: it waits and was not withdrawn, so its state can still change.
func (e timelineEntry) canGoOn() bool {
	state := messageState(e.input.message)
	return e.waits() && (state == nil || state.state != feedbackNotSent)
}

func cloneTimeline(page *timelinePage) *timelinePage {
	clone := *page
	clone.entries = slices.Clone(page.entries)
	clone.responses = make(map[string]recentItem, len(page.responses))
	for id, item := range page.responses {
		clone.responses[id] = item
	}
	return &clone
}

func timelineObservation(timeline *timelinePage) *recentPage {
	return &recentPage{coverage: timeline.coverage, capture: timeline.capture, timeline: timeline}
}

func joinTimeline(older, newer *timelinePage) *timelinePage {
	ids := map[string]bool{}
	for _, entry := range older.entries {
		ids[entry.id] = true
	}
	for _, entry := range newer.entries {
		if ids[entry.id] {
			return nil
		}
	}
	older.entries = append(older.entries, newer.entries...)
	for id, item := range newer.responses {
		older.responses[id] = item
	}
	// Coverage is identity-wide, not page-relative: keep the newer observation.
	older.coverage, older.capture = newer.coverage, newer.capture
	return older
}
