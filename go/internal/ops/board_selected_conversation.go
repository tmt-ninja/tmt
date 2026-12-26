package ops

import (
	"slices"
	"sort"
)

// One selected conversation refresh (board/selected_conversation.rs): the
// plan the frame admits, one read on the lane, then one projection applied
// whole. Kept replies and terminal sends join with their features.

type planMessage struct {
	key      messageKey
	atMS     *uint64
	acquired bool
}

// conversationPlan is what one read acquires for the selected agent.
type conversationPlan struct {
	key          finalsKey
	squad        string
	finals, sent bool
	messages     []planMessage
	pane         *answerRead
	heldTimeline *recentPage
	heldClosed   *closedQuestions
	// keptSupported is what the board knows of Core's kept replies.
	keptSupported *bool
	// terminal asks for the agent's terminal sends, with what is known of
	// Core's support.
	terminal *terminalPlan
}

type terminalPlan struct{ supported *bool }

type projectedBody struct {
	key  messageKey
	body string
	err  *SquadError
}

// conversationProjection is one read's complete result.
type conversationProjection struct {
	finals    *[]*Object
	finalsErr *SquadError
	finalsRan bool
	sent      []*Object
	sentErr   *SquadError
	sentRan   bool
	bodies    []projectedBody
	pane      *paneObservation
	// keptSupported and keptAdd are read once; kept is the agent's list.
	keptSupported, keptAdd *bool
	kept                   []keptSummary
	keptRan                bool
	// terminalSupported is learned once; terminalRan with the sends read.
	terminalSupported *bool
	terminalSends     []terminalSend
	terminalFailure   string
	terminalRan       bool
	// closed is nil when the read did not tell.
	closed *closedQuestions
}

// needsRequestBody: a published timeline owns its request-keyed bodies;
// only an independent question keeps the legacy read.
func needsRequestBody(key messageKey, timeline *timelinePage) bool {
	if timeline == nil {
		return true
	}
	return key.kind == exchangeQuestion && !slices.ContainsFunc(timeline.entries, func(entry timelineEntry) bool {
		return entry.kind == timelineInputKind && entry.input.request == key.request || entry.kind == timelineReply && entry.request == key.request
	})
}

// conversationRead is the frame's read plan, or nil when nothing is due.
func (a *boardApp) conversationRead() *conversationPlan {
	key := a.conversationFinals()
	target := a.conversationTarget()
	if key == nil || target == nil {
		return nil
	}
	detail := a.conversationDetail(*target)
	if detail == nil {
		return nil
	}
	finals := a.finalsRead() != nil
	sent := finals || a.sentRead() != nil
	held := a.heldConversationTimeline(keyOf(&key.sender, key.agent))
	if held != nil && held.timeline.messages && a.rowDetails.sentStale && !a.awaitsSendReceipt(sentKey(*key)) {
		// The stream itself tells what became of the messages.
		a.conversation.sessions[keyOf(&key.sender, key.agent)].paneFresh = false
	}
	pane := a.paneOutputPlan()
	var timeline *timelinePage
	if held != nil {
		timeline = held.timeline
	}
	var messages []planMessage
	due := false
	for _, reply := range detail.messages() {
		if reply.key == nil {
			continue
		}
		messages = append(messages, planMessage{key: *reply.key, atMS: reply.atMS, acquired: reply.acquired})
		due = due || !reply.acquired && needsRequestBody(*reply.key, timeline)
	}
	var terminal *terminalPlan
	if wanted, supported := a.terminalSendsDue(key.agent); wanted {
		terminal = &terminalPlan{supported}
	}
	if !finals && !sent && pane == nil && !due && terminal == nil {
		return nil
	}
	squad, _ := a.messageSquad(*target)
	return &conversationPlan{key: *key, squad: squad, finals: finals, sent: sent, messages: messages, pane: pane, heldTimeline: held, heldClosed: a.rowDetails.closed[*key], keptSupported: a.kept.supported, terminal: terminal}
}

