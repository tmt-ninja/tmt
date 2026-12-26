package ops

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Working state (#8040): the preamble an agent writes before its final
// answer and the tool it is running now. Core's session-only working.read
// re-derives it from the provider transcript; Ops holds it in memory only.

const (
	workingMaxItems      = 64
	workingMaxText       = 2048
	workingMaxName       = 64
	workingMaxLabel      = 48
	workingMaxIdentities = 16
)

type workingItem struct {
	id    string
	batch *string
	// turn is every batch that the turn had when the note was written, nil
	// when Core does not know them all.
	turn      []string
	text      string
	truncated bool
}

type workingTool struct {
	name, label string
	startedAtMS uint64
}

// workingView is one identity's working state as Ops holds it.
type workingView struct {
	available bool
	reason    string
	token     string
	items     []workingItem
	dropped   bool
	tool      *workingTool
	draft     string
	// steps is how many tools this turn has started; newMS when the last came.
	steps, newMS uint64
	// said: from the member's own stream (board_said.go).
	said bool
}

// workingUpdate is one identity's answer to a working.read call.
type workingUpdate struct {
	view  workingView
	reset bool
}

// parseWorkingRead decodes a working.read answer. Any malformed identity
// rejects the whole answer, as the timeline decoder does.
func parseWorkingRead(document any) map[string]workingUpdate {
	rows, ok := Arr(Path(document, "identities"))
	if !ok || len(rows) > workingMaxIdentities {
		return nil
	}
	updates := make(map[string]workingUpdate, len(rows))
	for _, raw := range rows {
		row, _ := raw.(*Object)
		identity, okID := filledString(row.Get("identityId"))
		available, okAvailable := Bool(row.Get("available"))
		if !okID || !canonicalIdentity(identity) || !okAvailable {
			return nil
		}
		if _, seen := updates[identity]; seen {
			return nil
		}
		update := workingUpdate{view: workingView{available: available}}
		if !available {
			reason, okReason := filledString(row.Get("reason"))
			if !okReason {
				return nil
			}
			update.view.reason = reason
			updates[identity] = update
			continue
		}
		token, okToken := filledString(row.Get("token"))
		reset, okReset := Bool(row.Get("reset"))
		dropped, okDropped := Bool(row.Get("dropped"))
		items, okItems := Arr(row.Get("items"))
		if !okToken || !okReset || !okDropped || !okItems || len(items) > workingMaxItems {
			return nil
		}
		update.reset, update.view.token, update.view.dropped = reset, token, dropped
		for _, raw := range items {
			item, _ := raw.(*Object)
			id, okItemID := filledString(item.Get("itemId"))
			text, okText := Str(item.Get("text"))
			truncated, okTruncated := Bool(item.Get("truncated"))
			batch, okBatch := optionalNonEmpty(item, "inputBatchId")
			turn, okTurn := noteTurn(item)
			if !okTurn || !okItemID || !okText || len(text) > workingMaxText || !okTruncated || !okBatch {
				return nil
			}
			update.view.items = append(update.view.items, workingItem{id: id, batch: batch, turn: turn, text: text, truncated: truncated})
		}
		if draft, ok := Str(row.Get("draft")); ok && len(draft) <= workingMaxText {
			update.view.draft = draft
		}
		update.view.steps, _ = U64(row.Get("steps"))
		switch tool := row.Get("tool").(type) {
		case nil:
		case *Object:
			name, okName := filledString(tool.Get("name"))
			started, okStarted := U64(tool.Get("startedAtMs"))
			label, okLabel := optionalNonEmpty(tool, "label")
			if !okName || len(name) > workingMaxName || !okStarted || !okLabel || label != nil && len(*label) > workingMaxLabel {
				return nil
			}
			update.view.tool = &workingTool{name: name, startedAtMS: started}
			if label != nil {
				update.view.tool.label = *label
			}
		default:
			return nil
		}
		updates[identity] = update
	}
	return updates
}

func noteTurn(item *Object) ([]string, bool) {
	raw := item.Get("turnBatchIds")
	if raw == nil {
		return nil, true
	}
	values, ok := Arr(raw)
	var turn []string
	for _, value := range values {
		batch, filled := filledString(value)
		ok, turn = ok && filled, append(turn, batch)
	}
	return turn, ok
}

// merge applies one answer: a reset replaces the held items, otherwise new
// items append (a repeated id is ignored) and the oldest leave past the cap.
func (v *workingView) merge(update workingUpdate) bool {
	// A rolling window remains at 64 items even as its tail advances.
	// Invalidate the transcript on a real append, not just a count change.
	changed := update.reset || v.available != update.view.available || (update.view.dropped && !v.dropped)
	if !update.view.available {
		*v = update.view
		return changed
	}
	held := v.items
	if update.reset || !v.available {
		held = nil
	}
	seen := make(map[string]bool, len(held))
	for _, item := range held {
		seen[item.id] = true
	}
	dropped := v.dropped && !update.reset || update.view.dropped
	for _, item := range update.view.items {
		if !seen[item.id] {
			changed = true
			seen[item.id] = true
			held = append(held, item)
		}
	}
	if over := len(held) - workingMaxItems; over > 0 {
		held, dropped = append([]workingItem(nil), held[over:]...), true
	}
	at := v.newMS
	if v.available && !update.reset && (changed || update.view.steps > v.steps) {
		at = nowMS()
	}
	*v = workingView{available: true, token: update.view.token, items: held, dropped: dropped, tool: update.view.tool, draft: update.view.draft, steps: update.view.steps, newMS: at}
	return changed
}

// working.read gives ordered items, not timestamps. Preserve a boundary
// only for progress already shown when a new input arrives. Never infer
// interleaving from the relative ages of two independent history reads.
type workingBoundary struct {
	sequence uint64 // optimistic send, replaced on acknowledgement
	request  string
}

// of is the batch that begins there, whose own notes stay below it.
func (s *convSession) splitUpdates(at workingBoundary, of *string) {
	if s.rendered == nil || s.working == nil {
		return
	}
	if s.beforeInput == nil {
		s.beforeInput = make(map[string]workingBoundary)
	}
	for _, item := range s.working.items {
		// An own message also comes after a note that is not in the chat yet.
		waits := at.sequence != 0 && item.batch != nil && s.awaited[*item.batch] > 0
		if (waits || slices.Contains(s.rendered.liveNotes, item.id)) && !(of != nil && sameOptional(item.batch, of)) {
			s.beforeInput[item.id] = at
		}
	}
}

func (s *convSession) resolveUpdateSplit(e *outgoingEntry) {
	for id, at := range s.beforeInput {
		if at.sequence != e.ticket.sequence || at.sequence == 0 {
			continue
		}
		if req := e.request(); req != nil {
			s.beforeInput[id] = workingBoundary{request: *req}
		} else {
			delete(s.beforeInput, id)
		}
	}
}

// An input from another client has no local ticket. Only split on a
// provable append after an existing entry, never on a page replacement.
func (s *convSession) splitAppendedUpdates(old, next *timelinePage) {
	if old == nil || next == nil || len(old.entries) == 0 || s.rendered == nil || len(s.rendered.liveNotes) == 0 {
		return
	}
	// What follows the last entry that was no waiting message. One that waited
	// can be the next that a turn takes.
	last := len(old.entries) - 1
	for last >= 0 && old.entries[last].waits() {
		last--
	}
	if last < 0 {
		return
	}
	idx := slices.IndexFunc(next.entries, func(e timelineEntry) bool { return e.id == old.entries[last].id })
	if idx < 0 {
		return
	}
	appended := next.entries[idx+1:]
	for len(appended) > 0 && (appended[0].waits() || s.leavesOutInput(appended[0])) {
		appended = appended[1:]
	}
	if len(appended) == 0 {
		return
	}
	e := appended[0]
	if e.kind != timelineInputKind || slices.ContainsFunc(s.outgoing, func(send *outgoingEntry) bool { return send.pending() || send.requestIs(e.input.request) }) {
		return
	}
	of := e.batch
	if slices.ContainsFunc(old.entries, inBatch(of)) {
		of = nil // it joined a turn that runs
	}
	s.splitUpdates(workingBoundary{request: e.input.request}, of)
}

func (s *convSession) paintBeforeInput(p *convPaint, at workingBoundary) bool {
	if len(s.beforeInput) == 0 || at == (workingBoundary{}) {
		return false
	}
	// Build the inverse once per paint so deep history doesn't rescan
	// the working window for each input.
	if p.noteBreaks == nil {
		p.noteBreaks = make(map[workingBoundary]bool, len(s.beforeInput))
		for _, b := range s.beforeInput {
			p.noteBreaks[b] = true
		}
	}
	if !p.noteBreaks[at] {
		return false
	}
	before := len(p.lines)
	s.paintWorking(p, nil, at)
	if before == len(p.lines) {
		return false
	}
	p.separate()
	return true
}

// Use a short tail for every group. A new note must not push an entire
// turn's worth of commentary between a just-sent message and its answer.
// Keep the complete ordered text available, with separate copy owners.
func (s *convSession) paintWorking(p *convPaint, batch *string, before workingBoundary) {
	if s.working == nil || !s.working.available {
		return
	}
	live := batch == nil && before == (workingBoundary{})
	var notes []workingItem
	for index, item := range s.working.items {
		if s.leavesOutNote(p.turns, item) || p.paintedNotes[item.id] || batch != nil && !sameOptional(item.batch, batch) || before != (workingBoundary{}) && s.beforeInput[item.id] != before {
			continue
		}
		if live && s.passed(p, index) {
			continue
		}
		if p.paintedNotes == nil {
			p.paintedNotes = map[string]bool{}
		}
		p.paintedNotes[item.id] = true
		if live {
			p.liveNotes = append(p.liveNotes, item.id)
		}
		notes = append(notes, item)
	}
	// The text being written comes on top of the tail: it takes no note away
	// that would return with the answer.
	written := len(notes)
	if live && s.draft != "" && !p.turns.leavesOutDraft() {
		// Text the agent has written since its last step. It becomes an update
		// or its answer; until then it is shown as what it is.
		notes = append(notes, workingItem{id: "draft", text: s.draft})
	}
	if len(notes) == 0 {
		return
	}
	// Nothing at the end looks live while the agent is idle.
	settled := live && s.turn != turnRuns && s.draft == ""
	p.gap()
	start := 0
	if !s.allUpdates {
		start = max(0, written-workingNotesShown)
	}
	anchor := "updates live"
	title := "Updates"
	if before != (workingBoundary{}) {
		anchor = "updates before " + notes[0].id
	}
	if batch != nil || settled {
		title = "Turn notes"
	}
	if batch != nil {
		anchor = "updates batch " + *batch
	}
	role := clistyle.RoleAccent
	if !live || settled {
		role = clistyle.RoleMuted
	}
	label := title
	if len(notes) == 1 && batch == nil && !settled {
		label = "Update"
	}
	if len(notes) > 1 {
		label += "  " + itoa(len(notes))
	}
	if written > workingNotesShown {
		label = "▾ " + label + "   Fold"
		if start > 0 {
			label = "▸ " + title + "  ·  latest " + itoa(workingNotesShown) + " of " + itoa(written) + "   Show all"
		}
		p.updateRows = append(p.updateRows, len(p.lines))
	}
	if s.working.dropped && batch == nil && before == (workingBoundary{}) {
		label += "  ·  earlier notes unavailable"
	}
	p.line(exchangeBody(tui.StyledLine(fitCaption(label, max(1, p.width-bodyIndent)), p.look.role(role).WithModifier(tui.ModifierBold)), p.look), nil, anchor)
	p.chrome()
	for idx := start; idx < len(notes); idx++ {
		item := notes[idx]
		latest := idx == len(notes)-1 && live && !settled
		begin, end := p.body(item.text, !latest, s.context.name, noteSource{kind: "working", author: s.context.name})
		for i := begin; i < end; i++ {
			line := &p.lines[i]
			if len(line.Spans) == 0 {
				continue
			}
			// The node and rail stay in the non-copyable indent. Body,
			// command and link columns remain exactly as in the transcript.
			head := line.Spans[0].Content
			if head != " " && head != "  " {
				continue
			}
			style := p.look.role(clistyle.RoleDim)
			glyph := "│"
			if i == begin {
				glyph = "○"
				if latest {
					glyph = "●"
					style = p.look.role(role)
				}
			}
			if p.glyphs != clistyle.GlyphsUnicode {
				glyph = "|"
				if i == begin {
					glyph = "+"
				}
			}
			line.Spans = slices.Clone(line.Spans) // body keeps its rows for the next transcript
			line.Spans[0] = tui.StyledSpan(glyph+head[1:], style)
			if i == begin {
				p.anchors[i] = "progress " + item.id
			}
		}
		if item.truncated {
			p.caption("… working note truncated")
		}
	}
}

// workingStatusText is the bottom status line: the running tool, or the
// turn itself between tools. Elapsed is local, from startedAtMs.
func workingStatusText(tool *workingTool, turnStartedMS *uint64, nowMS uint64, motion bool, width int) string {
	var parts []string
	var started uint64
	switch {
	case tool != nil:
		parts, started = []string{singleLine(tool.name)}, tool.startedAtMS
		if tool.label != "" {
			parts = append(parts, singleLine(tool.label))
		}
	case turnStartedMS != nil:
		parts, started = []string{"working"}, *turnStartedMS
	default:
		return ""
	}
	elapsed := uint64(0)
	if nowMS > started {
		elapsed = (nowMS - started) / 1000
	}
	parts = append(parts, workingElapsed(elapsed))
	return fitCaption(feedbackGlyph(nowMS, motion)+" "+strings.Join(parts, " · "), width)
}

func workingElapsed(seconds uint64) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	default:
		return fmt.Sprintf("%dh%02dm", seconds/3600, seconds/60%60)
	}
}

