package ops

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Bounded session feedback for explicit sends (board/conversation/outgoing.rs
// and outgoing/progress.rs). Typed outcomes and exact request IDs own
// correlation; this is not durable history.

const (
	outgoingMaxItems = 512
	// sendingDelayMS: nothing for 400 ms, then "sending…" for at least 400 ms.
	sendingDelayMS   = 400
	outgoingMaxBytes = 4 * 1024 * 1024
	// evidenceGraceMS: a send may wait this long for its first activity.
	evidenceGraceMS = 5_000
)

type progressKind int

const (
	progressSent progressKind = iota
	progressUnknown
	progressEarlier
	progressWorking
	progressStated
	progressFinished
)

// sendProgress is per-send feedback over the observed activity.
type sendProgress struct {
	kind progressKind
	// at is since_ms, or a finished send's at_ms.
	at uint64
}

func (p *sendProgress) observe(observation *ObservedActivity, sentMS, now uint64) {
	// A later turn cannot restart feedback for a finished send.
	if p.kind == progressFinished {
		return
	}
	previous := *p
	admitted := false
	var phase Phase
	var since uint64
	if observation != nil && observation.SinceMS != nil && sentMS <= now && *observation.SinceMS <= now {
		admitted, phase, since = true, observation.Phase, *observation.SinceMS
	}
	working := previous.kind == progressWorking
	switch {
	case admitted && (working || previous.kind == progressEarlier) && since < previous.at:
		*p = sendProgress{kind: progressUnknown}
	case admitted && phase == PhaseWorking && since >= sentMS:
		*p = sendProgress{kind: progressWorking, at: since}
	case admitted && phase == PhaseWorking:
		*p = sendProgress{kind: progressEarlier, at: since}
	case admitted && phase == PhaseIdle && working && since >= previous.at:
		*p = sendProgress{kind: progressFinished, at: since}
	case admitted && phase == PhaseIdle && (previous.kind == progressSent || previous.kind == progressEarlier):
		*p = sendProgress{kind: progressSent}
	case !admitted && observation == nil && previous.kind == progressSent && satSub(now, sentMS) < evidenceGraceMS:
		*p = sendProgress{kind: progressSent}
	default:
		*p = sendProgress{kind: progressUnknown}
	}
}

func (p sendProgress) feedback(name string, now uint64) deliveryFeedback {
	name = singleLine(name)
	switch {
	case p.kind == progressSent:
		return deliveryFeedback{state: feedbackDelivered, text: "sent"}
	case p.kind == progressStated:
		return deliveryFeedback{state: feedbackWorking}
	case p.kind == progressWorking && p.at <= now:
		seconds := (now - p.at) / 1000
		words := "is working"
		start := len(name) + 1
		return deliveryFeedback{state: feedbackWorking, text: fmt.Sprintf("%s %s · %d:%02d", name, words, seconds/60, seconds%60), emphasis: &[2]int{start, start + len(words)}}
	case p.kind == progressEarlier && p.at <= now:
		return deliveryFeedback{state: feedbackBatched, text: name + " is finishing an earlier turn · " + requestAge(now, p.at)}
	case p.kind == progressFinished && p.at <= now:
		return deliveryFeedback{state: feedbackDelivered, text: name + " finished without replying · " + ageStamp(requestAge(now, p.at))}
	}
	return deliveryFeedback{state: feedbackDelivered, text: "sent · " + name + "'s activity is not reported"}
}

// feedbackClock is a painted feedback label's clock.
type feedbackClock struct {
	progress sendProgress
	name     string
	motion   bool
}

func (c feedbackClock) animates(now uint64) bool {
	return c.motion && (c.progress.kind == progressWorking || c.progress.kind == progressStated) && c.progress.at <= now
}

func (c feedbackClock) mark(now uint64) string {
	feedback := c.progress.feedback(c.name, now)
	if c.animates(now) {
		return feedbackGlyph(now, true) + feedback.text
	}
	return feedback.String()
}

// sendTicket identifies one explicit send.
type sendTicket struct {
	sender, agent string
	sequence      uint64
	text, squad   string
	keepReply     bool
	run           *uint64
}

func (t sendTicket) equal(other sendTicket) bool {
	return t.sender == other.sender && t.agent == other.agent && t.sequence == other.sequence && t.text == other.text &&
		t.squad == other.squad && t.keepReply == other.keepReply && (t.run == nil) == (other.run == nil) && (t.run == nil || *t.run == *other.run)
}

// sendOutcome is Core's answer: accepted, or refused (a request it may
// still have kept).
type sendOutcome struct {
	accepted *accepted
	err      *SquadError
}

// outgoingEntry is one send in the session.
type outgoingEntry struct {
	ticket    sendTicket
	startedMS uint64
	outcome   *sendOutcome
	// leadIn is the question that opened this send's group.
	leadIn         *convReply
	feedback       deliveryFeedback
	clock          *feedbackClock
	sendingShownMS *uint64
	sendingHeld    bool
}

func (e *outgoingEntry) pending() bool { return e.outcome == nil }

func (e *outgoingEntry) request() *string {
	switch {
	case e.outcome == nil:
		return nil
	case e.outcome.accepted != nil:
		return &e.outcome.accepted.request
	case e.outcome.err != nil && e.outcome.err.Request != "":
		return &e.outcome.err.Request
	}
	return nil
}

// anchor names the message in the transcript, before and after Core has it.
func (e *outgoingEntry) anchor() string { return "local send " + itoa(int(e.ticket.sequence)) }

// underway: nothing says that the agent has this send. One that it has stands
// by its time, also when Core's stream does not hold it.
func (e *outgoingEntry) underway() bool {
	if e.outcome != nil && e.outcome.accepted != nil && e.outcome.accepted.messageState.handedOver() {
		return false
	}
	switch e.status().state {
	case feedbackAnswered, feedbackUnconfirmed, feedbackNotSent:
		return false
	}
	return true
}

func (e *outgoingEntry) requestIs(request string) bool {
	held := e.request()
	return held != nil && *held == request
}

func (e *outgoingEntry) bytes() int {
	size := len(e.ticket.text)
	if e.leadIn != nil {
		size += len(e.leadIn.body)
	}
	return size
}

// observeSending advances the R1 sending row; it reports a change.
func (e *outgoingEntry) observeSending(now uint64) bool {
	shown, held := e.sendingShownMS, e.sendingHeld
	if e.outcome == nil && e.sendingShownMS == nil && satSub(now, e.startedMS) >= sendingDelayMS {
		e.sendingShownMS = &now
	}
	e.sendingHeld = e.outcome != nil && e.sendingShownMS != nil && now < *e.sendingShownMS+sendingDelayMS
	return shown != e.sendingShownMS || held != e.sendingHeld
}

func (e *outgoingEntry) status() deliveryFeedback {
	if e.outcome != nil && e.outcome.accepted != nil && e.outcome.accepted.messageState != nil {
		return *e.outcome.accepted.messageState
	}
	sending := deliveryFeedback{state: feedbackUnknown, text: "sending…"}
	if e.sendingHeld {
		return sending
	}
	switch {
	case e.outcome == nil && e.sendingShownMS != nil:
		return sending
	case e.outcome == nil:
		return deliveryFeedback{}
	case e.outcome.accepted != nil:
		accepted := e.outcome.accepted
		switch accepted.disposition {
		case dispositionSent:
			if accepted.passthrough && e.feedback.text == "" {
				return deliveryFeedback{state: feedbackDelivered, text: "delivered"}
			}
			return e.feedback
		case dispositionQueued:
			return deliveryFeedback{state: feedbackBatched, text: "queued · inbox"}
		case dispositionOffline:
			return deliveryFeedback{state: feedbackSent, text: "offline · queued"}
		case dispositionHeld:
			return deliveryFeedback{state: feedbackBatched, text: "held · digest"}
		}
		return deliveryFeedback{state: feedbackUnconfirmed, text: "unknown · do not resend"}
	case e.outcome.err.Request != "":
		return deliveryFeedback{state: feedbackUnconfirmed, text: "unknown · do not resend"}
	}
	return deliveryFeedback{state: feedbackNotSent, text: "not delivered – draft kept"}
}

func (s *convSession) needsOutgoingPrepare() bool { return s.stale && len(s.outgoing) > 0 }

// restoredSends are durable sends this session has no live entry for.
func (s *convSession) restoredSends() []restoredSend {
	var sends []restoredSend
	for _, send := range s.sent {
		if !slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(send.request) }) {
			sends = append(sends, send)
		}
	}
	return sends
}

