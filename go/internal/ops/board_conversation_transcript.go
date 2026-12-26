package ops

// Pane output and the transcript's context (board/conversation/transcript.rs).

// loadingDelayMS: pending history shows nothing for 400 ms, then a line.
const loadingDelayMS = 400

// paneOutputRead is the conversation whose pane output is due.
func (a *boardApp) paneOutputRead() *sessionKey {
	if !a.paneOutputEnabled() || !a.scrollVisible(PaneReplies) || a.view == nil {
		return nil
	}
	target := a.conversationTarget()
	if target == nil {
		return nil
	}
	id, _ := Str(a.targetRow(*target).Get("id"))
	if !canonicalIdentity(id) {
		return nil
	}
	key := keyOf(a.view.meID, id)
	if session := a.conversation.sessions[key]; session != nil && session.paneFresh && !session.olderDemand {
		return nil
	}
	return &key
}

// heldConversationTimeline shares the admitted timeline with a read.
func (a *boardApp) heldConversationTimeline(key sessionKey) *recentPage {
	session := a.conversation.sessions[key]
	if session == nil || session.paneOutput.kind != observationObserved || session.paneOutput.page.timeline == nil {
		return nil
	}
	return session.paneOutput.page
}

func (k sessionKey) conversation() conversationKey {
	if !k.hasViewer {
		return conversationKey{agent: k.agent}
	}
	viewer := k.viewer
	return conversationKey{viewer: &viewer, agent: k.agent}
}

func sessionOf(key conversationKey) sessionKey { return keyOf(key.viewer, key.agent) }

func (a *boardApp) paneOutputPlan() *answerRead {
	key := a.paneOutputRead()
	if key == nil {
		return nil
	}
	session := a.conversation.sessions[*key]
	read := &answerRead{key: key.conversation(), messages: true}
	if session != nil {
		if session.paneOutput.kind == observationObserved {
			read.held = session.paneOutput.page
		}
		if session.paneFresh && session.olderDemand && read.held != nil {
			read.before = read.held.cursor()
		}
		read.rebuild = session.paneRebuild
		read.far = nowMS() >= session.far.atMS+farReadMS
	}
	return read
}

// applyAnswerRead admits a pane read still current for its plan.
func (a *boardApp) applyAnswerRead(read answerRead, observation paneObservation) {
	if plan := a.paneOutputPlan(); plan == nil || !plan.equal(read) {
		return
	}
	session := a.conversation.session(sessionOf(read.key))
	failed := observation.kind == observationUnavailable
	failure := answerOK
	switch {
	case failed && read.before != nil:
		failure = answerOlder
	case failed:
		failure = answerLatest
	case read.before == nil && !read.rebuild && session.paneFailure == answerOlder && observation.kind == observationObserved && observation.page.cursor() != nil:
		// Reading new answers did not retry the failed older cursor.
		failure = answerOlder
	}
	changed := !session.paneOutput.equal(observation) || session.paneFailure != failure
	if !failed || session.paneOutput.kind != observationObserved {
		// A prepended page contains history, never a new arrival for Jump.
		if read.before != nil && session.seen != nil && observation.kind == observationObserved && observation.page.timeline != nil && read.held != nil && read.held.timeline != nil {
			entries := observation.page.timeline.entries
			for _, entry := range entries[:max(0, len(entries)-len(read.held.timeline.entries))] {
				session.seen[entry.id] = true
			}
		}
		if changed && read.before == nil && !read.rebuild && observation.kind == observationObserved && session.paneOutput.kind == observationObserved {
			session.splitAppendedUpdates(session.paneOutput.page.timeline, observation.page.timeline)
		}
		session.paneOutput = observation
		session.settleDraft()
	}
	session.paneFailure = failure
	session.paneRebuild = false
	if read.before != nil || failed || session.paneOutput.kind != observationObserved || session.paneOutput.page.cursor() == nil {
		session.olderDemand = false
	}
	session.stale = session.stale || changed
	session.paneFresh = true
	if read.before == nil && !failed && !read.newest {
		if session.far.owed = !read.far; read.far {
			session.far.atMS = nowMS()
		}
	}
	session.inputsRead()
	if view := a.working.views[read.key.agent]; view != nil {
		a.workingDraft(read.key.agent, view) // the next turn's, once this one has its answer
	}
}

