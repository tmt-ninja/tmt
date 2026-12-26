package ops

import "time"

// The open chat between two refreshes of the board: Core's change cursor is
// looked at once a second, and only when it moved the chat's newest page is
// read again (#9365), with what its agent asks the person (#9444).

const chatWatchEvery = time.Second

// watchSlot keeps the job out of the lane's memo; a job is never replaced,
// because the next one starts only after it.
const watchSlot = "chat-watch"

type chatWatch struct {
	key sessionKey
	// cursor is Core's at the last page read for key; nil before the first.
	cursor  *uint64
	reading bool
	next    time.Time
	// questions are the looks at open questions that no refresh began after.
	questions map[finalsKey]openQuestions
}

// openQuestions is what one agent waits for the person to answer.
type openQuestions struct {
	items []any
	read  time.Time
}

// showQuestions puts one look into the agent's rows: the chat and the mark
// in the list read them there.
func (a *boardApp) showQuestions(key finalsKey, look openQuestions) {
	snapshot, viewer := a.snapshot(), a.viewerID()
	if snapshot == nil || viewer == nil || *viewer != key.sender || !a.view.home.inboxWhole || !look.read.After(a.view.began) {
		return
	}
	if a.watch.questions == nil {
		a.watch.questions = map[finalsKey]openQuestions{}
	}
	a.watch.questions[key] = look
	for target, row := range snapshot.Rows {
		// A row outside a squad has no questions, and gets none here.
		if target.Kind != TargetMember || target.Identity != key.agent || !row.Has("waitingOnYou") || Equal(row.Get("waitingOnYou"), look.items) {
			continue
		}
		snapshot.Rows[target] = row.Clone().Set("waitingOnYou", look.items)
	}
}

// keepNewerQuestions: a refresh that began before a look does not undo it.
func (a *boardApp) keepNewerQuestions() {
	held := a.watch.questions
	a.watch.questions = nil
	for key, look := range held {
		a.showQuestions(key, look)
	}
}

// watchedChat is the plan that reads the newest page of the chat on the
// screen; nil while there is none, or while a read of it is due or on its way.
func (a *boardApp) watchedChat() *conversationPlan {
	if !a.selected.managed || a.loading || a.conversation.screenMode || !a.scrollVisible(PaneReplies) ||
		a.selected.requested != nil && a.selected.requested.pane != nil {
		return nil
	}
	key, target := a.conversationFinals(), a.conversationTarget()
	if key == nil || target == nil {
		return nil
	}
	open := keyOf(&key.sender, key.agent)
	session, held := a.conversation.sessions[open], a.heldConversationTimeline(open)
	if held == nil || !session.paneFresh || session.olderDemand || session.paneRebuild {
		return nil
	}
	plan := &conversationPlan{key: *key, heldTimeline: held, heldClosed: a.rowDetails.closed[*key], pane: &answerRead{key: open.conversation(), held: held, messages: true, newest: true}}
	plan.squad, _ = a.messageSquad(*target)
	for _, reply := range a.conversationDetail(*target).messages() {
		if reply.key != nil {
			plan.messages = append(plan.messages, planMessage{key: *reply.key, atMS: reply.atMS, acquired: reply.acquired})
		}
	}
	return plan
}

// WatchJob looks for news in the open chat once a second, one look at a time.
func (b *BoardSession) WatchJob(now time.Time) (LaneJob, bool) { return b.app.watchJob(now) }

func (a *boardApp) watchJob(now time.Time) (LaneJob, bool) {
	w := &a.watch
	if w.reading || now.Before(w.next) {
		return LaneJob{}, false
	}
	plan := a.watchedChat()
	if plan == nil {
		return LaneJob{}, false
	}
	key := sessionOf(plan.pane.key)
	if w.key != key {
		w.key, w.cursor = key, nil
	}
	// In steps from the last time: the loop ticks once a second, and a tick
	// that comes a moment early must not cost a whole second.
	if w.next = w.next.Add(chatWatchEvery); !w.next.After(now) {
		w.next = now.Add(chatWatchEvery)
	}
	w.reading = true
	known, texts := w.cursor, &a.sentTexts
	var asked any
	if a.view.home.inboxWhole {
		asked = a.targetRow(*a.conversationTarget()).Get("waitingOnYou")
	}
	return LaneJob{slot: watchSlot, result: func(core *Core) BoardEvent {
		// The cursor is read first: a change during the read is seen next time.
		cursor := changeCursor(core)
		if cursor != nil && sameU64(cursor, known) && plan.heldClosed.waits(time.Now()) {
			closed := plan.heldClosed.readTexts(core, time.Now())
			return BoardEvent{unchanged: closed.equal(plan.heldClosed), apply: func(a *boardApp) {
				a.watch.reading = false
				a.holdClosed(plan.key, closed)
			}}
		}
		if cursor == nil || sameU64(cursor, known) {
			return BoardEvent{unchanged: true, apply: func(a *boardApp) { a.watch.reading = false }}
		}
		var questions *openQuestions
		if asked != nil {
			look := openQuestions{items: []any{}, read: time.Now()}
			// Older ones may hide the newest of more than a window holds.
			if inbox, err := inboxOf(core, plan.key.sender, &plan.key.agent); err == nil && inbox.Complete {
				if items := waitingOnYou(inbox)[plan.key.agent]; items != nil {
					look.items = items
				}
				questions = &look
			}
		}
		projection := plan.read(core, texts)
		page := projection.pane
		same := (questions == nil || Equal(asked, questions.items)) && (projection.closed == nil || projection.closed.equal(plan.heldClosed))
		return BoardEvent{unchanged: same && (page.kind != observationObserved || page.page == plan.heldTimeline), apply: func(a *boardApp) {
			a.watch.reading = false
			if questions != nil {
				a.showQuestions(plan.key, *questions)
			}
			a.holdClosed(plan.key, projection.closed)
			session := a.conversation.sessions[key]
			// A failed look says nothing: the refresh reads the chat too.
			if page.kind != observationObserved || session == nil || a.heldConversationTimeline(key) != plan.heldTimeline {
				return
			}
			a.watch.cursor = cursor
			if page.page == plan.heldTimeline {
				return
			}
			current := a.watchedChat()
			if current == nil || !current.pane.equal(*plan.pane) {
				a.watch.cursor = known // the chat's own read brings it
				return
			}
			session.paneFresh = false // this read is the one that is due
			a.applyConversation(*plan, projection)
		}}
	}}, true
}