// sendNowRequests are the own messages that wait and that Core says can go
// now, oldest first.
func (s *convSession) sendNowRequests() []string {
	if slices.ContainsFunc(s.outgoing, (*outgoingEntry).pending) {
		return nil
	}
	type waiting struct {
		request string
		atMS    uint64
	}
	var found []waiting
	for _, send := range s.sent {
		if send.canSendNow {
			found = append(found, waiting{send.request, send.atMS})
		}
	}
	for _, entry := range s.outgoing {
		if entry.outcome == nil || entry.outcome.accepted == nil || !entry.outcome.accepted.canSendNow {
			continue
		}
		request := entry.outcome.accepted.request
		if !slices.ContainsFunc(s.sent, func(send restoredSend) bool { return send.request == request }) {
			found = append(found, waiting{request, entry.startedMS})
		}
	}
	slices.SortStableFunc(found, func(a, b waiting) int { return cmp.Compare(a.atMS, b.atMS) })
	requests := make([]string, len(found))
	for index, send := range found {
		requests[index] = send.request
	}
	return requests
}

// localFinals are the finals that answer this session's own sends.
func (s *convSession) localFinals() []convReply {
	var finals []convReply
	for _, reply := range s.finals {
		if reply.key != nil && slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(reply.key.request) }) {
			finals = append(finals, reply)
		}
	}
	return finals
}

