package ops

import (
	"slices"
	"strings"
	"time"
)

// What a member without a terminal says is in its runner's member.stream
// (contracts/headless-agents-v1.md). Core's own record of a turn needs the
// provider's hooks, which may not run there. So the chat takes each answer
// that Core's record lacks from the stream, once.

const (
	saidReadEvery = time.Second
	// saidTurns is how many turns of a member the board keeps.
	saidTurns = 64
	// A record of Core is the same answer when it has the text and is from
	// the turn, or at most this much later.
	saidSameMS = 60 * 1000
)

type saidText struct {
	id, text string
	whole    bool
	plan     bool // a plan stands beside what is said, and is no answer
}

type saidTurn struct {
	id        string
	startedMS uint64
	endedMS   uint64 // 0 while it runs
	texts     []saidText
	// heard is what was said to the agent in this turn.
	heard []string
	tool  *workingTool
	work  string
	// reviews are the automatic reviews that did not let an action pass.
	reviews []timelineEntry
}

// text is every paragraph that is written to its end.
func (t *saidTurn) text() string {
	var parts []string
	for _, piece := range t.texts {
		text := piece.text
		if !piece.whole {
			text = text[:max(0, strings.LastIndex(text, "\n\n"))]
		}
		if text = strings.TrimSpace(text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (t *saidTurn) last() string {
	for index := len(t.texts) - 1; index >= 0; index-- {
		if t.texts[index].whole && !t.texts[index].plan {
			return strings.TrimSpace(t.texts[index].text)
		}
	}
	return ""
}

// plan is the plans of the turn. Core's record of its answer has none.
func (t *saidTurn) plan() string {
	var parts []string
	for _, piece := range t.texts {
		if piece.plan {
			parts = append(parts, piece.text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// memberSaid is what the board has read of one member's stream.
type memberSaid struct {
	run      string
	cursor   uint64
	turns    []*saidTurn
	revision uint64
	reviewer string // who reviews its approvals; empty when Core does not say
}

// saidReads are the streams that this board has read, in its memory.
type saidReads struct {
	members map[string]*memberSaid
	reading bool
	next    time.Time
}

func (m *memberSaid) open() *saidTurn {
	if len(m.turns) == 0 || m.turns[len(m.turns)-1].endedMS > 0 {
		return nil
	}
	return m.turns[len(m.turns)-1]
}

// take adds one answer of member.stream and says whether anything is new.
func (m *memberSaid) take(document any) bool {
	run, okRun := Str(Path(document, "run"))
	cursor, okCursor := U64(Path(document, "cursor"))
	events, okEvents := Arr(Path(document, "events"))
	if !okRun || !okCursor || !okEvents {
		return false
	}
	if run != m.run {
		if open := m.open(); open != nil {
			open.endedMS = open.startedMS // its runner is gone
		}
		m.run, m.cursor = run, 0
	}
	reviewer, _ := Str(Path(document, "approvalsReviewer"))
	fresh := m.reviewer != reviewer
	m.reviewer = reviewer
	for _, event := range events {
		at, ok := U64(Path(event, "cursor"))
		if !ok || at <= m.cursor {
			continue
		}
		m.cursor, fresh = at, true
		m.event(event)
	}
	m.cursor = max(m.cursor, cursor)
	m.turns = m.turns[max(0, len(m.turns)-saidTurns):]
	if fresh {
		m.revision++
	}
	return fresh
}

func (m *memberSaid) event(event any) {
	kind, _ := Str(Path(event, "kind"))
	id, _ := Str(Path(event, "id"))
	text, _ := Str(Path(event, "text"))
	at, _ := U64(Path(event, "atMs"))
	work, _ := Str(Path(event, "work", "kind"))
	plan, _ := Str(Path(event, "work", "output"))
	if plan = strings.TrimSpace(plan); kind == "work" && work == "plan" && plan != "" {
		kind = "plan"
	}
	turn := m.open()
	if kind == "turnStarted" || turn == nil && (kind == "text" || kind == "textPart" || kind == "message" || kind == "plan") {
		// The runner no longer keeps the start of a long turn.
		if turn != nil {
			turn.endedMS = max(at, 1)
		}
		turn = &saidTurn{id: m.run + "/" + itoa(int(m.cursor)), startedMS: at}
		m.turns = append(m.turns, turn)
	}
	if turn == nil {
		return
	}
	switch kind {
	case "turnEnded":
		turn.endedMS, turn.tool = max(at, 1), nil
	case "notice":
		state, _ := Str(Path(event, "state"))
		if strings.HasPrefix(id, "review/") && text != "" && (state == "denied" || state == "timedOut" || state == "aborted") {
			turn.reviews = append(turn.reviews, timelineEntry{kind: timelineReview, id: saidPrefix + turn.id + "/" + id, review: singleLine(text), atMS: &at})
		}
	case "message":
		turn.heard = append(turn.heard, text)
	case "plan":
		turn.texts = append(turn.texts, saidText{id: id, text: "**Plan**\n\n" + plan, whole: true, plan: true})
	case "text", "textPart":
		index := slices.IndexFunc(turn.texts, func(held saidText) bool { return held.id == id && !held.plan })
		if index < 0 {
			index = len(turn.texts)
			turn.texts = append(turn.texts, saidText{id: id})
		}
		if held := &turn.texts[index]; kind == "text" {
			held.text, held.whole = text, true
		} else if !held.whole {
			held.text += text
		}
	case "work":
		if state, _ := Str(Path(event, "state")); state == "running" {
			title, _ := Str(Path(event, "work", "title"))
			if turn.work != id || turn.tool == nil {
				turn.tool = &workingTool{startedAtMS: at}
			}
			turn.work, turn.tool.name, turn.tool.label = id, work, title
		} else if turn.work == id {
			turn.tool = nil
		}
	}
}

// saidJob reads on in the stream of the open chat, once a second.
func (a *boardApp) saidJob(now time.Time) (LaneJob, bool) {
	r := &a.said
	id, ok := a.conversationMemberID()
	if !ok || !a.chatOnly(id) || r.reading || now.Before(r.next) {
		return LaneJob{}, false
	}
	input, run, reviewer := Obj("identityId", id), "", ""
	if held := r.members[id]; held != nil && held.run != "" {
		run, reviewer = held.run, held.reviewer
		input.Set("after", Num(held.cursor))
	}
	r.reading = true
	return LaneJob{result: func(core *Core) BoardEvent {
		value, err := core.APIWithin("member.stream", input, 2*time.Second)
		// The first cursors of another runner are below the last one here.
		if now, _ := Str(Path(value, "run")); err == nil && run != "" && now != run {
			input.Remove("after")
			value, err = core.APIWithin("member.stream", input, 2*time.Second)
		}
		events, _ := Arr(Path(value, "events"))
		// Who reviews can come before anything has happened.
		now, _ := Str(Path(value, "approvalsReviewer"))
		return BoardEvent{unchanged: err != nil || len(events) == 0 && now == reviewer, apply: func(a *boardApp) {
			r := &a.said
			r.reading, r.next = false, time.Now().Add(saidReadEvery)
			if err != nil {
				return // the member's state line says that nothing answers
			}
			a.showSaid(id, value)
		}}
	}}, true
}

// showSaid brings one answer of member.stream to the member's chats.
func (a *boardApp) showSaid(id string, value any) {
	r := &a.said
	if r.members == nil {
		r.members = map[string]*memberSaid{}
	}
	said := r.members[id]
	if said == nil {
		said = &memberSaid{}
		r.members[id] = said
	}
	if !said.take(value) {
		return
	}
	for key, session := range a.conversation.sessions {
		if key.agent == id {
			session.said, session.stale = said, true
		}
	}
	a.saidWorking(id, said)
}

// saidWorking is the running turn as the stream has it, for a member whose
// transcript Core cannot read.
func (a *boardApp) saidWorking(id string, said *memberSaid) {
	w := &a.working
	if held := w.views[id]; held != nil && held.available && !held.said {
		return
	}
	if w.views == nil {
		w.views = map[string]*workingView{}
	}
	view := &workingView{available: true, said: true}
	if turn := said.open(); turn != nil {
		view.draft, view.tool = turn.text(), turn.tool
	}
	w.views[id] = view
	a.showWorking(id, view, false)
}

// timeline is Core's record of the chat, with the answers from the member's
// stream that it lacks. nil when Core has not given it.
func (s *convSession) timeline() *timelinePage {
	if s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil {
		return nil
	}
	page := s.paneOutput.page.timeline
	if s.said == nil || len(s.said.turns) == 0 {
		return page
	}
	if s.joined.page == nil || s.joined.of != page || s.joined.said != s.said || s.joined.revision != s.said.revision {
		s.joined.page, s.joined.of, s.joined.said, s.joined.revision = s.withSaid(page), page, s.said, s.said.revision
	}
	return s.joined.page
}

// joinedTimeline is the last page of timeline, and what it was made of.
type joinedTimeline struct {
	page, of *timelinePage
	said     *memberSaid
	revision uint64
}

func (s *convSession) withSaid(core *timelinePage) *timelinePage {
	page := *core
	page.entries = slices.Clone(core.entries)
	page.responses = make(map[string]recentItem, len(core.responses))
	for id, item := range core.responses {
		page.responses[id] = item
	}
	used := map[string]bool{}
	from := 0
	for _, turn := range s.said.turns {
		text, last := turn.text(), turn.last()
		if turn.endedMS == 0 {
			for _, review := range turn.reviews {
				page.entries = slices.Insert(page.entries, s.placeAt(&page, *review.atMS, from), review)
			}
			continue
		}
		if text == "" && len(turn.reviews) == 0 {
			continue
		}
		if at := page.recorded(turn, last, used); text != "" && at >= 0 {
			if plan := turn.plan(); plan != "" {
				item := page.responses[page.entries[at].responseID]
				item.planned = len(plan) + 2
				item.text, item.originalBytes = plan+"\n\n"+item.text, item.originalBytes+uint64(item.planned)
				page.responses[page.entries[at].responseID] = item
			}
			page.entries = slices.Insert(page.entries, at, turn.reviews...)
			from = max(from, at+len(turn.reviews)+1)
			continue
		}
		asked, at := s.placeOf(&page, turn, from)
		page.entries = slices.Insert(page.entries, at, turn.reviews...)
		at += len(turn.reviews)
		if text == "" {
			from = at
			continue
		}
		batch := "said " + turn.id
		for _, index := range asked {
			if held := page.entries[index].batch; held != nil {
				batch = *held
			}
		}
		for _, index := range asked {
			if page.entries[index].batch == nil {
				page.entries[index].batch = &batch
			}
		}
		id, ended := saidPrefix+turn.id, turn.endedMS
		page.responses[id] = recentItem{responseID: &id, text: text, endedMS: turn.endedMS, originalBytes: uint64(len(text))}
		page.entries = slices.Insert(page.entries, at, timelineEntry{id: id, batch: &batch, kind: timelineFinal, responseID: id, available: true, atMS: &ended})
		from = at + 1
	}
	return &page
}

// saidPrefix begins the ID of an answer that only the stream has: Core knows
// nothing of it, so it cannot be kept there.
const saidPrefix = "said:"

// recorded is where Core's record already has the answer of this turn, or -1.
func (p *timelinePage) recorded(turn *saidTurn, last string, used map[string]bool) int {
	return slices.IndexFunc(p.entries, func(entry timelineEntry) bool {
		item, ok := p.responses[entry.responseID]
		if entry.kind != timelineFinal || !ok || used[entry.responseID] || strings.HasPrefix(entry.responseID, saidPrefix) ||
			item.endedMS < turn.startedMS || item.endedMS > turn.endedMS+saidSameMS {
			return false
		}
		text := strings.TrimSpace(item.text)
		used[entry.responseID] = text == last || item.truncated && strings.HasPrefix(last, text)
		return used[entry.responseID]
	})
}

// placeAt is below everything that was there at a time, from an index on.
func (s *convSession) placeAt(page *timelinePage, at uint64, from int) int {
	place := from
	for index := from; index < len(page.entries); index++ {
		entry := page.entries[index]
		var when *uint64
		switch item, ok := page.responses[entry.responseID]; {
		case entry.kind == timelineInputKind && !entry.waits():
			when = s.inputTime(entry.input)
		case entry.kind == timelineFinal && ok:
			when = &item.endedMS
		case entry.kind != timelineInputKind:
			when = entry.atMS
		}
		if when != nil && *when <= at {
			place = index + 1
		}
	}
	return place
}

// placeOf is the messages that this turn answers, from an index on, and the
// place of its answer below them. The stream names what the agent was told;
// without that, the time decides.
func (s *convSession) placeOf(page *timelinePage, turn *saidTurn, from int) (asked []int, at int) {
	at = from
	heard := slices.Clone(turn.heard)
	names := func(body *timelineBody) bool {
		if body == nil || strings.TrimSpace(body.text) == "" {
			return false
		}
		for index, text := range heard {
			// Each text stands for one message: the next may say the same.
			if before, after, found := strings.Cut(text, strings.TrimSpace(body.text)); found {
				heard[index] = before + "\x00" + after
				return true
			}
		}
		return false
	}
	var byTime []int
	timed := from
	for index := from; index < len(page.entries); index++ {
		entry := page.entries[index]
		if entry.kind != timelineInputKind {
			if item, ok := page.responses[entry.responseID]; entry.kind == timelineFinal && ok && item.endedMS <= turn.startedMS {
				timed, byTime = index+1, nil
			}
			continue
		}
		if sent := s.inputTime(entry.input); entry.waits() || sent != nil && *sent > turn.endedMS {
			continue
		}
		timed, byTime = index+1, append(byTime, index)
		if names(entry.input.body) {
			asked, at = append(asked, index), index+1
		}
	}
	if len(asked) > 0 {
		return asked, at
	}
	return byTime, timed
}
