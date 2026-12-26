package ops

import (
	"hash/fnv"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// One selected-agent conversation (board/conversation.rs, history.rs,
// transcript.rs, exchange.rs): identity owns the reading state, the scroll
// owner the viewport, and acquisition stays on the lane.

// sessionKey is a conversation's viewer and agent.
type sessionKey struct {
	viewer, agent string
	hasViewer     bool
}

func keyOf(viewer *string, agent string) sessionKey {
	if viewer == nil {
		return sessionKey{agent: agent}
	}
	return sessionKey{viewer: *viewer, agent: agent, hasViewer: true}
}

// convState is every held conversation and the frame's painted owners.
type convState struct {
	sessions map[sessionKey]*convSession
	active   *sessionKey
	// screen is the size of the last frame.
	screen      tui.Rect
	sequence    uint64
	pendingSend *sendTicket
	// sendNowPending says that a send-now runs; sendNowHit is the
	// chip painted this frame.
	sendNowPending bool
	sendNowHit     *sendNowHit
	// sendNowBetween is the request whose chip goes between the chat and the
	// composer.
	sendNowBetween []string
	// jumpHit is the Jump to latest button painted this frame; pane the
	// conversation pane's bounds.
	jumpHit     *tui.Rect
	track       *talkTrack
	progressHit []tui.Rect
	// usHits are the painted filter and jump controls of the header.
	usHits []usHit
	// chosen is the message that [ or ] landed on with the last key.
	chosen       string
	statusShown  bool
	pane         *tui.Rect
	responseArea *tui.Rect
	// activeTalkRun is the card the Run controller still drives.
	activeTalkRun *activeTalkRun
	// screenMode: the Talk pane shows the live screen in place of the chat.
	screenMode bool
	// selection is the transcript selection; surface the transcript this
	// frame painted; click the last press, for double and triple clicks.
	selection *anchoredSelection
	surface   *selectionSurface
	click     *selectionClick
}

func (s *convState) session(key sessionKey) *convSession {
	if s.sessions == nil {
		s.sessions = map[sessionKey]*convSession{}
	}
	session := s.sessions[key]
	if session == nil {
		session = &convSession{follow: true}
		s.sessions[key] = session
	}
	return session
}

type convChange int

const (
	changeCurrent convChange = iota
	changeNewOutput
	changeUnavailable
)

type answerFailure int

const (
	answerOK answerFailure = iota
	answerLatest
	answerOlder
)

// feedbackSpan is the transcript rows one send's status occupies.
type feedbackSpan struct {
	start, end int
	sequence   uint64
}

// keepableReply describes one selectable message and its Core key.
type keepableReply struct {
	// A linked capture retains its response identity when Core canonicalizes its pin.
	response   string
	key        string
	start, end int
	atMS       *uint64
	excerpt    string
	kept       bool
	sent       bool
}

// renderedTranscript is the session's painted transcript and the inputs
// it was built for.
type renderedTranscript struct {
	emptyHistory bool
	// deadline: when the transcript's clock-derived text next changes.
	deadline        uint64
	bodiesByText    map[string]*mdMapped
	paneStart       *int
	width           int
	look            Look
	glyphs          clistyle.Glyphs
	identities      *boardInventory
	generation      uint64
	work            workReferences
	mapped          mdMapped
	anchors         []string
	starts          map[string]int
	keepIndex       map[string]int
	entryIDs        map[string]bool
	newCount        int
	updateRows      []int
	liveNotes       []string
	anchorSources   []int
	timelineSpans   []bodySpan
	timelineInputs  []string
	timelineEntries []string
	originals       map[string][2]int
	// spare is how many empty rows end it, see keepPlace.
	spare int
	// ours are the viewer's messages with the agent; hidden the agents' own
	// messages this transcript leaves out.
	ours    []ourMessage
	reports []reportRow
	hidden  int
	// unread: an older page has messages that the board knows already.
	unread   bool
	feedback []feedbackSpan
	keepable []keepableReply
	copy     copyMap
	authors  []string
	sources  []noteSource
}

// exchangesState is what the transcript may say about exchanges it lacks.
type exchangesState int

const (
	exchangesPendingQuiet exchangesState = iota
	exchangesPendingLoading
	exchangesKnown
	exchangesUnavailable
)

// transcriptContext is acquired metadata the transcript paints with.
type transcriptContext struct {
	enabled, readOnly bool
	name              string
	exchanges         exchangesState
	finalAges         []string
	sentAges          []string
	reader            string
	viewer            *string
	member            string
	droppedAge        *string
	// activity is the selected conversation's checklist events.
	activity *notesPresentation
	zone     *time.Location
}

func (c transcriptContext) zoneOr() *time.Location {
	if c.zone == nil {
		return time.UTC
	}
	return c.zone
}

func (c transcriptContext) equal(other transcriptContext) bool {
	return c.enabled == other.enabled && c.readOnly == other.readOnly && c.name == other.name && c.exchanges == other.exchanges &&
		slices.Equal(c.finalAges, other.finalAges) && slices.Equal(c.sentAges, other.sentAges) &&
		c.reader == other.reader && sameOptional(c.viewer, other.viewer) && c.member == other.member && sameOptional(c.droppedAge, other.droppedAge) &&
		c.activity.equal(other.activity)
}

// convSession is one viewer's conversation with one agent.
type convSession struct {
	// working is the in-memory preamble and running tool (#8040).
	working    *workingView
	allUpdates bool
	// draft is the text the agent is writing now, not yet known as an update
	// or as its answer. onlyUs leaves out messages between agents; ourAt is
	// the message the last jump landed on.
	draft         string
	draftUntilMS  uint64
	answeredDraft string
	leftOut       map[string]bool
	// turn is the state of the agent's turn at the last prepare; notesSeen is
	// whether that one had the notes of the agent.
	turn      turnState
	notesSeen bool
	// endedNotes were there when their turn was seen to end.
	endedNotes map[string]bool
	// awaited are the input batches that a note named before the stream had
	// them, and how many reads the note still waits for.
	awaited map[string]int
	onlyUs  bool
	ourAt   string
	// opened are the reports that the person opened; settling: one of them
	// opened or closed since the last frame.
	opened        map[string]bool
	settling      string
	resumeUpdates bool
	reply         *convReply
	finals        []convReply
	rendered      *renderedTranscript
	// stale: content changed after rendered was built; pointer events keep
	// the last painted frame until the next prepare (#4344).
	stale  bool
	follow bool
	// unfiltered is the place from before the filter was last pressed, until
	// the reader moves; carried is the place from before a reload, until the
	// message is here.
	unfiltered *chatPlace
	carried    *carriedPlace
	seen       map[string]bool
	viewport   transcriptViewport
	change     convChange
	// outgoing are this session's sends.
	outgoing       []*outgoingEntry
	pendingReplies map[string]bool
	paneOutput     paneObservation
	// said is what a chat only member's stream has; joined is Core's record
	// with it.
	said        *memberSaid
	joined      joinedTimeline
	paneFresh   bool
	silent      silentRead
	far         farRead
	olderDemand bool
	// filling: the filter left room in the pane, so older messages are read.
	filling bool
	// returning: the empty rows at the end go with the next prepare.
	returning      bool
	keptKeys       []string
	keptAnchor     *keptAnchor
	terminal       terminalShown
	talkRuns       []talkRunCard
	screen         liveScreen
	paneRebuild    bool
	paneFailure    answerFailure
	context        transcriptContext
	pendingSinceMS *uint64
	refreshingMS   *uint64
	// sent are the viewer's durable sends to this agent; waiting are the
	// messages of others that it has not received yet.
	sent    []restoredSend
	waiting []waitingMessage
}

func sameReplySource(old, new convReply) bool {
	if old.key == nil || new.key == nil {
		return old.key == nil && new.key == nil
	}
	return old.key.sameSource(*new.key)
}

// setFollow: Jump to latest counts from what was painted when the reader
// left the bottom (#5920).
func (s *convSession) setFollow(follow bool) {
	s.follow = follow
	s.unfiltered, s.carried = nil, nil // the reader went somewhere else
	if follow {
		s.seen, s.keptAnchor = nil, nil
	} else if s.seen == nil && s.rendered != nil {
		s.seen = s.rendered.entryIDs
		s.rendered.newCount = 0
	}
}

// update admits the newest message; a replaced request never steals the
// text somebody is reading.
func (s *convSession) update(incoming *convReply) {
	question := incoming != nil && incoming.key != nil && incoming.key.kind == exchangeQuestion
	if question && (s.reply == nil || !sameReplySource(*s.reply, *incoming)) {
		if slices.ContainsFunc(s.outgoing, (*outgoingEntry).pending) || !s.follow && s.reply != nil {
			s.change = changeNewOutput
			return
		}
		if len(s.outgoing) > 0 {
			reply := *incoming
			s.reply, s.stale = &reply, true
			return
		}
	}
	if len(s.outgoing) > 0 {
		s.correlate(incoming)
		return
	}
	// A loading placeholder for the same request never erases known source.
	if s.reply != nil && incoming != nil && s.reply.source && !incoming.acquired && sameReplySource(*s.reply, *incoming) {
		return
	}
	var changed bool
	switch {
	case s.reply != nil && incoming != nil:
		changed = !sameReplySource(*s.reply, *incoming) || s.reply.body != incoming.body
	default:
		changed = (s.reply == nil) != (incoming == nil)
	}
	if !changed {
		if s.change == changeUnavailable && incoming != nil {
			s.change = changeCurrent
		}
		s.reply = incoming
		return
	}
	if !s.follow && s.reply != nil {
		s.change = changeUnavailable
		if incoming != nil {
			s.change = changeNewOutput
		}
		if incoming == nil || !sameReplySource(*s.reply, *incoming) {
			return
		}
	}
	s.reply = incoming
	s.stale = true
}

// placeholderHoldMS: a reply to a session send whose body is still being
// read stays hidden this long, so no placeholder flashes.
const placeholderHoldMS = 15_000

// observeFinals keeps storage-backed finals as distinct messages.
func (s *convSession) observeFinals(next []convReply) {
	now := nowMS()
	s.pendingReplies = map[string]bool{}
	next = slices.DeleteFunc(slices.Clone(next), func(reply convReply) bool {
		held := !reply.acquired && reply.atMS != nil && satSub(now, *reply.atMS) < placeholderHoldMS && reply.key != nil &&
			slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(reply.key.request) })
		if held {
			s.pendingReplies[reply.key.request] = true
		}
		return held
	})
	for index := range next {
		reply := &next[index]
		// A body refresh never erases a source already acquired for this ID.
		if !reply.acquired {
			if at := slices.IndexFunc(s.finals, func(old convReply) bool { return old.acquired && sameReplySource(old, *reply) }); at >= 0 {
				reply.body, reply.acquired, reply.source = s.finals[at].body, s.finals[at].acquired, s.finals[at].source
			}
		}
	}
	for _, retained := range s.localFinals() {
		if !slices.ContainsFunc(next, func(reply convReply) bool { return sameReplySource(retained, reply) }) {
			next = append(next, retained)
		}
	}
	// An open question that the row no longer has is closed. The read that
	// says how is on its way: it does not go and come back.
	if !s.paneFresh {
		for _, held := range s.finals {
			if held.key != nil && held.key.kind == exchangeQuestion && !slices.ContainsFunc(next, func(reply convReply) bool { return sameReplySource(held, reply) }) {
				next = append(next, held)
			}
		}
	}
	byTime := func(a, b convReply) int {
		switch {
		case optionalLess(a.atMS, b.atMS):
			return -1
		case optionalLess(b.atMS, a.atMS):
			return 1
		}
		return 0
	}
	slices.SortStableFunc(next, byTime)
	// Keep the message being read when the bounded page rolls over.
	if !s.follow && s.reply != nil && s.reply.key != nil && s.reply.key.kind == exchangeReply &&
		!slices.ContainsFunc(next, func(reply convReply) bool { return sameReplySource(*s.reply, reply) }) {
		next = append(next, *s.reply)
		slices.SortStableFunc(next, byTime)
	}
	changed := len(s.finals) != len(next)
	for index := 0; !changed && index < len(next); index++ {
		old, new := s.finals[index], next[index]
		changed = !sameReplySource(old, new) || old.body != new.body || old.from != new.from || !sameU64(old.atMS, new.atMS) ||
			old.acquired != new.acquired || old.source != new.source || (old.closed == nil) != (new.closed == nil)
	}
	s.finals = next
	if changed {
		s.stale = true
	}
}

