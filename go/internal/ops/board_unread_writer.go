package ops

import (
	"maps"
	"slices"
	"strings"
	"time"
)

// The acknowledgment writer (unread/publish.rs, walk.rs): answers seen in
// the reader, marked read, or covered by a legacy watermark are
// acknowledged in Core at their exact revision. The state lives with the
// board; each write runs on the action lane and settles here. A write that
// failed, or whose result is not known, stays pending and is written again:
// Core refuses a revision that a later answer replaced, so repeating it never
// marks that answer read. What is left when a board ends goes to the next one
// (board_unread_kept.go).

// answerBody is an answer as the reader painted it (walk.rs Body).
type answerBody struct {
	actor, member, request string
	kind                   answerKind
	atMS, revision         *uint64
}

func (b answerBody) equal(other answerBody) bool {
	return b.actor == other.actor && b.member == other.member && b.request == other.request && b.kind == other.kind &&
		sameU64(b.atMS, other.atMS) && sameU64(b.revision, other.revision)
}

type walkGoalKind int

const (
	goalLegacy walkGoalKind = iota
	goalMembers
	goalBody
)

// answerWalk pages through the actor's answers toward a goal: legacy
// cutoffs, members marked read, or one older painted body.
type answerWalk struct {
	actor   string
	kind    walkGoalKind
	cutoffs map[string]uint64
	members map[string]bool
	body    answerBody
	before  any
}

func (w answerWalk) sameGoal(other answerWalk) bool {
	return w.actor == other.actor && w.kind == other.kind && maps.Equal(w.cutoffs, other.cutoffs) &&
		maps.Equal(w.members, other.members) && w.body.equal(other.body)
}

type ackKey struct{ actor, request string }

// unreadWriter is the pending acknowledgments and walks.
type unreadWriter struct {
	updates map[ackKey]unreadAnswer
	walks   []answerWalk
	queued  bool
	// failures counts the writes that failed in a row; none starts before
	// retryAt.
	failures int
	retryAt  time.Time
	// halvings makes the batches smaller while Core refuses one for an entry
	// in it, until that entry is alone.
	halvings int
}

const (
	// ackWithin bounds one write, which shares its lane with what the person
	// asks for.
	ackWithin = 5 * time.Second
	// ackFinishWithin bounds the last writes of a board that ends, and the
	// wait for the file that keeps the rest: nobody should notice them.
	ackFinishWithin = 300 * time.Millisecond
)

// settled ends the write in flight; a failed one is repeated after a pause.
func (w *unreadWriter) settled(failed bool, now time.Time) {
	w.queued = false
	if !failed {
		w.failures, w.retryAt = 0, time.Time{}
		return
	}
	pauses := [...]time.Duration{5 * time.Second, 15 * time.Second, time.Minute, 5 * time.Minute}
	w.retryAt = now.Add(pauses[min(w.failures, len(pauses)-1)])
	w.failures++
}

