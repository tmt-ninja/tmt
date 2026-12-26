package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The chat moves only for something new to read (#9071): what a turn shows
// while it runs belongs to whoever asked, a draft stays until its answer is
// here, and rows that leave the end of the chat never pull the text down.

const (
	// draftHoldMS is how long a draft waits for its answer after the turn.
	draftHoldMS = 10_000
	// draftGoneMS is the same once Core has let the text go: another turn
	// began or this one was interrupted. An answer is committed before that,
	// so this is the time of two reads.
	draftGoneMS = 3_000
)

// askedTurns says for whom the agent works, for a viewer who left out what
// agents ask it.
type askedTurns struct {
	// batches is, for each input batch, whether the viewer wrote a part of it.
	batches map[string]bool
	// answered are those with an answer; joined are those that follow one of
	// the viewer's without an answer in between.
	answered, joined map[string]bool
	// last is that of the newest input; open is whether it has no answer yet,
	// and batch is its batch.
	last, open bool
	batch      *string
}

func (s *convSession) askedTurns(page *timelinePage) *askedTurns {
	viewer := s.context.viewer
	if !s.onlyUs || viewer == nil || len(page.entries) == 0 && len(s.outgoing)+len(s.sent) > 0 {
		return nil // without a committed message, the turn may be the viewer's
	}
	turns := &askedTurns{batches: map[string]bool{}, answered: map[string]bool{}, joined: map[string]bool{}, last: true}
	mine := false // the viewer asked, and nothing was answered since
	own := func(entry timelineEntry) bool {
		return !entry.input.sender.other(viewer)
	}
	newest := -1
	for index, entry := range page.entries {
		if entry.batch != nil && entry.kind == timelineFinal {
			turns.answered[*entry.batch] = true
		}
		if entry.kind == timelineFinal || entry.kind == timelineFailure {
			mine = false
		}
		if entry.kind != timelineInputKind || entry.waits() {
			continue
		}
		newest, mine = index, mine || own(entry)
		if entry.batch != nil {
			turns.joined[*entry.batch] = turns.joined[*entry.batch] || mine
			turns.batches[*entry.batch] = turns.batches[*entry.batch] || own(entry)
		}
	}
	if open := page.openTurn(); open >= 0 {
		newest, turns.open = open, true
	}
	if newest >= 0 {
		turns.batch, turns.last = page.entries[newest].batch, own(page.entries[newest])
		if turns.batch != nil {
			turns.last = turns.batches[*turns.batch]
		}
	}
	return turns
}

// openTurn is the last message of the turn that has no answer yet, or -1. A
// turn can take a message that others follow; Core then says that the agent
// works on it.
func (p *timelinePage) openTurn() int {
	open := -1
	for index, entry := range p.entries {
		switch {
		case entry.kind == timelineInputKind && !entry.waits():
			open = index
		case entry.kind == timelineFinal || entry.kind == timelineFailure:
			open = -1
		}
	}
	for index := len(p.entries) - 1; index >= 0; index-- {
		if entry := p.entries[index]; entry.kind == timelineInputKind && isWorking(entry.input.message) {
			return index
		}
	}
	return open
}

// leavesOutNote is betweenAgents for a note, which also waits for the
// message that it belongs to. A note is left out when only others asked for
// its turn by then: one that was written before the viewer's own message
// joined does not come back with it. When the page does not say who asked,
// it shows while the turn runs, like any other (passed).
func (s *convSession) leavesOutNote(turns *askedTurns, note workingItem) bool {
	if note.batch != nil && s.awaited[*note.batch] > 0 {
		return true
	}
	if turns == nil || s.leftOut[note.id] {
		return turns != nil
	}
	if note.batch == nil {
		return turns.open && !turns.last && (turns.batch == nil || !turns.joined[*turns.batch])
	}
	own, known := turns.asked(note)
	if known && !own {
		if s.leftOut == nil {
			s.leftOut = map[string]bool{}
		}
		s.leftOut[note.id] = true
	}
	return known && !own
}

// asked says whether the viewer wrote a part of the turn of this note, and
// whether the page tells. A message that joins a turn has its own batch, so
// the ones before it count too: those that Core names, or else those that
// have no answer between them.
func (t *askedTurns) asked(note workingItem) (own, known bool) {
	own, known = t.batches[*note.batch]
	if own {
		return true, true
	}
	if note.turn != nil {
		for _, batch := range note.turn {
			own = own || t.batches[batch] && !t.answered[batch]
		}
		return own, known || own
	}
	return own || t.joined[*note.batch], known
}

// turnState is what the end of the chat may say about the agent's turn.
type turnState uint8

const (
	turnRuns   turnState = iota
	turnEnding           // idle, and the answer may still come
	turnOver
)

// turnOf is the state of an agent's turn, and when it changes by itself.
func (a *boardApp) turnOf(id string) (turnState, uint64) {
	snapshot := a.snapshot()
	if snapshot == nil || snapshot.Roster.Members[id] == nil || snapshot.Roster.Members[id].Activity.Phase != PhaseIdle {
		return turnRuns, 0
	}
	if since := snapshot.Roster.Members[id].Activity.SinceMS; since != nil && nowMS() < *since+draftHoldMS {
		return turnEnding, *since + draftHoldMS
	}
	return turnOver, 0
}

// observeTurn takes the state of the turn for the next paint. The roster can
// be older than the notes, so a note that comes while the agent looks idle
// may be the first one of a new turn.
func (s *convSession) observeTurn(turn turnState) {
	if s.working == nil || !s.working.available {
		s.turn = turn
		return
	}
	s.stale = s.stale || s.turn != turn && len(s.working.items) > 0
	ends := turn != turnRuns && s.turn == turnRuns
	if ends || turn != turnRuns && !s.notesSeen {
		if s.endedNotes == nil {
			s.endedNotes = map[string]bool{}
		}
		for _, note := range s.working.items {
			s.endedNotes[note.id] = true
		}
	}
	s.turn, s.notesSeen = turn, true
}

// passed: this note is of an older turn and nothing says of which, so it has
// no place in the chat, and the end of the chat is only for the turn that
// runs. A note that was shown when the turn ended waits for its answer.
func (s *convSession) passed(p *convPaint, index int) bool {
	items := s.working.items
	note := items[index]
	if note.batch != nil && p.batches[*note.batch] {
		return false // it stands with its message
	}
	if s.endedNotes[note.id] {
		return s.turn != turnEnding || s.rendered == nil || !slices.Contains(s.rendered.liveNotes, note.id)
	}
	return s.turn != turnRuns || slices.ContainsFunc(items[index+1:], func(next workingItem) bool {
		return next.batch != nil && !sameOptional(next.batch, note.batch) && (note.batch == nil || p.batches[*next.batch])
	})
}

// readTurns notes the batches of the page, and the one that has no answer.
func (p *convPaint) readTurns(page *timelinePage) {
	p.batches = map[string]bool{}
	for _, entry := range page.entries {
		if entry.batch != nil {
			p.batches[*entry.batch] = true
		}
	}
	if p.open = page.openTurn(); p.open >= 0 {
		p.openBatch = page.entries[p.open].batch
	}
}

// endedWithout: another turn began or ended after these inputs, which have
// no answer. Their notes stay with them. After an interrupt, Core can file a
// message under the turn before its own.
func endedWithout(page *timelinePage, inputs committedBlock) bool {
	batch, later := page.entries[inputs.start].batch, false
	if batch == nil {
		return false
	}
	for _, entry := range page.entries[inputs.end:] {
		if sameOptional(entry.batch, batch) {
			return false
		}
		later = later || entry.kind != timelineReply && !entry.waits()
	}
	return later
}

// leavesOutInput: another agent's message, for a viewer who left those out.
func (s *convSession) leavesOutInput(entry timelineEntry) bool {
	return s.onlyUs && entry.kind == timelineInputKind && entry.input.sender.other(s.context.viewer)
}

// leavesOutDraft is leavesOutNote for the text being written, which belongs
// to the open turn.
func (t *askedTurns) leavesOutDraft() bool { return t != nil && !(t.open && t.last) }

// draftOf is the text to show for a turn that reports next. The turn ends a
// moment before its answer is here; until then the last text stays, unless
// it became a note. A turn that was interrupted has no answer.
func (s *convSession) draftOf(view *workingView, next string, now uint64) string {
	if next != "" && next == s.answeredDraft {
		return ""
	}
	became := func(item workingItem) bool { return strings.HasPrefix(item.text, s.draft) }
	if s.draft == "" || !view.available || next != "" && strings.HasPrefix(next, s.draft) || slices.ContainsFunc(view.items, became) {
		s.draftUntilMS, s.answeredDraft = 0, ""
		return next
	}
	if s.draftUntilMS == 0 {
		s.draftUntilMS = now + draftHoldMS
	}
	if !strings.HasPrefix(view.draft, s.draft) {
		s.draftUntilMS = min(s.draftUntilMS, now+draftGoneMS)
	}
	if now >= s.draftUntilMS {
		s.draftUntilMS = 0
		return next
	}
	return s.draft
}

// readAgain asks for the stream again, once for each working.read, while
// something here waits for what it brings. A read that is applied never asks
// for the next one: that would have no pause.
func (s *convSession) readAgain() {
	waits := s.draftUntilMS > 0
	for _, reads := range s.awaited {
		waits = waits || reads > 0
	}
	if waits {
		s.paneFresh = false
	}
}

// awaitInputs reads the stream again when a note comes before the message
// that it belongs to, and keeps the note until that read is here.
func (s *convSession) awaitInputs() {
	if s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil {
		return
	}
	entries := s.paneOutput.page.timeline.entries
	for _, note := range s.working.items {
		if note.batch == nil {
			continue
		}
		_, asked := s.awaited[*note.batch]
		if asked || slices.ContainsFunc(entries, inBatch(note.batch)) {
			continue
		}
		if s.awaited == nil {
			s.awaited = map[string]int{}
		}
		// A read that is on its way may be older than the note.
		s.awaited[*note.batch] = 2
	}
}

// inputsRead ends the wait, also when no read brings the message.
func (s *convSession) inputsRead() {
	for batch, reads := range s.awaited {
		switch {
		case reads == 0:
		case reads == 1 || s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil || slices.ContainsFunc(s.paneOutput.page.timeline.entries, inBatch(&batch)):
			s.awaited[batch], s.stale = 0, true
		default:
			s.awaited[batch] = reads - 1
		}
	}
}

func inBatch(batch *string) func(timelineEntry) bool {
	return func(entry timelineEntry) bool { return batch != nil && sameOptional(entry.batch, batch) }
}

// settleDraft drops the draft that the newest answer holds, so that the text
// is never there twice, and one whose turn ended without an answer.
func (s *convSession) settleDraft() {
	if s.draft == "" || s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil {
		return
	}
	page := s.paneOutput.page.timeline
	for index := len(page.entries) - 1; index >= 0; index-- {
		entry := page.entries[index]
		if entry.waits() {
			continue
		}
		switch entry.kind {
		case timelineReply:
			continue
		case timelineFinal, timelineFailure:
			if entry.kind == timelineFailure && s.draftUntilMS > 0 || entry.kind == timelineFinal && strings.HasPrefix(strings.TrimSpace(page.responses[entry.responseID].text), s.draft) {
				s.answeredDraft, s.draft, s.stale, s.draftUntilMS = s.draft, "", true, 0
			}
		}
		return
	}
}

// keepPlace adds empty rows below a transcript that lost rows, so that the
// text in view does not move back down. What comes next takes their place.
func (v *transcriptViewport) keepPlace(old, next *renderedTranscript) {
	if v.rendered != old || old == nil || old.width != next.width || v.row == 0 || v.rows == 0 {
		return
	}
	row, held := v.place(next)
	missing := row + v.rows - len(next.mapped.lines)
	if !held || missing <= 0 || missing > v.rows/2 {
		return // too much left for an empty space
	}
	for range missing {
		at := len(next.mapped.lines)
		next.mapped.lines = append(next.mapped.lines, tui.Line{})
		next.mapped.mentions = append(next.mapped.mentions, nil)
		next.mapped.sources = append(next.mapped.sources, at)
		next.anchors = append(next.anchors, "")
		row := newCopyRow(nil, "", nil)
		row.chrome = true
		next.copy.rows = append(next.copy.rows, row)
		next.authors = append(next.authors, "")
		next.sources = append(next.sources, noteSource{})
	}
	next.spare = missing
}

// giveBack lets the next transcript end where its text ends, after the
// person changed what the chat shows or where it stands.
func (s *convSession) giveBack() {
	s.viewport.rows = 0
	if s.rendered != nil && s.rendered.spare > 0 {
		s.stale, s.returning = true, true
	}
}

// unanswered: the agent is idle and Core has no answer to its last turn, so
// nothing will come to take the place of empty rows.
func (s *convSession) unanswered() bool {
	if s.turn != turnOver || s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil {
		return false
	}
	entries := s.paneOutput.page.timeline.entries
	for index := len(entries) - 1; index >= 0; index-- {
		if entries[index].kind != timelineReply && !entries[index].waits() {
			return entries[index].kind != timelineFinal
		}
	}
	return false
}

// endWithoutAnswer gives the empty rows back once, when a turn ended without
// an answer. A reader further up keeps the place.
func (s *convSession) endWithoutAnswer() {
	if s.follow && s.rendered != nil && s.rendered.spare > 0 && s.unanswered() {
		s.giveBack()
	}
}

// changedView: the person asked for other rows, or for another width. The
// board has all it needs for that and waits for no read.
func (s *convSession) changedView(a *boardApp, width int) bool {
	return s.rendered == nil || s.onlyUs != a.onlyUs || s.rendered.width != width || s.returning
}

// resized gives the empty rows of every chat back when the screen changes.
func (c *convState) resized(size tui.Rect) {
	if c.screen != size {
		for _, session := range c.sessions {
			session.giveBack()
		}
	}
	c.screen = size
}

// nearest keeps a reader further up at the message in view, or at the one
// closest to it that the filter shows.
func (v *transcriptViewport) nearest(next *renderedTranscript) {
	if v.rendered == nil {
		return
	}
	if _, held := next.starts[v.key]; held {
		return
	}
	anchors := v.rendered.anchors
	for step := range len(anchors) {
		for _, at := range [2]int{v.row + step, v.row - step} {
			if at < 0 || at >= len(anchors) || anchors[at] == "" {
				continue
			}
			if _, held := next.starts[anchors[at]]; held {
				v.key, v.delta = anchors[at], 0
				return
			}
		}
	}
}

// fillChat reads on, one page at a time, while the filter or what was not
// read yet leaves room in the pane and Core has older messages. It says so in the last empty row, where
// it moves no text.
func (a *boardApp) fillChat(buffer *tui.Buffer, pane tui.Rect, used uint16) {
	if a.conversation.active == nil {
		return
	}
	s := a.conversation.sessions[*a.conversation.active]
	if s == nil || s.rendered == nil {
		return
	}
	wanted := (s.onlyUs || s.rendered.unread) && a.paneOutputEnabled() && s.paneFailure == answerOK && s.paneOutput.kind == observationObserved &&
		s.paneOutput.page.cursor() != nil && len(s.rendered.mapped.lines)-s.rendered.spare < int(pane.Height)
	if wanted || s.filling {
		s.olderDemand = wanted
	}
	s.filling = wanted
	if wanted && used < pane.Height {
		row := tui.NewRect(pane.X, pane.Bottom()-1, pane.Width, 1)
		tui.PaintLeft(buffer, row, tui.StyledLine(fit(" Reading older messages…", int(row.Width)), a.look.role(clistyle.RoleMuted)))
	}
}