func (s *convSession) observeProgress(name string, observation *ObservedActivity, now uint64, motion bool, clock *frameClock) {
	changed := false
	answered := map[string]bool{}
	for _, reply := range s.finals {
		if reply.key != nil && reply.key.kind == exchangeReply {
			answered[reply.key.request] = true
		}
	}
	for _, entry := range s.outgoing {
		changed = entry.observeSending(now) || changed
		// R1's sending row shows after a quiet delay and holds once shown.
		switch {
		case entry.outcome == nil && entry.sendingShownMS == nil:
			clock.changesAt(entry.startedMS + sendingDelayMS)
		case entry.sendingHeld:
			clock.changesAt(*entry.sendingShownMS + sendingDelayMS)
		}
		if entry.outcome != nil && entry.outcome.accepted != nil && (entry.outcome.accepted.passthrough || entry.outcome.accepted.messageState != nil) {
			// Core's words are the status; a working mark alone moves.
			entry.clock = nil
			if entry.outcome.accepted.working {
				entry.clock = &feedbackClock{progress: sendProgress{kind: progressStated, at: entry.startedMS}, name: singleLine(name), motion: motion}
			}
			continue
		}
		request := entry.request()
		if request != nil && (s.pendingReplies[*request] || answered[*request]) ||
			entry.outcome == nil || entry.outcome.accepted == nil || entry.outcome.accepted.disposition != dispositionSent {
			continue
		}
		var progress sendProgress
		if entry.clock != nil {
			progress = entry.clock.progress
		}
		progress.observe(observation, entry.startedMS, now)
		feedback := progress.feedback(name, now)
		entry.clock = nil
		if progress.kind == progressWorking || progress.kind == progressEarlier || progress.kind == progressFinished {
			entry.clock = &feedbackClock{progress: progress, name: singleLine(name), motion: motion}
		}
		if !feedbackEqual(entry.feedback, feedback) {
			entry.feedback = feedback
			changed = true
		}
	}
	// A status that counts or spins repaints when its words or mark move.
	for _, entry := range s.outgoing {
		if entry.clock != nil {
			feedback := *entry.clock
			clock.mark(now, feedback.mark)
		}
	}
	if changed {
		s.stale = true
	}
}