func sameU64(a, b *uint64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// asksLast is the open question that is the newest message, below everything
// that the person sent from this board.
func (s *convSession) asksLast() *convReply {
	at := len(s.finals) - 1
	for at >= 0 && s.finals[at].closed != nil {
		at--
	}
	if at < 0 || s.finals[at].key == nil || s.finals[at].key.kind != exchangeQuestion {
		return nil
	}
	if sent := len(s.outgoing); sent > 0 && optionalLess(s.finals[at].atMS, &s.outgoing[sent-1].startedMS) {
		return nil
	}
	return &s.finals[at]
}

// observeContext is the acquired-context update every placement shares.
func (s *convSession) observeContext(a *boardApp, target OpsTarget, row *Object) {
	detail := a.conversationDetail(target)
	if detail == nil {
		detail = &convDetail{}
	}
	s.observeFinals(detail.finals)
	sent := slices.Clone(detail.sent)
	for _, held := range s.sent {
		if slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(held.request) }) &&
			!slices.ContainsFunc(sent, func(send restoredSend) bool { return send.request == held.request }) {
			sent = append(sent, held)
		}
	}
	s.keepHandedOver(sent)
	s.settleAnswered(detail.finals, sent)
	if !slices.EqualFunc(s.sent, sent, restoredSendEqual) {
		s.sent = sent
		s.observeCaptures()
		s.stale = true
	}
	if !slices.EqualFunc(s.waiting, detail.waiting, func(a, b waitingMessage) bool {
		return restoredSendEqual(a.restoredSend, b.restoredSend) && sameOptional(a.from, b.from) && a.earlier == b.earlier
	}) {
		s.waiting, s.stale = detail.waiting, true
	}
	s.update(detail.reply)
	var terminal terminalShown
	if agent, ok := Str(row.Get("id")); ok {
		terminal = a.terminalSendsShown(agent)
	}
	if !s.terminal.equal(terminal) {
		s.terminal, s.stale = terminal, true
	}
	name, ok := Str(row.Get("name"))
	if !ok {
		name = "unknown agent"
	}
	var observation *ObservedActivity
	snapshot := a.snapshot()
	projected := snapshot.Roster.memberTargetRow(target)
	stale := a.loading || a.err != nil || snapshot.Roster.Observation != ObservationComplete || !snapshot.Roster.MembershipComplete
	if !stale && target.HasRoom {
		squad := slices.IndexFunc(snapshot.Roster.Squads, func(squad OpsSquad) bool { return squad.RoomID == target.Room })
		stale = squad < 0 || snapshot.Roster.Squads[squad].Observation != ObservationComplete
	}
	if projected != nil && projected.Activity != nil && !stale && !a.activityStale() {
		activity := projected.Activity.Activity
		observation = &activity
	}
	s.observeProgress(name, observation, nowMS(), a.motionAllowed(target), &a.clock)
	s.correlateLoaded(a, sanitize(name))
	s.transcriptContext(a, row, detail.agent)
}