// read acquires the plan on the lane: pane output, finals, sends and the
// bodies the messages still need, each request read once.
func (p conversationPlan) read(core *Core, texts *sentTexts) conversationProjection {
	var projection conversationProjection
	call := func(operation string, input *Object) any {
		value, err := core.API(operation, input)
		if err != nil {
			return nil
		}
		return value
	}
	if p.pane != nil {
		observation := p.pane.read(call)
		projection.pane = &observation
	}
	var timeline *timelinePage
	if projection.pane != nil && projection.pane.kind == observationObserved {
		timeline = projection.pane.page.timeline
	} else if p.heldTimeline != nil {
		timeline = p.heldTimeline.timeline
	}
	// A chat that opens shows its page first; the watch reads these a moment later.
	if p.pane != nil && p.heldTimeline != nil && timeline != nil && projection.pane.kind == observationObserved {
		projection.closed = readClosedQuestions(core, p.key, p.heldClosed, timeline.since())
	}
	if p.finals {
		replies, err := p.key.read(core)
		projection.finals, projection.finalsErr, projection.finalsRan = &replies, err, true
	}
	if p.finals || p.sent {
		p.readKept(core, call, &projection)
	}
	if p.terminal != nil {
		supported := p.terminal.supported
		if supported == nil {
			if capabilities := call("capabilities", Obj()); capabilities != nil {
				operations, _ := Arr(Path(capabilities, "operations"))
				supported = ptr(terminalSendsSupported(operations))
				projection.terminalSupported = supported
			}
		}
		if supported != nil && *supported {
			projection.terminalSends, projection.terminalFailure = readTerminalSends(core, p.key.sender, p.key.agent)
			projection.terminalRan = true
		}
	}
	sends := sentKey(p.key)
	if timeline != nil {
		// The committed stream owns inputs and replies, unavailable bodies too.
		for _, message := range p.messages {
			if !message.acquired && needsRequestBody(message.key, timeline) {
				body, err := message.key.read(core)
				projection.bodies = append(projection.bodies, projectedBody{message.key, body, err})
			}
		}
		replies := map[string]messageKey{}
		for _, message := range p.messages {
			if !message.acquired && message.key.kind == exchangeReply {
				replies[message.key.request] = message.key
			}
		}
		if projection.finals != nil && projection.finalsErr == nil {
			for _, reply := range *projection.finals {
				if request, ok := Str(reply.Get("requestId")); ok {
					replies[request] = messageKey{sender: p.key.sender, lead: p.key.agent, squad: p.squad, request: request, kind: exchangeReply}
				}
			}
		}
		for _, entry := range timeline.entries {
			if key, ok := replies[entry.request]; ok && entry.kind == timelineReply && entry.body != nil {
				projection.bodies = append(projection.bodies, projectedBody{key: key, body: entry.body.text})
			}
		}
		switch {
		case timeline.messages:
			projection.sent, projection.sentRan = timeline.sentBy(p.key.sender), p.sent || p.pane != nil
		case p.sent:
			// An older Core's stream holds only delivered prompts; a queued one
			// is still read.
			projection.sent, projection.sentErr = sends.readWith(core, texts, func(request string) bool {
				return slices.ContainsFunc(timeline.entries, func(entry timelineEntry) bool {
					return entry.kind == timelineInputKind && entry.input.request == request
				})
			}, func(request string) (any, *SquadError) { return showRequest(core, request) })
			projection.sentRan = true
		}
		return projection
	}
	type shown struct {
		value any
		err   *SquadError
	}
	documents := map[string]shown{}
	show := func(request string) (any, *SquadError) {
		if held, ok := documents[request]; ok {
			return held.value, held.err
		}
		value, err := showRequest(core, request)
		documents[request] = shown{value, err}
		return value, err
	}
	if p.sent {
		projection.sent, projection.sentErr = sends.readWith(core, texts, func(string) bool { return false }, show)
		projection.sentRan = true
	}
	messages := slices.Clone(p.messages)
	if projection.finals != nil && projection.finalsErr == nil {
		for _, reply := range *projection.finals {
			request, ok := Str(reply.Get("requestId"))
			if !ok {
				continue
			}
			key := messageKey{sender: p.key.sender, lead: p.key.agent, squad: p.squad, request: request, kind: exchangeReply}
			if !slices.ContainsFunc(messages, func(message planMessage) bool { return message.key.sameSource(key) }) {
				var at *uint64
				if value, ok := U64(reply.Get("submittedAtMs")); ok {
					at = &value
				}
				messages = append(messages, planMessage{key: key, atMS: at})
			}
		}
	}
	// Match the visible finals window; questions keep their own bound.
	sort.SliceStable(messages, func(i, j int) bool {
		if optionalLess(messages[i].atMS, messages[j].atMS) || optionalLess(messages[j].atMS, messages[i].atMS) {
			return optionalLess(messages[i].atMS, messages[j].atMS)
		}
		return messages[i].key.request < messages[j].key.request
	})
	slices.Reverse(messages)
	left := rowDetailFinals
	messages = slices.DeleteFunc(messages, func(message planMessage) bool {
		if message.key.kind != exchangeReply {
			return false
		}
		if left == 0 {
			return true
		}
		left--
		return false
	})
	for _, message := range messages {
		if message.acquired {
			continue
		}
		document, err := show(message.key.request)
		var body string
		if err == nil {
			body, err = message.key.body(document)
		}
		projection.bodies = append(projection.bodies, projectedBody{message.key, body, err})
	}
	return projection
}