func feedbackEqual(a, b deliveryFeedback) bool {
	return a.state == b.state && a.text == b.text && (a.emphasis == nil) == (b.emphasis == nil) && (a.emphasis == nil || *a.emphasis == *b.emphasis)
}

// statusEntry is the send owning a transcript row, and whether the row
// holds its leading mark.
func (s *convSession) statusEntry(source int) (*outgoingEntry, bool) {
	if s.rendered == nil || source >= len(s.rendered.anchorSources) {
		return nil, false
	}
	original := s.rendered.anchorSources[source]
	for _, span := range s.rendered.feedback {
		if original >= span.start && original < span.end {
			for _, entry := range s.outgoing {
				if entry.ticket.sequence == span.sequence {
					return entry, original == span.start
				}
			}
			return nil, false
		}
	}
	return nil, false
}

// feedbackLine turns a working status's mark on the shared tick.
func (s *convSession) feedbackLine(source int, line tui.Line, now uint64, running bool) tui.Line {
	entry, starts := s.statusEntry(source)
	if entry == nil || !starts || entry.status().state != feedbackWorking || !running && (entry.clock == nil || !entry.clock.animates(now)) {
		return line
	}
	painted := tui.Line{Spans: slices.Clone(line.Spans), Style: line.Style}
	for index := 1; index < len(painted.Spans); index++ {
		if painted.Spans[index].Content != "" {
			if running {
				painted.Spans[index].Content = "›"
			} else {
				painted.Spans[index].Content = feedbackGlyph(now, true)
			}
			break
		}
	}
	return painted
}

func (s *convSession) trimOutgoing() {
	for len(s.outgoing) > outgoingMaxItems || s.outgoingBytes() > outgoingMaxBytes {
		entry := s.outgoing[0]
		s.outgoing = s.outgoing[1:]
		if request := entry.request(); request != nil {
			s.sent = slices.DeleteFunc(s.sent, func(send restoredSend) bool { return send.request == *request })
			s.finals = slices.DeleteFunc(s.finals, func(reply convReply) bool { return reply.key != nil && reply.key.request == *request })
		}
	}
}

func (s *convSession) outgoingBytes() int {
	total := 0
	for _, entry := range s.outgoing {
		total += entry.bytes()
		request := entry.request()
		if request == nil {
			continue
		}
		for _, reply := range s.finals {
			if reply.key != nil && reply.key.request == *request {
				total += len(reply.body)
			}
		}
		for _, send := range s.sent {
			if send.request == *request && send.capture != nil && send.capture.state == captureAnswered {
				total += len(send.capture.text)
			}
		}
	}
	return total
}