func restoredSendEqual(a, b restoredSend) bool {
	return a.request == b.request && a.atMS == b.atMS && a.text == b.text && a.truncated == b.truncated &&
		equalCapture(a.capture, b.capture) && optionalFeedbackEqual(a.messageState, b.messageState) &&
		a.canSendNow == b.canSendNow && a.working == b.working && a.keepReply == b.keepReply
}

func equalCapture(a, b *sendCapture) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.state == b.state && sameOptional(a.responseID, b.responseID) && a.text == b.text && a.truncated == b.truncated &&
		a.provider == b.provider && a.endedMS == b.endedMS && sameU64(a.boundMS, b.boundMS) && sameU64(a.settledMS, b.settledMS)
}

// motionAllowed: spinners turn unless glyphs, colour or the squad's
// reduced motion say otherwise.
func (a *boardApp) motionAllowed(target OpsTarget) bool {
	if a.asciiGlyphs || a.look.Depth == clistyle.NoColor || a.view == nil {
		return false
	}
	if target.HasRoom && a.view.home != nil {
		for _, squad := range a.view.home.workspace.Roster.Squads {
			if rate, ok := a.view.homeRate[squad.Name]; squad.RoomID == target.Room && ok {
				return !rate.settings.ReducedMotion
			}
		}
	}
	return a.view.home != nil && !a.view.home.reducedMotion
}