// applyConversation admits one projection whole, without a paint between parts.
func (a *boardApp) applyConversation(plan conversationPlan, projection conversationProjection) {
	if projection.keptSupported != nil {
		a.kept.supported = projection.keptSupported
	}
	if projection.keptAdd != nil {
		a.kept.addSupport = projection.keptAdd
	}
	if projection.terminalSupported != nil {
		a.terminalSendState.supported = projection.terminalSupported
	}
	if projection.terminalRan {
		if projection.terminalFailure == "" {
			a.terminalSendState.publish(plan.key.agent, projection.terminalSends, nowMS())
		} else {
			a.terminalSendState.failed(plan.key.agent, nowMS())
		}
	}
	if projection.keptRan {
		agent := plan.key.agent
		a.kept.clearForSwitch(&agent)
		a.kept.publish(agent, projection.kept)
	}
	if projection.finalsRan {
		var replies []*Object
		if projection.finals != nil {
			replies = *projection.finals
		}
		a.applyFinals(plan.key, replies, projection.finalsErr)
	}
	if projection.sentRan {
		a.applySent(sentKey(plan.key), projection.sent, projection.sentErr)
	}
	for _, body := range projection.bodies {
		a.applyMessage(body.key, body.body, body.err)
	}
	a.holdClosed(plan.key, projection.closed)
	if plan.pane != nil && projection.pane != nil {
		a.applyAnswerRead(*plan.pane, *projection.pane)
	}
}

// selectedState is the selected read the loop keeps current (refresh.rs
// SelectedRequest): unmanaged without a loop, else the read last requested
// and its revision.
type selectedState struct {
	managed   bool
	requested *conversationPlan
	revision  uint64
	// screenAsked is the live screen read in flight: its session and round.
	screenAsked *[2]any
}

func plansEqual(a, b *conversationPlan) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.key == b.key && a.squad == b.squad && a.finals == b.finals && a.sent == b.sent &&
		slices.EqualFunc(a.messages, b.messages, func(x, y planMessage) bool {
			return x.key == y.key && sameU64(x.atMS, y.atMS) && x.acquired == y.acquired
		}) &&
		(a.pane == nil) == (b.pane == nil) && (a.pane == nil || a.pane.equal(*b.pane)) && a.heldTimeline == b.heldTimeline &&
		sameBool(a.keptSupported, b.keptSupported) && (a.terminal == nil) == (b.terminal == nil) &&
		(a.terminal == nil || sameBool(a.terminal.supported, b.terminal.supported))
}

// selectedJob is the read the painted frame asks for, when it changed: a
// new revision supersedes the last, and a result applies only while its
// plan is still due (board/mod.rs after paint).
func (a *boardApp) selectedJob() (LaneJob, bool) {
	if !a.selected.managed {
		return LaneJob{}, false
	}
	if a.conversation.screenMode {
		// The chat is not shown: none of its reads are made; the screen is
		// read when it is due.
		return a.screenJob()
	}
	var plan *conversationPlan
	if !a.loading {
		plan = a.conversationRead()
	}
	if plansEqual(plan, a.selected.requested) {
		return LaneJob{}, false
	}
	a.selected.revision++
	a.selected.requested = plan
	if plan == nil {
		return LaneJob{}, false
	}
	revision, held, texts := a.selected.revision, *plan, &a.sentTexts
	// Only selected reads touch texts, one at a time on the read lane.
	return LaneJob{slot: selectedSlot, work: func(core *Core) func(a *boardApp) {
		projection := held.read(core, texts)
		return func(a *boardApp) {
			if a.selected.revision == revision && plansEqual(a.conversationRead(), &held) {
				a.selectedDone(held, projection)
			}
		}
	}}, true
}

// selectedDone applies a finished read. With the stream read, a demand that
// comes before the next paint is a new one, also when it asks for the same.
func (a *boardApp) selectedDone(plan conversationPlan, projection conversationProjection) {
	a.applyConversation(plan, projection)
	if plan.pane != nil {
		a.selected.requested = nil
	}
}

// snapshotApplied keeps an in-flight conversation read; any other demand
// is planned again after the next paint.
func (a *boardApp) snapshotApplied() {
	// Pane answers can land or grow without moving the request cursor.
	// Keep the displayed page and its selection until the next read lands.
	for _, session := range a.conversation.sessions {
		session.paneFresh = false
	}
	if a.selected.requested == nil {
		a.selected.revision++
	}
}

// readKept learns Core's kept-reply capability once, then lists the
// agent's kept replies.
func (p conversationPlan) readKept(core *Core, call apiCall, projection *conversationProjection) {
	known := p.keptSupported
	if known == nil {
		if capabilities := call("capabilities", Obj()); capabilities != nil {
			operations, _ := Arr(Path(capabilities, "operations"))
			supported, add := keptCapabilities(operations)
			known, projection.keptAdd = &supported, &add
		}
	}
	if known == nil {
		return
	}
	if p.keptSupported == nil {
		projection.keptSupported = known
	}
	if *known {
		if items, failure := listKept(core, p.key.agent); failure == "" {
			projection.kept, projection.keptRan = items, true
		}
	}
}