// workingReadEvery paces working.read; elapsed time is drawn locally.
// workingNotesShown is how many of a turn's notes show without a fold.
const workingNotesShown = 4

// workingFlashMS is how long the status line stays lit after something new.
const workingFlashMS = 450

const workingReadEvery = time.Second

// workingReads holds what working.read returned, in this board's memory.
type workingReads struct {
	views   map[string]*workingView
	reading bool
	next    time.Time
	// unsupported: this Core cannot answer working.read; stop asking.
	unsupported bool
}

// workingIdentities are the open conversation's agent, then working agents,
// at most workingMaxIdentities.
func (a *boardApp) workingIdentities() []string {
	var ids []string
	if id, ok := a.conversationMemberID(); ok {
		ids = append(ids, id)
	}
	snapshot := a.snapshot()
	if snapshot == nil {
		return ids
	}
	for _, id := range snapshot.Roster.memberIDs() {
		if len(ids) == workingMaxIdentities {
			break
		}
		if member := snapshot.Roster.Members[id]; member != nil && member.Activity.Phase == PhaseWorking && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// workingReadJob asks the read lane's session for working state once a
// second while some agent of interest exists.
func (a *boardApp) workingReadJob(now time.Time) (LaneJob, bool) {
	w := &a.working
	if w.unsupported || w.reading || now.Before(w.next) {
		return LaneJob{}, false
	}
	ids := a.workingIdentities()
	if len(ids) == 0 {
		return LaneJob{}, false
	}
	since := Obj()
	var list []any
	for _, id := range ids {
		list = append(list, id)
		if view := w.views[id]; view != nil && view.available && view.token != "" {
			since.Set(id, view.token)
		}
	}
	w.reading = true
	return LaneJob{result: func(core *Core) BoardEvent {
		value, err := core.APIWithin("working.read", Obj("identityIds", list, "since", since), 2*time.Second)
		updates := parseWorkingRead(value)
		// The first chat can start this read just before a burst of
		// selections. A late reply with no updates only resets the pace.
		return BoardEvent{unchanged: err != nil || len(updates) == 0, apply: func(a *boardApp) {
			w := &a.working
			w.reading, w.next = false, time.Now().Add(workingReadEvery)
			if err != nil {
				// An older Core or a one-shot transport never answers it.
				w.unsupported = err.Code == "WORKING_SESSION_ONLY" || err.Code == "API_INPUT_INVALID"
				return
			}
			if len(updates) == 0 {
				return
			}
			if w.views == nil {
				w.views = map[string]*workingView{}
			}
			for id, update := range updates {
				view := w.views[id]
				if view == nil {
					view = &workingView{}
					w.views[id] = view
				}
				if view.said && !update.view.available {
					continue // Core cannot read the transcript, and the stream says it
				}
				changed := view.merge(update)
				a.showWorking(id, view, changed)
			}
		}}
	}}, true
}

// showWorking brings one answer of working.read to the agent's conversations.
func (a *boardApp) showWorking(id string, view *workingView, items bool) {
	a.workingChanged(id, view, items)
	a.workingDraft(id, view)
	for key, session := range a.conversation.sessions {
		if key.agent == id {
			session.readAgain()
		}
	}
}

// workingChanged hands the view to the agent's conversations; a changed
// preamble rebuilds their transcripts.
func (a *boardApp) workingChanged(id string, view *workingView, items bool) {
	for key, session := range a.conversation.sessions {
		if key.agent != id {
			continue
		}
		session.working = view
		if items {
			session.awaitInputs()
			for id := range session.endedNotes {
				if !slices.ContainsFunc(view.items, func(item workingItem) bool { return item.id == id }) {
					delete(session.endedNotes, id)
				}
			}
			for id := range session.beforeInput {
				if !slices.ContainsFunc(view.items, func(item workingItem) bool { return item.id == id }) {
					delete(session.beforeInput, id)
				}
			}
		}
		if !view.available || len(view.items) == 0 {
			session.allUpdates = false
			session.resumeUpdates = false
		}
		if items {
			session.stale = true
		}
	}
}

// workingDraft shows the text being written only during a turn: when the
// turn ends that text is the answer, which the transcript brings itself and
// which takes the draft's place.
func (a *boardApp) workingDraft(id string, view *workingView) {
	draft := ""
	if snapshot := a.snapshot(); snapshot != nil && view.available {
		if member := snapshot.Roster.Members[id]; member != nil && member.Activity.Phase == PhaseWorking {
			draft = view.draft
		}
	}
	for key, session := range a.conversation.sessions {
		if key.agent != id {
			continue
		}
		if shown := session.draftOf(view, draft, nowMS()); session.draft != shown {
			session.draft, session.stale = shown, true
		}
		session.settleDraft()
	}
}

// workingTool is the agent's running tool, for its Agents row.
func (a *boardApp) workingToolOf(id string) *workingTool {
	if view := a.working.views[id]; view != nil && view.available {
		return view.tool
	}
	return nil
}

// workingStatus is the chat's bottom line for this agent, "" when it shows
// nothing. It says what became of the person's last message, what the agent
// does now, and how far the turn is. It keeps the board clock moving.
func (a *boardApp) workingStatus(target OpsTarget, row *Object, session *convSession) string {
	id, _ := Str(row.Get("id"))
	glance := a.glanceOf(id)
	if glance != nil && glance.menu != nil || a.chatOnly(id) && a.menuOf(id) != nil {
		return "" // the form card says what it waits for
	}
	if _, line := a.stateLine(id); line != "" {
		return line
	}
	var turn *uint64
	if snapshot := a.snapshot(); snapshot != nil {
		if member := snapshot.Roster.Members[id]; member != nil && member.Activity.Phase == PhaseWorking {
			turn = member.Activity.SinceMS
		}
	}
	now, working := nowMS(), &workingView{}
	a.readSilentSends(now, session, id)
	a.readFarSends(now, session)
	if session != nil && session.working != nil && session.working.available {
		working = session.working
	}
	glyph := feedbackGlyph(now, a.motionAllowed(target))
	seen := glance != nil && glance.status != "" && (glance.phase == "compacting" || working.tool == nil)
	if !seen && working.tool == nil && turn == nil {
		if waited, ok := session.unseenSend(now, a.snapshot(), id); ok {
			a.clock.changesAt(now - now%1000 + 1000)
			return glyph + " delivered · waiting for " + singleLine(a.conversationAgentName()) + " to start · " + workingElapsed(waited/1000)
		}
		return ""
	}
	a.clock.changesAt(now - now%1000 + 1000)
	text := ""
	if seen {
		// The agent's own status line says more than a turn's age: what it
		// does, for how long, and above all that it is compacting.
		text = glance.phase + " · " + singleLine(glance.status)
	} else {
		_, text, _ = strings.Cut(workingStatusText(working.tool, turn, now, false, 1<<15), " ")
	}
	quiet, isQuiet := a.glance.quiet(id, now)
	sent, own := session.newestSend()
	switch {
	case isQuiet:
		glyph = cardGlyph{ascii: a.asciiGlyphs}.pick("◷", "~")
		text = "quiet for " + strconv.FormatUint(quiet/60_000, 10) + "m · " + strings.TrimPrefix(text, "working · ")
	case seen && glance.phase == "compacting":
	case session.earlierWork() != nil:
		// The turn has a message that others follow: say which.
		text = "on your message of " + a.clock.timeIn(*session.earlierWork(), now, a.zone()) + " · " + strings.TrimPrefix(text, "working · ")
	case !own || sent.state == feedbackAnswered:
	case sent.state == feedbackWorking || turn != nil && *turn+1500 >= sent.atMS:
		text = "on your message · " + strings.TrimPrefix(text, "working · ")
	case sent.state == feedbackDelivered:
		// It arrived inside an older turn, or the turn has no known start;
		// nobody says when the agent reads it.
		text = "has your message · " + strings.TrimPrefix(text, "working · ")
	}
	if working.steps > 0 {
		text += ", step " + strconv.FormatUint(working.steps, 10)
	}
	return glyph + " " + text
}

// earlierWork is when the viewer sent the message that the turn works on, if
// the chat has something newer than that turn's messages.
func (s *convSession) earlierWork() *uint64 {
	if s == nil || s.context.viewer == nil || s.timeline() == nil {
		return nil
	}
	entries := s.timeline().entries
	open := s.timeline().openTurn()
	if open < 0 || entries[open].input.sender.identity == nil || *entries[open].input.sender.identity != *s.context.viewer {
		return nil
	}
	for _, entry := range entries[open+1:] {
		if entry.batch == nil || !sameOptional(entry.batch, entries[open].batch) {
			return s.inputTime(entries[open].input)
		}
	}
	return nil
}

type newestSend struct {
	atMS  uint64
	state feedbackState
	// plain: Core says no more than that the agent has it.
	plain bool
}

// The first moment at which Core can say more about a text that an idle agent
// has not answered: its minute, and a little for the time of the delivery.
const (
	silentStepMS  = 60 * 1000
	silentSlackMS = 2 * 1000
)

// silentRead is the last read that readSilentSends asked for.
type silentRead struct{ since, step uint64 }

// A message can wait for days, above pages of later ones. A change in Core
// reads the newest page only; what became of a message further up is read at
// most once in this time.
const farReadMS = 10 * 1000

// farRead is when a read last went back that far, and whether one since did
// not.
type farRead struct {
	atMS uint64
	owed bool
}

// readFarSends asks for the read that is owed, when its time has come.
func (a *boardApp) readFarSends(now uint64, s *convSession) {
	if s == nil || !s.far.owed || s.paneOutput.kind != observationObserved || s.paneOutput.page.timeline == nil {
		return
	}
	entries := s.paneOutput.page.timeline.entries
	if !slices.ContainsFunc(entries[:max(0, len(entries)-recentMaxItems)], timelineEntry.canGoOn) {
		return
	}
	due := s.far.atMS + farReadMS
	if a.clock.changesAt(due); now >= due {
		s.far.owed, a.rowDetails.sentStale = false, true
	}
}

// readSilentSends asks for the delivery states again while an idle agent stays
// silent: they change with the time alone, and no change in Core tells of it.
func (a *boardApp) readSilentSends(now uint64, s *convSession, id string) {
	snapshot := a.snapshot()
	if s == nil || snapshot == nil {
		return
	}
	member := snapshot.Roster.Members[id]
	if member == nil || member.Activity.Phase != PhaseIdle || member.Activity.SinceMS == nil {
		return
	}
	var since uint64
	for _, send := range s.sent {
		if send.messageState != nil && send.messageState.state == feedbackDelivered {
			since = max(since, send.atMS, *member.Activity.SinceMS)
		}
	}
	if since == 0 || now < since || now-since > unseenLimitMS {
		return
	}
	step := (now - since + silentStepMS - silentSlackMS) / silentStepMS
	a.clock.changesAt(since + silentSlackMS + step*silentStepMS)
	if asked := (silentRead{since, step}); step > 1 && s.silent != asked {
		s.silent, a.rowDetails.sentStale = asked, true
	}
}

// newestSend is the person's last message in this conversation and where it is.
func (s *convSession) newestSend() (newestSend, bool) {
	var newest newestSend
	found := false
	if s == nil {
		return newest, false
	}
	for _, send := range s.sent {
		if send.messageState != nil && (!found || send.atMS >= newest.atMS) {
			newest, found = newestSend{send.atMS, send.messageState.state, send.messageState.text == "delivered"}, true
		}
	}
	for _, entry := range s.outgoing {
		if !found || entry.startedMS >= newest.atMS || slices.ContainsFunc(s.sent, func(send restoredSend) bool { return entry.requestIs(send.request) && send.atMS == newest.atMS }) {
			status := entry.status()
			newest, found = newestSend{entry.startedMS, status.state, status.text == "delivered"}, true
		}
	}
	return newest, found
}

// unseenLimitMS ends the wait: an agent that has not begun by then says so by
// its own state.
const unseenLimitMS = 10 * 60 * 1000

// unseenSend is how long the delivered last message has waited for a turn.
func (s *convSession) unseenSend(now uint64, snapshot *OpsWorkspaceSnapshot, id string) (uint64, bool) {
	sent, ok := s.newestSend()
	if !ok || sent.state != feedbackDelivered || !sent.plain || sent.atMS > now || now-sent.atMS > unseenLimitMS || snapshot == nil {
		return 0, false
	}
	member := snapshot.Roster.Members[id]
	if member == nil || member.Activity.Phase != PhaseIdle || member.Activity.SinceMS == nil || *member.Activity.SinceMS >= sent.atMS {
		return 0, false // a turn came after it, or nobody can tell
	}
	return now - sent.atMS, true
}

// workingStatusFor is workingStatus for a conversation target.
func (a *boardApp) workingStatusFor(target OpsTarget) string {
	row := a.targetRow(target)
	id, ok := Str(row.Get("id"))
	if row == nil || !ok {
		return ""
	}
	return a.workingStatus(target, row, a.conversation.sessions[keyOf(a.viewerID(), id)])
}

// Only the live status strip has a spinner. All other progress is a
// transcript entry or a refresh, not a second running operation.
func (a *boardApp) paintWorkingStatus(buffer *tui.Buffer, r tui.Rect, text string, target OpsTarget) {
	if r.Width < 4 || r.IsEmpty() {
		return
	}
	member, ok := a.conversationMemberID()
	if !ok {
		return
	}
	session := a.conversation.sessions[keyOf(a.viewerID(), member)]
	if session == nil {
		return
	}
	working := session.working
	if working == nil {
		working = &workingView{}
	}
	role := clistyle.RoleWorking
	if working.tool != nil {
		role = clistyle.RoleAccent
	}
	if glance := a.glanceOf(member); glance != nil && glance.phase == "compacting" {
		role = clistyle.RoleReview
	}
	_, isQuiet := a.glance.quiet(member, nowMS())
	if isQuiet {
		role = clistyle.RoleWaiting
	}
	state, _ := a.stateLine(member)
	if state != nil && state.kind != "command" {
		role, isQuiet = clistyle.RoleWaiting, true
	}
	ink := a.role(role).WithModifier(tui.ModifierBold)
	strength := 9
	if now := nowMS(); a.motionAllowed(target) && now-min(now, working.newMS) < workingFlashMS {
		// A new step or note lights the line for a moment.
		strength = 26
		a.clock.changesAt(working.newMS + workingFlashMS)
	}
	wash := a.look.wash(role, strength)
	buffer.SetStyle(r, wash)
	_, body, _ := strings.Cut(text, " ")
	// The stable base owns the slot. capturePulse paints the current phase
	// on first draw and on each tick without invalidating the transcript.
	mark := feedbackGlyph(0, true)
	motion := a.motionAllowed(target) && a.snapshot() != nil && !a.snapshot().Preferences.MotionOff
	if !motion {
		mark = "●"
		if a.asciiGlyphs {
			mark = "*"
		}
	}
	if isQuiet {
		motion, mark = false, cardGlyph{ascii: a.asciiGlyphs}.pick("◷", "~")
	}
	if state != nil && !motion {
		mark = state.mark(a.asciiGlyphs)
	}
	x := r.X + 1
	buffer.SetString(x, r.Y, mark, ink.Patch(wash))
	if motion && !a.modalOpen() && a.menu == nil && !a.searching && a.kept.picker == nil && a.palette == nil {
		a.pulse.spinner = workingPulse{at: tui.Position{X: x, Y: r.Y}, glyph: mark}
	}
	w := int(r.Width) - 4
	if state != nil && state.mayWait {
		// The way out comes first, then stopping the turn, then the command.
		span := " t  " + stateLeave + " "
		if w < 60 {
			span = " t  Terminal "
		}
		a.glance.leaveHit = tui.NewRect(r.Right()-uint16(len(span)), r.Y, uint16(len(span)), 1)
		buffer.SetString(a.glance.leaveHit.X, r.Y, span, a.look.keycap(a.pointerCue == a.glance.leaveHit))
		w -= len(span) + 1
		r.Width -= uint16(len(span)) + 1
	}
	if state != nil && state.busy {
		span := " s  " + stateStop + " "
		if w-len(span) > 18 && (!state.mayWait || w-len(span) > 38) {
			a.glance.stopHit = tui.NewRect(r.Right()-uint16(len(span)), r.Y, uint16(len(span)), 1)
			buffer.SetString(a.glance.stopHit.X, r.Y, span, a.look.keycap(a.pointerCue == a.glance.stopHit))
			w -= len(span)
		}
	} else if len(working.items) > workingNotesShown && session.rendered != nil && len(session.rendered.updateRows) > 0 {
		hint := "All updates"
		if session.allUpdates {
			hint = "Fold updates"
		}
		if a.bindings()["U"] == nil && a.input == nil {
			hint = "U  " + hint
		}
		span := " " + hint + " "
		if w-len(span) > max(18, min(40, clistyle.DisplayWidth(body))) {
			hit := tui.NewRect(r.Right()-uint16(len(span)), r.Y, uint16(len(span)), 1)
			buffer.SetString(hit.X, hit.Y, span, a.look.keycap(a.pointerCue == hit))
			a.conversation.progressHit = append(a.conversation.progressHit, hit)
			w -= len(span)
		}
	}
	// Fit the potentially long tool label between the name and elapsed time.
	at := strings.LastIndex(body, " · ")
	if advice := strings.LastIndex(body, keyAdvice); state != nil && state.mayWait && advice >= 0 {
		at = advice
	}
	if at >= 0 && clistyle.DisplayWidth(body) > w && at+1 < len(body) {
		rest := body[at:]
		if room := w - clistyle.DisplayWidth(rest); room >= 5 {
			body = fit(body[:at], room) + rest
		}
	}
	body = fitCaption(body, w)
	name, rest, more := strings.Cut(body, " · ")
	spans := []tui.Span{tui.StyledSpan(name, ink.Patch(wash))}
	if more {
		spans = append(spans, tui.StyledSpan(" · "+rest, a.role(clistyle.RoleText).Patch(wash)))
	}
	tui.PaintLeft(buffer, tui.NewRect(r.X+3, r.Y, uint16(w), 1), tui.LineFromSpans(spans...))
}

func (a *boardApp) toggleUpdates(y *uint16) bool {
	c := &a.conversation
	if c.active == nil || a.tab != TabAgents || a.rightTab != RightTalk || a.flow.open || c.screenMode || a.modalOpen() || a.searching || a.kept.picker != nil || a.keptBrowserActive() || a.loading || c.responseArea == nil {
		return false
	}
	id, ok := a.conversationMemberID()
	if !ok || *c.active != keyOf(a.viewerID(), id) {
		return false
	}
	session := c.sessions[*c.active]
	if session == nil || session.working == nil || len(session.working.items) <= workingNotesShown {
		return false
	}
	r := session.rendered
	if r == nil || len(r.updateRows) == 0 {
		return false
	}
	if !session.allUpdates {
		// Reveal the first newly visible note, even if the latest two
		// alone fill the viewport. Returning to compact resumes tail-follow
		// only for someone who was already following.
		row := r.updateRows[len(r.updateRows)-1]
		if y != nil && *y >= c.responseArea.Y && *y < c.responseArea.Bottom() {
			clicked := a.scrollOffset(PaneReplies) + int(*y-c.responseArea.Y)
			if !slices.Contains(r.updateRows, clicked) {
				return false
			}
			row = clicked
		}
		session.resumeUpdates = session.follow
		session.setFollow(false)
		session.keptAnchor = nil
		session.viewport.selectRow(r, row)
	} else if session.resumeUpdates {
		session.setFollow(true)
		session.resumeUpdates = false
	}
	session.allUpdates = !session.allUpdates
	session.giveBack()
	session.stale = true
	c.selection = nil
	c.progressHit = nil
	return true
}

func (a *boardApp) updatesKey(k tui.KeyEvent) bool {
	return k.Code == tui.CharKey('U') && k.Modifiers&^tui.KeyModShift == 0 && a.input == nil && a.bindings()["U"] == nil && a.toggleUpdates(nil)
}

type workingPulse struct {
	at    tui.Position
	glyph string
}

func (p workingPulse) paint(out *tui.Buffer, now uint64) {
	if p.glyph == "" || !out.Area.Contains(p.at) {
		return
	}
	// An overlay or completion list can obscure the status strip.
	cell := out.At(p.at.X, p.at.Y)
	if cell.Symbol == p.glyph {
		cell.Symbol = feedbackGlyph(now, true)
	}
}