// readerKey is the reader binding's label for a UI action, the first
// bound key in order.
func (a *boardApp) readerKey(name string) string {
	host := ""
	if selected := a.workspace.Selected; selected != nil {
		host, _ = Str(Path(a.targetRow(*selected), "pane", "location", "host"))
	}
	keys := a.contextKeys(a.workspace.Selected, ScopeReader, host).Bindings
	for _, event := range sortedEvents(keys) {
		if uiIs(keys[event], name) {
			return keyLabel(event)
		}
	}
	return ""
}

// prepare rebuilds the transcript when its content or inputs changed.
func (s *convSession) prepare(a *boardApp, width int) bool {
	kept := a.keptReplyKeys(s.context.member)
	if !slices.Equal(kept, s.keptKeys) {
		s.keptKeys = kept
		s.stale = true
	}
	if said := a.said.members[s.context.member]; s.said != said {
		s.said, s.stale = said, true
	}
	filtered := s.onlyUs != a.onlyUs
	if filtered {
		s.onlyUs, s.stale = a.onlyUs, true
		s.giveBack()
	}
	turn, until := a.turnOf(s.context.member)
	if s.observeTurn(turn); until > 0 && (s.working != nil && len(s.working.items) > 0 || s.rendered != nil && s.rendered.spare > 0) {
		a.clock.changesAt(until)
	}
	s.endWithoutAnswer()
	look, glyphs, inventory, work := a.look, a.glyphs(), &a.references, a.work.references()
	rendered := s.rendered
	sameInputs := rendered != nil && rendered.width == width && rendered.look == look && rendered.glyphs == glyphs &&
		rendered.identities == inventory && rendered.generation == inventory.generation && sameWork(rendered.work, work)
	if sameInputs && !s.stale && nowMS() < rendered.deadline {
		a.clock.changesAt(rendered.deadline)
		return false
	}
	var previous map[string]*mdMapped
	if sameInputs {
		previous = rendered.bodiesByText
	}
	transcript := s.timelineTranscript(width, look, glyphs, inventory, work, previous)
	a.clock.changesAt(transcript.deadline)
	transcript.indexWindow(s.seen)
	transcript.width, transcript.look, transcript.glyphs, transcript.identities, transcript.work = width, look, glyphs, inventory, work
	if filtered && !s.follow {
		s.viewport.throughFilter(transcript, &s.unfiltered)
	}
	if !s.follow || !s.unanswered() {
		s.viewport.keepPlace(s.rendered, transcript)
	}
	s.returning = false
	transcript.anchorSources, transcript.generation = transcript.mapped.sources, inventory.generation
	s.rendered = transcript
	s.stale = false
	return true
}