// correlate places an incoming question or a reply to one of this
// session's sends.
func (s *convSession) correlate(incoming *convReply) {
	question := incoming != nil && incoming.key != nil && incoming.key.kind == exchangeQuestion
	if question && incoming.acquired && s.beforeSend != nil && sameReplySource(*s.beforeSend, *incoming) {
		changed := s.beforeSend.body != incoming.body || !s.beforeSend.acquired
		reply := *incoming
		s.beforeSend, s.reply = &reply, &reply
		if changed {
			s.stale = true
		}
		return
	}
	if question {
		var held *convReply
		if s.tail != nil && sameReplySource(*s.tail, *incoming) {
			held = s.tail
		}
		for _, entry := range s.outgoing {
			if held == nil && entry.leadIn != nil && sameReplySource(*entry.leadIn, *incoming) {
				held = entry.leadIn
			}
		}
		if held != nil {
			if incoming.acquired && (held.body != incoming.body || !held.acquired) {
				*held = *incoming
				if s.reply != nil && sameReplySource(*s.reply, *incoming) {
					reply := *incoming
					s.reply = &reply
				}
				s.stale = true
			}
			return
		}
	}
	if incoming == nil || !incoming.acquired || !incoming.source || incoming.key == nil {
		return
	}
	key := incoming.key
	if !slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool {
		return entry.ticket.sender == key.sender && entry.ticket.agent == key.lead && entry.requestIs(key.request) && key.kind == exchangeReply
	}) {
		return
	}
	at := slices.IndexFunc(s.finals, func(old convReply) bool { return sameReplySource(old, *incoming) })
	if at < 0 || s.finals[at].body != incoming.body || !s.finals[at].acquired {
		s.finals = slices.DeleteFunc(s.finals, func(old convReply) bool { return sameReplySource(old, *incoming) })
		s.finals = append(s.finals, *incoming)
		reply := *incoming
		s.reply = &reply
		s.trimOutgoing()
		s.stale = true
	}
}

// correlateLoaded admits reply bodies the originator page already holds.
func (s *convSession) correlateLoaded(a *boardApp, name string) {
	var incoming []convReply
	for _, entry := range s.outgoing {
		request := entry.request()
		if request == nil {
			continue
		}
		key := messageKey{sender: entry.ticket.sender, lead: entry.ticket.agent, squad: entry.ticket.squad, request: *request, kind: exchangeReply}
		reply := a.loadedReply(key)
		body, ok := Str(reply.Get("response"))
		if !ok {
			continue
		}
		at := slices.IndexFunc(s.finals, func(held convReply) bool { return held.key != nil && held.key.sameSource(key) })
		if at < 0 || s.finals[at].body != body || !s.finals[at].acquired {
			var submitted *uint64
			if value, ok := U64(a.loadedReplyTime(key).Get("submittedAtMs")); ok {
				submitted = &value
			}
			heldKey := key
			incoming = append(incoming, convReply{from: name, age: "—", atMS: submitted, body: body, key: &heldKey, acquired: true, source: true})
		}
	}
	for index := range incoming {
		s.correlate(&incoming[index])
	}
}

func (s *convSession) observeCaptures() {
	changed := false
	for _, entry := range s.outgoing {
		at := slices.IndexFunc(s.sent, func(send restoredSend) bool { return entry.requestIs(send.request) })
		if at < 0 || entry.outcome == nil || entry.outcome.accepted == nil {
			continue
		}
		send, accepted := s.sent[at], entry.outcome.accepted
		if accepted.passthrough && accepted.messageState == nil {
			fallback := deliveryFeedback{state: feedbackDelivered, text: "delivered"}
			if send.capture != nil {
				fallback = send.capture.deliveryFallback()
			}
			if !feedbackEqual(entry.feedback, fallback) {
				entry.feedback = fallback
				changed = true
			}
		}
		// A read that began before the handover can arrive after it. What the
		// agent has got does not go back to waiting.
		if accepted.messageState.handedOver() && send.messageState.waits() {
			continue
		}
		if !optionalFeedbackEqual(accepted.messageState, send.messageState) || accepted.working != send.working {
			accepted.messageState, accepted.canSendNow, accepted.working = send.messageState, send.canSendNow, send.working
			entry.clock = nil
			changed = true
		}
	}
	// Captured bodies can grow without changing the label.
	s.trimOutgoing()
	if changed {
		s.stale = true
	}
}