// ackRefused: Core knows the write and will never take it.
func ackRefused(err *SquadError) bool {
	return err != nil && (err.Code == "NAME_NOT_FOUND" || err.Code == "API_INPUT_INVALID")
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func compareAckKeys(a, b ackKey) int {
	if a.actor != b.actor {
		return compareStrings(a.actor, b.actor)
	}
	return compareStrings(a.request, b.request)
}

// seen admits one answer's exact revision.
func (w *unreadWriter) seen(actor string, answer unreadAnswer) {
	if answer.acknowledged {
		return
	}
	if w.updates == nil {
		w.updates = map[ackKey]unreadAnswer{}
	}
	key := ackKey{actor, answer.request}
	if held, ok := w.updates[key]; !ok || answer.revision >= held.revision {
		w.updates[key] = answer
	}
	w.retryAt = time.Time{}
}

// body admits a painted answer: at its revision, or by a walk to it.
func (w *unreadWriter) body(body answerBody) {
	switch {
	case body.revision != nil:
		at := uint64(0)
		if body.atMS != nil {
			at = *body.atMS
		}
		w.seen(body.actor, unreadAnswer{member: body.member, request: body.request, kind: body.kind, answeredAtMS: at, revision: *body.revision})
	case body.atMS != nil:
		w.walk(answerWalk{actor: body.actor, kind: goalBody, body: body})
	}
}

func (w *unreadWriter) markMember(actor, member string, before any) {
	w.walk(answerWalk{actor: actor, kind: goalMembers, members: map[string]bool{member: true}, before: before})
}

// legacy migrates the actor's read watermarks once.
func (w *unreadWriter) legacy(actor string, markers ReadMarkers) {
	walk := answerWalk{actor: actor, kind: goalLegacy, cutoffs: maps.Clone(markers[actor])}
	// Each view offers it again; one that is pending keeps its place and pause.
	if len(walk.cutoffs) > 0 && !slices.ContainsFunc(w.walks, walk.sameGoal) {
		w.walks = append(w.walks, walk)
	}
}

// walk admits what the person read or marked read, before older work.
func (w *unreadWriter) walk(walk answerWalk) {
	if index := slices.IndexFunc(w.walks, walk.sameGoal); index >= 0 {
		// The later start covers the earlier one.
		if held := w.walks[index]; held.kind == goalMembers && cursorBefore(walk.before, held.before) {
			walk.before = held.before
		}
		w.walks = slices.Delete(w.walks, index, index+1)
	}
	w.walks = slices.Insert(w.walks, 0, walk)
	w.retryAt = time.Time{}
}

// cursorBefore: page cursor a is older than b.
func cursorBefore(a, b any) bool {
	key := func(cursor any) (uint64, string) {
		at, _ := U64(Path(cursor, "answeredAtMs"))
		request, _ := Str(Path(cursor, "requestId"))
		return at, request
	}
	atA, requestA := key(a)
	atB, requestB := key(b)
	return atA < atB || atA == atB && requestA < requestB
}

// batch is up to a page of one actor's acknowledgments.
func (w *unreadWriter) batch() (string, []unreadAnswer) {
	keys := slices.SortedFunc(maps.Keys(w.updates), compareAckKeys)
	if len(keys) == 0 {
		return "", nil
	}
	limit := max(1, unreadAnswersLimit>>w.halvings)
	var answers []unreadAnswer
	for _, key := range keys {
		if key.actor == keys[0].actor && len(answers) < limit {
			answers = append(answers, w.updates[key])
		}
	}
	return keys[0].actor, answers
}

// offer is the next write for the action lane: a walk page while no
// acknowledgment waits, else a batch of acknowledgments. It holds back no
// reload or jump: a board that ends keeps what is in flight.
func (w *unreadWriter) offer(now time.Time) (LaneJob, bool) {
	if w.queued || now.Before(w.retryAt) || len(w.updates) == 0 && len(w.walks) == 0 {
		return LaneJob{}, false
	}
	w.queued = true
	actor, answers := w.batch()
	if len(answers) == 0 {
		walk := w.walks[0]
		return LaneJob{result: func(core *Core) BoardEvent {
			completed, next, err := walk.step(core, ackWithin)
			return BoardEvent{apply: func(a *boardApp) { a.walkStepped(walk, completed, next, err) }}
		}}, true
	}
	return LaneJob{result: func(core *Core) BoardEvent {
		completed, err := acknowledgeAnswers(core, actor, answers, ackWithin)
		return BoardEvent{apply: func(a *boardApp) { a.acknowledgmentsWritten(actor, answers, completed, err) }}
	}}, true
}

// acknowledgmentsWritten settles one acknowledgment write. Core refuses a
// batch as a whole for one entry that it cannot read: the others are written
// in smaller batches, and only an entry that is refused alone is given up.
func (a *boardApp) acknowledgmentsWritten(actor string, answers []unreadAnswer, completed *ackCompleted, err *SquadError) {
	w := &a.unread.writer
	failed := err != nil && !ackRefused(err)
	w.settled(failed, time.Now())
	switch {
	case err == nil:
		w.halvings = max(0, w.halvings-1)
	case err.Code == "API_INPUT_INVALID" && len(answers) > 1:
		for w.halvings++; unreadAnswersLimit>>w.halvings >= len(answers); w.halvings++ {
		}
		a.finishedUnread(nil, nil)
		return
	}
	for _, answer := range answers {
		key := ackKey{actor, answer.request}
		if held, ok := w.updates[key]; ok && held.revision == answer.revision && !failed {
			delete(w.updates, key)
		}
	}
	a.finishedUnread(completed, err)
}

// walkStepped settles one walk page and queues its continuation. A failed
// page lets the other walks go first.
func (a *boardApp) walkStepped(walk answerWalk, completed *ackCompleted, next *answerWalk, err *SquadError) {
	w := &a.unread.writer
	// The person may have marked more read meanwhile: that walk covers this one.
	index := slices.IndexFunc(w.walks, func(held answerWalk) bool {
		return held.sameGoal(walk) && !cursorBefore(held.before, walk.before) && !cursorBefore(walk.before, held.before)
	})
	refused := ackRefused(err) && walk.kind != goalLegacy
	w.settled(err != nil && !refused, time.Now())
	if index >= 0 {
		w.walks = slices.Delete(w.walks, index, index+1)
		switch {
		case err != nil && !refused:
			w.walks = append(w.walks, walk)
		case next != nil:
			w.walks = append(w.walks, *next)
		}
	}
	if !refused {
		err = nil
	}
	a.finishedUnread(completed, err)
}

// acknowledgeAnswers writes requests.ack as actor and reads its outcomes.
func acknowledgeAnswers(core *Core, actor string, answers []unreadAnswer, within time.Duration) (*ackCompleted, *SquadError) {
	if len(answers) == 0 {
		return &ackCompleted{actor: actor}, nil
	}
	var items []any
	for _, answer := range answers {
		items = append(items, Obj("requestId", answer.request, "revision", Num(answer.revision)))
	}
	document, err := core.APIWriteWithin("requests.ack", Obj("items", items), actor, within)
	if err != nil {
		return nil, err
	}
	return readAckCompleted(actor, answers, document)
}

func readAckCompleted(actor string, answers []unreadAnswer, document any) (*ackCompleted, *SquadError) {
	items, ok := Arr(Path(document, "items"))
	if !ok || len(items) != len(answers) {
		return nil, newError("SQUAD_ACK_FAILED", "requests.ack returned an incomplete result")
	}
	completed := &ackCompleted{actor: actor}
	for index, answer := range answers {
		item := items[index]
		request, _ := Str(Path(item, "requestId"))
		revision, okRevision := U64(Path(item, "revision"))
		if request != answer.request || !okRevision || revision != answer.revision {
			return nil, newError("SQUAD_ACK_FAILED", "requests.ack returned a different request or revision")
		}
		var outcome ackOutcome
		switch status, _ := Str(Path(item, "status")); status {
		case "acknowledged", "already":
			outcome.kind = ackAcknowledged
		case "notFound":
			outcome.kind = ackNotFound
		case "conflict":
			current, ok := unreadTimestamp(Path(item, "current"))
			if !ok || current <= answer.revision {
				return nil, newError("SQUAD_ACK_FAILED", "requests.ack returned an invalid conflict revision")
			}
			outcome = ackOutcome{kind: ackConflict, current: current}
		default:
			return nil, newError("SQUAD_ACK_FAILED", "requests.ack returned an unknown status")
		}
		completed.items = append(completed.items, ackItem{answer, outcome})
	}
	return completed, nil
}

// step reads one answers page and acknowledges what the goal covers.
func (w answerWalk) step(core *Core, within time.Duration) (*ackCompleted, *answerWalk, *SquadError) {
	walk := w
	if walk.before == nil && walk.kind == goalLegacy {
		config, err := LoadConfig(core)
		var markers ReadMarkers
		if err == nil {
			markers, err = config.ReadMarkers()
		}
		if err != nil {
			return nil, nil, err
		}
		walk.cutoffs = maps.Clone(walk.cutoffs)
		maps.DeleteFunc(walk.cutoffs, func(member string, cutoff uint64) bool { return markers.Get(walk.actor, member) != cutoff })
		if len(walk.cutoffs) == 0 {
			return &ackCompleted{actor: walk.actor}, nil, nil
		}
	}
	input := Obj("originatorId", w.actor, "view", "answers", "limit", Num(unreadAnswersLimit))
	if w.before != nil {
		input.Set("before", w.before)
	}
	document, err := core.APIWithin("requests.list", input, within)
	if err != nil {
		return nil, nil, err
	}
	page := readUnreadPage(walk.actor, document)
	if page == nil {
		return nil, nil, newError("SQUAD_ACK_FAILED", "requests.list returned malformed answer metadata")
	}
	found := false
	var answers []unreadAnswer
	for _, member := range slices.Sorted(maps.Keys(page.replies)) {
		for _, answer := range page.replies[member] {
			eligible := false
			switch walk.kind {
			case goalLegacy:
				cutoff, ok := walk.cutoffs[answer.member]
				eligible = ok && answer.answeredAtMS <= cutoff
			case goalMembers:
				eligible = walk.members[answer.member]
			case goalBody:
				if answer.member == walk.body.member && answer.request == walk.body.request {
					found = true
					eligible = answer.kind == walk.body.kind && walk.body.atMS != nil && answer.answeredAtMS == *walk.body.atMS &&
						(walk.body.revision == nil || *walk.body.revision == answer.revision)
				}
			}
			if eligible && !answer.acknowledged {
				answers = append(answers, answer)
			}
		}
	}
	completed, failure := acknowledgeAnswers(core, walk.actor, answers, within)
	if failure != nil {
		return nil, nil, failure
	}
	next := page.nextBefore
	if found {
		next = nil
	}
	if next != nil {
		if w.before != nil && !cursorBefore(next, w.before) {
			return nil, nil, newError("SQUAD_ACK_FAILED", "Answer continuation did not advance")
		}
		continued := walk
		continued.before = next
		return completed, &continued, nil
	}
	if walk.kind == goalLegacy {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.consumeReadMarkers(walk.actor, walk.cutoffs)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	return completed, nil, nil
}

// unreadSession is the writer and the answer bodies the reader painted.
type unreadSession struct {
	unfocused          bool
	writer             unreadWriter
	local              unreadLocal
	painted, displayed []answerBody
	// readsSinceMS is since when the person reads the chat reads; 0 for none.
	reads        sessionKey
	readsSinceMS uint64
	// recalled holds, per viewer, the kept reads that this board took over
	// until the loop admits them.
	recalled map[string]*keptReads
}

func answerKindOf(kind bodyKind) answerKind {
	if kind == bodyTurn {
		return answerTurn
	}
	return answerFinal
}

// paintedAnswers are the answer bodies on the shown rows: Core bodies by
// their acknowledgment keys, legacy bodies by request and answer time.
func (s *convSession) paintedAnswers(a *boardApp, member string, from, to int) []answerBody {
	if a.view == nil || a.view.meID == nil || s.rendered == nil {
		return nil
	}
	actor := *a.view.meID
	page := a.leads.unreadFor(actor)
	var painted []answerBody
	push := func(body answerBody) {
		if !slices.ContainsFunc(painted, body.equal) {
			painted = append(painted, body)
		}
	}
	rendered := s.rendered
	for row := from; row < to && row < len(rendered.anchorSources); row++ {
		original := rendered.anchorSources[row]
		span := rendered.answerAt(original)
		if span == nil {
			continue
		}
		kind := answerKindOf(span.kind)
		if span.acknowledgements != nil {
			for _, key := range span.acknowledgements {
				if key.identity != actor {
					continue
				}
				if page != nil {
					if answer := page.answer(member, key.request); answer != nil &&
						(answer.revision > key.revision || answer.revision == key.revision && answer.acknowledged) {
						continue
					}
				}
				push(answerBody{actor: actor, member: member, request: key.request, kind: kind, revision: ptr(key.revision)})
			}
			continue
		}
		if span.legacy == nil {
			continue
		}
		request, at := span.legacy.request, span.legacy.at
		if slices.ContainsFunc(painted, func(body answerBody) bool {
			return body.request == request && body.kind == kind && body.atMS != nil && *body.atMS == at
		}) {
			continue
		}
		var revision *uint64
		if page != nil {
			if answer := page.answer(member, request); answer != nil {
				if answer.acknowledged || answer.kind != kind || answer.answeredAtMS != at {
					continue
				}
				revision = ptr(answer.revision)
			}
		}
		push(answerBody{actor: actor, member: member, request: request, kind: kind, atMS: ptr(at), revision: revision})
	}
	return painted
}

// readsChat: the person is at the board, with the keyboard in the open chat.
func (a *boardApp) readsChat() bool {
	if a.unread.unfocused || a.unreadOverlay != nil || a.modalOpen() || a.tab != TabAgents || a.rightTab != RightTalk {
		return false
	}
	pane, ok := a.focusedPane()
	return ok && pane == PaneReplies
}

// unreadDrawn feeds the writer what a drawn frame showed: only the reader
// holding focus marks an answer seen (controller.rs unread_drawn).
func (a *boardApp) unreadDrawn() {
	if open := a.conversation.active; open == nil || a.loading || !a.readsChat() {
		a.unread.readsSinceMS = 0
	} else if a.unread.readsSinceMS == 0 || a.unread.reads != *open {
		a.unread.reads, a.unread.readsSinceMS = *open, a.nowMS
	}
	if a.loading || a.unread.unfocused {
		return
	}
	// The Unread overlay paints answers itself and feeds the writer.
	if a.unreadOverlay != nil {
		if a.help == nil && a.menu == nil && a.confirm == nil {
			a.unreadOverlayDrawn()
		} else {
			a.unread.displayed = nil
		}
		return
	}
	if a.modalOpen() || a.tab != TabAgents {
		return
	}
	if pane, ok := a.focusedPane(); !ok || pane != PaneReplies {
		// Leaving the reader closes the conversation: opening it again
		// admits its answers again.
		a.unread.displayed = nil
		return
	}
	var next []answerBody
	if a.view != nil && a.view.meID != nil {
		for _, body := range a.unread.painted {
			if body.actor == *a.view.meID {
				next = append(next, body)
			}
		}
	}
	for _, seen := range next {
		if !slices.ContainsFunc(a.unread.displayed, seen.equal) {
			a.unread.writer.body(seen)
		}
	}
	a.unread.displayed = next
}

// finishUnread writes what Core has not taken yet, for a short time, and
// keeps the rest for the next board. It returns what was lost, in the
// person's words, or "".
func (a *boardApp) finishUnread(core *Core) string {
	for actor := range a.unread.recalled {
		a.admitKeptReads(actor)
	}
	a.unreadObserved()
	w := &a.unread.writer
	// After a failure the next board tries again: a person who leaves or
	// jumps does not wait for it.
	for deadline := time.Now().Add(ackFinishWithin); len(w.updates) > 0 && w.failures == 0; {
		within := time.Until(deadline)
		if within <= 0 {
			break
		}
		actor, answers := w.batch()
		completed, err := acknowledgeAnswers(core, actor, answers, within)
		a.acknowledgmentsWritten(actor, answers, completed, err)
	}
	var lost []string
	if !a.keepReads() {
		lost = append(lost, "Some messages were not marked as read. They stay unread.")
	}
	if !a.unread.local.finish() {
		lost = append(lost, "Some changes to your unread marks were not saved.")
	}
	return strings.Join(lost, " ")
}