// sameWork: the same held reference listing, as Rust compares its Arc.
func sameWork(a, b workReferences) bool {
	return a == nil && b == nil || a != nil && b != nil && reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

// conversationRefresh is whether the selected conversation shows held,
// loading or current content.
type conversationRefreshState int

const (
	refreshCurrent conversationRefreshState = iota
	refreshLoading
	refreshRetained
)

func (a *boardApp) conversationRefresh(target OpsTarget) conversationRefreshState {
	current := a.conversationTarget()
	if !a.selected.managed || a.conversation.screenMode || current == nil || *current != target {
		return refreshCurrent
	}
	id, ok := Str(a.targetRow(target).Get("id"))
	if !ok {
		return refreshCurrent
	}
	session := a.conversation.sessions[keyOf(a.viewerID(), id)]
	panePending := a.paneOutputEnabled() && canonicalIdentity(id) && (session == nil || !session.paneFresh)
	sources := a.loading || a.conversationSourcesPending(target)
	switch {
	case !sources && !panePending:
		return refreshCurrent
	case session != nil && (session.rendered != nil || len(session.outgoing) > 0 || len(session.talkRuns) > 0):
		// The per-refresh pane read is silent: only a source read marks held content.
		if sources {
			return refreshRetained
		}
		return refreshCurrent
	}
	return refreshLoading
}

// conversationSourcesPending: the painted conversation still waits for
// its finals, sends or bodies.
func (a *boardApp) conversationSourcesPending(target OpsTarget) bool {
	detail := a.conversationDetail(target)
	if detail == nil || detail.agent == nil {
		return false
	}
	owner := *detail.agent
	held := a.heldConversationTimeline(keyOf(&owner.sender, owner.agent))
	var timeline *timelinePage
	if held != nil {
		timeline = held.timeline
	}
	sends := sentKey(owner)
	return !a.rowDetails.hasFinals(owner) ||
		!a.awaitsSendReceipt(sends) && (a.rowDetails.sentStale || !a.rowDetails.hasSent(sends)) ||
		slices.ContainsFunc(detail.messages(), func(message convReply) bool {
			return !message.acquired && (message.key == nil || needsRequestBody(*message.key, timeline))
		})
}

// conversationSpinner is the held content's refresh glyph, once the read
// outlasted the spinner delay.
func (a *boardApp) conversationSpinner(target OpsTarget) *string {
	retained := a.conversationRefresh(target) == refreshRetained
	id, ok := Str(a.targetRow(target).Get("id"))
	if !ok {
		return nil
	}
	session := a.conversation.sessions[keyOf(a.viewerID(), id)]
	if session == nil {
		return nil
	}
	if !retained || a.workingStatusFor(target) != "" {
		session.refreshingMS = nil
		return nil
	}
	now := nowMS()
	if session.refreshingMS == nil {
		session.refreshingMS = &now
	}
	if now < *session.refreshingMS+uint64(spinnerDelay.Milliseconds()) {
		a.clock.changesAt(*session.refreshingMS + uint64(spinnerDelay.Milliseconds()))
		return nil
	}
	if a.motionAllowed(target) {
		a.clock.spins(now)
	}
	glyph := feedbackGlyph(now, a.motionAllowed(target))
	return &glyph
}

// paintConversationLoading registers the viewport before content exists,
// then centres one loading mark.
func (a *boardApp) paintConversationLoading(buffer *tui.Buffer, area tui.Rect) {
	a.showLines(buffer, PaneReplies, area, []tui.Line{{}})
	text := "Loading conversation…"
	width := uint16(min(clistyle.DisplayWidth(text), int(area.Width)))
	row := tui.NewRect(area.X+(area.Width-width)/2, area.Y+satSub16(area.Height, 1)/2, width, min(area.Height, 1))
	tui.PaintLeft(buffer, row, tui.StyledLine(fit(text, int(width)), a.look.role(clistyle.RoleMuted)))
}

// exchangeHeight measures the held group with the painter's wrapped body.
func (a *boardApp) exchangeHeight(width uint16, target OpsTarget) uint16 {
	row := a.targetRow(target)
	id, ok := Str(row.Get("id"))
	if row == nil || !ok {
		return 1
	}
	refresh := a.conversationRefresh(target)
	if refresh == refreshLoading {
		return ^uint16(0)
	}
	session := a.conversation.session(keyOf(a.viewerID(), id))
	if refresh == refreshCurrent {
		session.observeContext(a, target, row)
	}
	if refresh == refreshCurrent || session.needsOutgoingPrepare() || session.changedView(a, int(width)) {
		session.prepare(a, int(width))
	}
	waiting := session.asksLast() != nil
	height := len(session.rendered.mapped.lines)
	if waiting {
		height++
	}
	if len(session.sendNowRequests()) > 0 {
		height++
	}
	return uint16(min(height, int(^uint16(0))))
}

// renderExchange paints the selected conversation (conversation/exchange.rs render).
func (a *boardApp) renderExchange(buffer *tui.Buffer, area tui.Rect, target OpsTarget, interactive bool) {
	look := a.look
	a.conversation.responseArea, a.conversation.sendNowHit, a.conversation.jumpHit = nil, nil, nil
	a.conversation.sendNowBetween = nil
	row := a.targetRow(target)
	id, ok := Str(row.Get("id"))
	if row == nil || !ok {
		a.conversation.active = nil
		paintEmptyState(buffer, area, "Selected agent unavailable.", nil, look)
		return
	}
	identity := keyOf(a.viewerID(), id)
	var earlierKey *string
	if a.input == nil && !a.modalOpen() && !a.loading {
		if key := a.readerKey("ScrollPageUp"); key != "" {
			earlierKey = &key
		}
	}
	refresh := a.conversationRefresh(target)
	if refresh == refreshLoading {
		a.conversation.active = &identity
		a.conversation.session(identity)
		a.paintConversationLoading(buffer, area)
		return
	}
	switched := a.conversation.active == nil || *a.conversation.active != identity
	a.conversation.active = &identity
	session := a.conversation.session(identity)
	if refresh == refreshCurrent {
		session.observeContext(a, target, row)
	}
	// A terminal send's card asks for its own answer (#7184).
	asked := session.asksLast()
	question := asked != nil && session.terminal.send(asked.key.request) == nil
	if refresh == refreshCurrent || session.needsOutgoingPrepare() || session.stale && len(session.talkRuns) > 0 || session.changedView(a, int(area.Width)) {
		session.prepare(a, int(area.Width))
	}
	sendNow := session.sendNowRequests()
	lines := session.rendered.mapped.lines
	chipRows := uint16(0)
	if len(sendNow) > 0 && area.Height >= 3 {
		if len(lines) < int(area.Height) {
			chipRows = 1
		} else {
			a.conversation.sendNowBetween = sendNow
		}
	}
	footerRows := uint16(0)
	if question && area.Height >= 3 {
		footerRows = 1
	}
	// The optional waiting caption yields before the response or the input.
	if len(lines)+int(footerRows+chipRows) > int(area.Height) {
		footerRows = 0
	}
	body := tui.NewRect(area.X, area.Y, area.Width, satSub16(area.Height, footerRows+chipRows))
	if body.IsEmpty() {
		return
	}
	session.seekCarried(a)
	if session.follow {
		a.scrolls[PaneReplies] = len(lines)
	} else if switched || session.viewport.rendered != session.rendered {
		a.scrolls[PaneReplies] = session.viewport.restore(session.rendered, a.scrollOffset(PaneReplies))
	}
	if session.settling != "" {
		a.scrolls[PaneReplies] = session.showReport(a.scrollOffset(PaneReplies), scrollViewport(body, len(lines)))
	}
	keepable := session.rendered.keepable
	hovered := a.hoveredKeepable(session.rendered)
	if interactive {
		a.landKept(session, identity)
	}
	highlight := session.keptHighlight(a, body)
	sources := session.rendered.mapped.sources
	offset, shown := a.showExchange(buffer, body, lines, earlierKey, func(index int, line tui.Line) tui.Line {
		source := index
		if index < len(sources) {
			source = sources[index]
		}
		line = session.feedbackLine(source, line, nowMS(), a.conversation.statusShown)
		return session.keptLine(source, line, highlight, body.Width, look)
	})
	if interactive && !a.modalOpen() && a.kept.picker == nil {
		for _, y := range session.rendered.updateRows {
			if y >= offset && y < offset+shown {
				hit := tui.NewRect(body.X+min(body.Width, 2), body.Y+uint16(y-offset), satSub16(body.Width, 2), 1)
				a.conversation.progressHit = append(a.conversation.progressHit, hit)
			}
		}
	}
	if switched || session.viewport.rendered != session.rendered || session.viewport.row != offset {
		session.viewport.selectRow(session.rendered, offset)
	}
	session.viewport.rows = shown
	session.settle(offset, shown, len(lines))
	if interactive {
		var hoveredKey *string
		if hovered != nil {
			hoveredKey = &hovered.key
		}
		a.kept.keepHits = a.keepHitsFor(buffer, visibleKeepable(keepable, offset, offset+shown), hoveredKey, body, offset, min(offset+shown, len(lines)))
		a.paintTranscriptLinks(buffer, body, offset, shown, session.rendered.mapped.mentions, identity)
	}
	if interactive && a.kept.picker == nil {
		a.unread.painted = session.paintedAnswers(a, id, offset, min(offset+shown, len(lines)))
	}
	if picker := a.kept.picker; picker != nil && picker.member == id {
		// Leave the viewport's overflow hint visible when the picker fits.
		pickerArea := body
		if shown >= 5 {
			pickerArea.Height = uint16(shown)
		}
		if pane := a.conversation.pane; pane != nil {
			pickerArea = *pane
			// The top of Talk can also hold the picker, but the scroll
			// indicator at the foot of the actual viewport stays readable.
			if limit := satSub16(body.Y+uint16(shown), pane.Y); limit >= 4 {
				pickerArea.Height = min(pickerArea.Height, limit)
			}
		}
		// In stacked layouts the reader may only be a few lines
		// tall. Borrow space above Talk, keeping the scroll hint visible.
		if pickerArea.Width >= 40 && pickerArea.Height < 18 {
			add := min(satSub16(pickerArea.Y, buffer.Area.Y+2), 18-pickerArea.Height)
			pickerArea.Y -= add
			pickerArea.Height += add
		}
		paintKeepPicker(buffer, picker, pickerArea, look, a.glyphs())
	}
	if question && footerRows > 0 {
		tui.PaintLeft(buffer, tui.NewRect(area.X, body.Bottom(), area.Width, 1), exchangeWaiting(look))
	}
	if chipRows > 0 {
		name, ok := Str(row.Get("name"))
		if !ok {
			name = "unknown agent"
		}
		a.paintSendNowChip(buffer, tui.NewRect(area.X, area.Bottom()-1, area.Width, 1), sendNow, name)
	}
	a.conversation.responseArea = &body
}

// With no transcript to read, show the selected agent's current assignment.
// This is presentation only: the profile is never a selectable reply.
func (a *boardApp) paintAgentIntro(b *tui.Buffer, area tui.Rect, target OpsTarget) {
	if area.Width < 38 || area.Height < 9 || target.Kind != TargetMember {
		return
	}
	row := a.snapshot().Roster.memberTargetRow(target)
	if row == nil {
		return
	}
	w := min(area.Width-4, 64)
	card := tui.NewRect(area.X+(area.Width-w)/2, area.Y+(area.Height-7)/2, w, 7)
	accent := a.role(clistyle.RoleAccent)
	muted := a.role(clistyle.RoleMuted)
	put := func(x, y int, text string, s tui.Style) {
		r := tui.NewRect(card.X+uint16(x), card.Y+uint16(y), card.Width-uint16(x), 1)
		tui.PaintLeft(b, r, tui.StyledLine(fit(text, int(r.Width)), s))
	}
	agentPixels(target.Identity, func(y int, pixels string) { put(0, 1+y, pixels, accent) })
	name := singleLine(row.Title)
	put(13, 1, name, a.role(clistyle.RoleText).WithModifier(tui.ModifierBold))
	caption := "Agent"
	if row.Lead {
		caption = "Squad lead"
	}
	if row.Activity != nil {
		observed := agentSummary(row.State, row.Activity.Waiting, row.Activity.label(a.activityStale(), a.nowMS))
		caption += "  ·  " + observed.state
		if observed.age != nil {
			caption += " " + *observed.age
		}
	}
	put(13, 2, caption, muted)
	if label := a.snapshot().Preferences.Labels.assigned(target.Identity); label != nil {
		role, _ := lookRole(label.Color)
		put(13, 6, label.Glyph+" "+singleLine(label.Name), a.role(role).WithModifier(tui.ModifierBold))
	}
	task, _ := Str(Path(a.snapshot().Rows[target], "task"))
	task = singleLine(strings.TrimSpace(task))
	if task == "" {
		// It stands for the transcript's own line about the same thing.
		if a.conversation.active != nil {
			b.SetString(area.X, area.Y, strings.Repeat(" ", int(area.Width)), tui.NewStyle())
		}
		put(13, 4, "No messages here yet", muted)
	} else {
		for i, line := range noteWrap(task, int(w)-13) {
			if i >= 2 {
				break
			}
			put(13, 4+i, line, accent)
		}
	}
}

// paintTranscriptLinks registers and styles the shown rows' links.
func (a *boardApp) paintTranscriptLinks(buffer *tui.Buffer, body tui.Rect, offset, shown int, mentions [][]paintedLink, transcript sessionKey) {
	a.paintLinkHits(buffer, body, offset, shown, mentions, linkPaint{reader: true, role: clistyle.RoleText, transcript: &transcript})
}

// sendNowMaxWidth bounds the chip and its key beside the status line.
const sendNowMaxWidth = 40

// sendNowKeyHint is the chip's key, listed beside it and in the key help.
const sendNowKeyHint = "Ctrl-S"

// sendNowHit is the painted Send now chip a click or its key acts on.
type sendNowHit struct {
	area     tui.Rect
	requests []string
	to       string
}

// pressSendNow sends the painted requests once, even if a second key arrives
// before the board repaints: the oldest first, up to the first that cannot go.
func (a *boardApp) pressSendNow() {
	hit := a.conversation.sendNowHit
	if hit == nil || a.view == nil || a.view.me == nil {
		return
	}
	me := *a.view.me
	a.conversation.sendNowHit = nil
	a.conversation.sendNowPending = true
	var session *convSession
	if active := a.conversation.active; active != nil {
		session = a.conversation.sessions[*active]
	}
	a.submit("Sending now…", func(core *Core) func(*boardApp) {
		var details []any
		message, left := "", len(hit.requests)
		for _, request := range hit.requests {
			said, detail, err := sendNow(core, me, request, hit.to)
			if err != nil {
				message = err.Message
				break
			}
			message, details = said, append(details, detail)
			if state := messageState(detail); state.waits() || state != nil && state.state == feedbackNotSent {
				break
			}
			left--
		}
		switch sent := len(hit.requests) - left; {
		case len(hit.requests) == 1:
		case left == 0:
			message = "Sent " + itoa(sent) + " messages now to " + hit.to + "."
		default:
			message = "Sent " + itoa(sent) + " of " + itoa(len(hit.requests)) + ", the rest still waits. " + message
		}
		return func(a *boardApp) {
			a.conversation.sendNowPending = false
			for index, detail := range details {
				a.observeSent(hit.requests[index], detail)
			}
			a.rowDetails.sentStale = true
			if session != nil {
				session.far.atMS = 0 // what was sent can stand far up
			}
			a.say(message)
		}
	})
}

// paintSendNowChip paints the chip right-aligned, keeping its key hint
// readable on the left (conversation.rs send_now_chip).
func (a *boardApp) paintSendNowChip(buffer *tui.Buffer, footer tui.Rect, requests []string, name string) {
	busy := a.conversation.sendNowPending
	name = sanitize(name)
	labels := []string{"Send now · " + name, "Send now"}
	if n := itoa(len(requests)); len(requests) > 1 {
		labels = []string{"Send " + n + " waiting · " + name, "Send " + n + " waiting", "Send " + n}
	}
	if busy {
		labels = []string{"Sending now…"}
	}
	keep := uint16(len(sendNowKeyHint) + 2)
	room := satSub16(footer.Width, keep)
	taken := uint16(0)
	for _, label := range labels {
		if uint16(clistyle.DisplayWidth(label))+2 > room {
			continue
		}
		active := !a.modal && !a.searching
		row := tui.ButtonRow{Theme: a.look.Theme, Depth: a.look.Depth, Align: clistyle.AlignRight, Active: active}
		if painted := row.Paint(buffer, footer, []tui.Button{tui.SecondaryButton(label).WithEnabled(!busy)})[0]; painted != nil {
			taken = painted.Width + 1
			if !busy && active {
				a.conversation.sendNowHit = &sendNowHit{area: *painted, requests: requests, to: name}
			}
		}
		break
	}
	tui.PaintLeft(buffer, tui.NewRect(footer.X, footer.Y, satSub16(footer.Width, taken), 1), tui.StyledLine(sendNowKeyHint, a.look.role(clistyle.RoleDim)))
}

// renderedSelectionHint is the focused conversation's guidance
// (conversation/source.rs rendered_selection_hint).
func (a *boardApp) renderedSelectionHint(width int) string {
	if a.focused() != PaneReplies || a.input != nil || a.modalOpen() || a.searching {
		return ""
	}
	if a.conversation.screenMode {
		return "v chat · ↑↓ scroll · Esc back"
	}
	if a.keptBrowserActive() {
		if a.kept.full {
			return "PgUp/Dn read · Home/End · / find · Esc back to Kept"
		}
		return "↑↓ choose · ⏎ jump to original · Esc clear search"
	}
	if area := a.conversation.responseArea; area == nil || area.IsEmpty() {
		return ""
	}
	if a.kept.focused && !a.kept.collapsed && len(a.kept.hits) != 0 {
		if a.kept.unpinFocused {
			return "← back · Enter unpin · Esc read chat"
		}
		if !a.kept.preview.area.IsEmpty() {
			return "PgUp/Dn read · Space close preview · ⏎ jump · Esc read chat"
		}
		if width >= 68 {
			return "↑↓ choose · ⏎ jump · r read · / find · x unpin · Esc back"
		}
		return "↑↓ choose · ⏎ jump · r read · / find · Esc back"
	}
	if key := a.selectedKeepKey(); key != "" {
		if binding := a.composerKeepReplyKey(); binding != "" {
			hint := binding + " " + a.keepLabel(key) + " · right-click Actions"
			if a.conversation.selection.hasRange() {
				hint += " · y copy · q quote"
			}
			return hint + " · Esc clear"
		}
	}
	if selection := a.conversation.selection; selection != nil && selection.hasRange() {
		return "select text to copy · y copy · q quote · Esc clear"
	}
	if _, menu := a.glanceMember(); menu != nil {
		return "" // the open form shows its own keys
	}
	// The live screen joins only when all of it fits; keeping a recent
	// reply joins first when Core can keep it.
	keep := a.keepMessageCapable()
	for _, hint := range []struct {
		offered bool
		text    string
	}{
		{keep, "select text to copy · Shift+arrows select · v live screen · K keep · Esc back"},
		{keep, "select text to copy · Shift+arrows select · K keep · Esc back"},
		{true, "select text to copy · Shift+arrows select · v live screen · Esc back"},
	} {
		if hint.offered && len([]rune(hint.text)) <= width {
			return hint.text
		}
	}
	return "select text to copy · Shift+arrows select · Esc back"
}

// scrollPane is every response scroll (conversation.rs scroll_pane):
// reaching the top asks for older pane answers, and follow resumes only
// at the bottom.
func (a *boardApp) scrollPane(pane Pane, step scrollStep) {
	a.scrollBy(pane, step)
	if pane != PaneReplies || a.conversation.active == nil {
		return
	}
	var responseArea *tui.Rect
	if a.scrollVisible(PaneReplies) {
		responseArea = a.conversation.responseArea
	}
	session := a.conversation.sessions[*a.conversation.active]
	if session == nil || !step.top && !step.bottom && step.lines == 0 && step.pages == 0 {
		return
	}
	session.keptAnchor, session.ourAt = nil, ""
	// Manual navigation wins over an earlier request to seek an old reply.
	if a.kept.jump != nil {
		a.kept.cancelReading()
	}
	forward := step.lines > 0 || step.pages > 0
	upward := step.top || step.lines < 0 || step.pages < 0
	if upward && a.paneOutputEnabled() && session.paneOutput.kind == observationObserved && session.paneOutput.page.cursor() != nil && session.rendered != nil {
		start := 0
		if session.rendered.paneStart != nil {
			start = *session.rendered.paneStart
		}
		if a.scrollOffset(pane) <= start {
			session.olderDemand = true
		}
	}
	atBottom := responseArea != nil && session.rendered != nil &&
		a.scrollOffset(pane)+scrollViewport(*responseArea, len(session.rendered.mapped.lines)) >= len(session.rendered.mapped.lines)
	session.setFollow(step.bottom || forward && atBottom)
	session.viewport.top = step.top
	// A resize or an older page may rebuild before the next paint. Apply
	// the scroll to the same rows the input was issued against.
	if !session.follow && session.rendered != nil && (step.top || session.viewport.row != a.scrollOffset(pane)) {
		session.viewport.selectRow(session.rendered, a.scrollOffset(pane))
	}
	if session.follow {
		session.change = changeCurrent
	}
	if step.bottom {
		session.giveBack()
	}
}

func agentPixels(id string, put func(int, string)) {
	// A stable, mirrored terminal identicon, keyed to identity across renames.
	seed := fnv.New32a()
	seed.Write([]byte(id))
	bits := seed.Sum32()
	for y := 0; y < 5; y++ {
		var pixels strings.Builder
		for x := 0; x < 5; x++ {
			i := y*3 + min(x, 4-x)
			pixels.WriteString([]string{"  ", "▄▄", "▀▀", "██"}[(bits>>(2*i))&3])
		}
		put(y, pixels.String())
	}
}