// transcriptContext gathers the transcript's acquired metadata; unknown
// times stay unknown.
func (s *convSession) transcriptContext(a *boardApp, row *Object, agent *finalsKey) {
	name, ok := Str(row.Get("name"))
	if !ok {
		name = "unknown agent"
	}
	id, _ := Str(row.Get("id"))
	now := nowMS()
	// Timeline headers report their own age deadlines at rebuild. Walking
	// every retained answer here would repeat that work on every scroll.
	readOnly := s.change != changeCurrent
	if projection := a.composerProjection(); projection == nil || !(projection.key != nil) {
		readOnly = true
	}
	context := transcriptContext{enabled: a.paneOutputEnabled() && canonicalIdentity(id), readOnly: readOnly, name: singleLine(name),
		viewer: a.viewerID(), member: id, reader: "you", exchanges: s.exchanges(a, agent),
		activity: a.notesPresentationOf(id), zone: a.zone()}
	if a.view != nil && a.view.me != nil {
		context.reader = *a.view.me
	}
	for _, reply := range s.finals {
		stamp := ageStamp(reply.ageAt(&a.clock, now))
		if s.change != changeCurrent && s.reply != nil && sameReplySource(*s.reply, reply) {
			if s.change == changeNewOutput {
				stamp += " · new output"
			} else {
				stamp += " · unavailable"
			}
		}
		context.finalAges = append(context.finalAges, stamp)
	}
	told := s.paneOutput.kind == observationObserved && s.paneOutput.page.timeline != nil && s.paneOutput.page.timeline.messages
	for _, send := range s.sent {
		if told {
			break // the headers of the stream report their own ages
		}
		capture := ""
		if send.capture != nil && send.capture.state == captureAnswered {
			capture = a.clock.stamp("", &send.capture.endedMS)
		}
		at := send.atMS
		context.sentAges = append(context.sentAges, a.clock.stamp("", &at)+" / "+capture)
	}
	for _, entry := range s.outgoing {
		at := entry.startedMS
		context.sentAges = append(context.sentAges, a.clock.stamp("", &at))
	}
	if s.paneOutput.kind == observationObserved && s.paneOutput.page.coverage.droppedThroughMS != nil {
		age := ageStamp(a.clock.age(now, *s.paneOutput.page.coverage.droppedThroughMS))
		context.droppedAge = &age
	}
	if !s.context.equal(context) {
		s.context = context
		s.stale = true
	}
}

// holdsContent: something held stands in for the loading placeholder.
func (s *convSession) holdsContent() bool {
	return s.reply != nil || len(s.outgoing) > 0 || len(s.finals) > 0 || len(s.restoredSends()) > 0 || len(s.waiting) > 0 ||
		s.paneOutput.kind == observationObserved && !s.paneOutput.page.empty() || s.timeline() != nil && len(s.timeline().entries) > 0
}

// exchanges: pending history shows nothing for 400 ms, then the loading line.
func (s *convSession) exchanges(a *boardApp, agent *finalsKey) exchangesState {
	switch a.exchangesRead(agent) {
	case exchangesObserved:
		s.pendingSinceMS = nil
		return exchangesKnown
	case exchangesFailed:
		s.pendingSinceMS = nil
		return exchangesUnavailable
	}
	if s.holdsContent() {
		s.pendingSinceMS = nil
		return exchangesPendingQuiet
	}
	now := nowMS()
	if s.pendingSinceMS == nil {
		s.pendingSinceMS = &now
	}
	if now >= *s.pendingSinceMS+loadingDelayMS {
		return exchangesPendingLoading
	}
	a.clock.changesAt(*s.pendingSinceMS + loadingDelayMS)
	return exchangesPendingQuiet
}