// settleAnswered ends the delivery state of every request whose reply is
// held. Replies and sends are read apart, so a send can still say "not sent"
// when its answer is already here.
func (s *convSession) settleAnswered(finals []convReply, sent []restoredSend) {
	settle := func(request string, state **deliveryFeedback, canSendNow, working *bool) bool {
		if *state == nil || (*state).state == feedbackAnswered || !slices.ContainsFunc(finals, func(reply convReply) bool {
			return reply.key != nil && reply.key.kind == exchangeReply && reply.key.request == request
		}) {
			return false
		}
		*state, *canSendNow, *working = &deliveryFeedback{state: feedbackAnswered, text: "answered"}, false, false
		return true
	}
	for index := range sent {
		send := &sent[index]
		settle(send.request, &send.messageState, &send.canSendNow, &send.working)
	}
	for _, entry := range s.outgoing {
		if entry.outcome == nil || entry.outcome.accepted == nil {
			continue
		}
		accepted := entry.outcome.accepted
		if settle(accepted.request, &accepted.messageState, &accepted.canSendNow, &accepted.working) {
			entry.clock, s.stale = nil, true
		}
	}
}

// observeSent takes one request's detail into every place that shows its
// delivery, so a result line never disagrees with the message above it.
// A conversation read already under way is older and is dropped.
func (a *boardApp) observeSent(request string, detail any) {
	state, ok := Path(detail, "messageState").(*Object)
	if !ok {
		return
	}
	for _, held := range a.rowDetails.agentSent {
		for index, send := range held.sends {
			if Equal(send.Get("requestId"), request) {
				// A read under way holds the same page: replace, never change.
				held.sends[index] = send.Clone()
				held.sends[index].Set("messageState", state)
			}
		}
	}
	for _, session := range a.conversation.sessions {
		for _, entry := range session.outgoing {
			if entry.requestIs(request) && entry.outcome.accepted != nil {
				accepted := entry.outcome.accepted
				accepted.messageState, accepted.canSendNow, accepted.working = messageState(detail), canSendNow(detail), isWorking(detail)
				entry.clock, session.stale = nil, true
			}
		}
	}
	a.rowDetails.sentStale = true
	a.selected.requested = nil
	a.selected.revision++
}

func optionalFeedbackEqual(a, b *deliveryFeedback) bool {
	return a == nil && b == nil || a != nil && b != nil && feedbackEqual(*a, *b)
}

// loadedReply is the originator projection's reply row for a key, or nil.
func (a *boardApp) loadedReply(key messageKey) *Object {
	if a.view == nil || a.view.meID == nil || *a.view.meID != key.sender {
		return nil
	}
	return findReply(append(slices.Clone(a.leads.replies), a.view.replies...), key)
}

func (a *boardApp) loadedReplyTime(key messageKey) *Object {
	replies := slices.Clone(a.leads.replies)
	if a.view != nil {
		replies = append(replies, a.view.replies...)
	}
	return findReply(replies, key)
}

func findReply(replies []*Object, key messageKey) *Object {
	for _, reply := range replies {
		if Equal(reply.Get("recipientId"), key.lead) && Equal(reply.Get("requestId"), key.request) {
			return reply
		}
	}
	return nil
}

// awaitsSendReceipt: a send to this conversation has no receipt yet, so
// its new sent history waits; replies stay live.
func (a *boardApp) awaitsSendReceipt(key sentKey) bool {
	session := a.conversation.sessions[keyOf(&key.sender, key.agent)]
	return session != nil && slices.ContainsFunc(session.outgoing, (*outgoingEntry).pending)
}

// hasOutgoingKeepRequest: a send of this session asked to keep its reply.
func (a *boardApp) hasOutgoingKeepRequest(request string) bool {
	for _, session := range a.conversation.sessions {
		if slices.ContainsFunc(session.outgoing, func(entry *outgoingEntry) bool { return entry.ticket.keepReply && entry.requestIs(request) }) {
			return true
		}
	}
	return false
}
