package ops

import (
	"maps"
	"slices"
)

// The acknowledgment writer (unread/publish.rs, walk.rs): answers seen in
// the reader, marked read, or covered by a legacy watermark are
// acknowledged in Core at their exact revision. The state lives with the
// board; each write runs on the action lane and settles here.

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

type ackFailure struct {
	revision uint64
	err      string
}

type walkFailure struct {
	walk answerWalk
	err  string
}

// unreadWriter is the pending acknowledgments and walks.
type unreadWriter struct {
	updates     map[ackKey]unreadAnswer
	ready       bool
	queued      bool
	failures    map[ackKey]ackFailure
	failedWalks []walkFailure
	walks       []answerWalk
}

func (w *unreadWriter) failure() string {
	for _, key := range slices.SortedFunc(maps.Keys(w.failures), func(a, b ackKey) int {
		if a.actor != b.actor {
			return compareStrings(a.actor, b.actor)
		}
		return compareStrings(a.request, b.request)
	}) {
		return w.failures[key].err
	}
	if len(w.failedWalks) > 0 {
		return w.failedWalks[0].err
	}
	return ""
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

// observed clears failures a newer page shows acknowledged.
func (w *unreadWriter) observed(page *unreadPage) {
	for _, answers := range page.replies {
		for _, answer := range answers {
			key := ackKey{page.actor, answer.request}
			if failure, ok := w.failures[key]; ok && answer.acknowledged && failure.revision <= answer.revision {
				delete(w.failures, key)
			}
		}
	}
}

func (w *unreadWriter) recovery() string {
	if len(w.failures) == 0 && len(w.failedWalks) > 0 && w.failedWalks[0].walk.kind == goalLegacy {
		return "Restart the board to retry the read migration."
	}
	return "Reopen the conversation or use Mark read to retry."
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
	w.ready = true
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
		w.walk(answerWalk{actor: body.actor, kind: goalBody, body: body}, true)
	}
}

func (w *unreadWriter) markMember(actor, member string, before any) {
	w.walk(answerWalk{actor: actor, kind: goalMembers, members: map[string]bool{member: true}, before: before}, true)
}

// legacy migrates the actor's read watermarks once.
func (w *unreadWriter) legacy(actor string, markers ReadMarkers) {
	if cutoffs := markers[actor]; len(cutoffs) > 0 {
		w.walk(answerWalk{actor: actor, kind: goalLegacy, cutoffs: maps.Clone(cutoffs)}, false)
	}
}

func (w *unreadWriter) walk(walk answerWalk, retry bool) {
	failed := slices.ContainsFunc(w.failedWalks, func(held walkFailure) bool { return held.walk.sameGoal(walk) })
	if failed && !retry {
		return
	}
	w.failedWalks = slices.DeleteFunc(w.failedWalks, func(held walkFailure) bool { return held.walk.sameGoal(walk) })
	if !slices.ContainsFunc(w.walks, func(held answerWalk) bool { return held.sameGoal(walk) }) {
		w.walks = append(w.walks, walk)
		w.ready = true
	}
}

// offer is the next write for the action lane: a walk page while no
// acknowledgment waits, else up to a page of one actor's acknowledgments.
func (w *unreadWriter) offer() (LaneJob, bool) {
	if !w.ready || w.queued || len(w.updates) == 0 && len(w.walks) == 0 {
		return LaneJob{}, false
	}
	w.queued, w.ready = true, false
	if len(w.updates) == 0 {
		walk := w.walks[0]
		return LaneJob{work: func(core *Core) func(a *boardApp) {
			completed, next, err := walk.step(core)
			return func(a *boardApp) { a.walkStepped(walk, completed, next, err) }
		}}, true
	}
	keys := slices.SortedFunc(maps.Keys(w.updates), func(a, b ackKey) int {
		if a.actor != b.actor {
			return compareStrings(a.actor, b.actor)
		}
		return compareStrings(a.request, b.request)
	})
	actor := keys[0].actor
	var answers []unreadAnswer
	for _, key := range keys {
		if key.actor == actor && len(answers) < unreadAnswersLimit {
			answers = append(answers, w.updates[key])
		}
	}
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		completed, err := acknowledgeAnswers(core, actor, answers)
		return func(a *boardApp) { a.acknowledgmentsWritten(actor, answers, completed, err) }
	}}, true
}

// acknowledgmentsWritten settles one acknowledgment write.
func (a *boardApp) acknowledgmentsWritten(actor string, answers []unreadAnswer, completed *ackCompleted, err string) {
	w := &a.unread.writer
	w.queued = false
	for _, answer := range answers {
		key := ackKey{actor, answer.request}
		if err != "" {
			if w.failures == nil {
				w.failures = map[ackKey]ackFailure{}
			}
			w.failures[key] = ackFailure{answer.revision, err}
		} else {
			delete(w.failures, key)
		}
		if held, ok := w.updates[key]; ok && held.revision == answer.revision {
			delete(w.updates, key)
		}
	}
	w.ready = w.ready || len(w.updates) > 0 || len(w.walks) > 0
	a.finishedUnread(completed, err)
}

// walkStepped settles one walk page and queues its continuation.
func (a *boardApp) walkStepped(walk answerWalk, completed *ackCompleted, next *answerWalk, err string) {
	w := &a.unread.writer
	w.queued = false
	if len(w.walks) > 0 && w.walks[0].sameGoal(walk) {
		w.walks = w.walks[1:]
	}
	if err != "" {
		w.failedWalks = append(w.failedWalks, walkFailure{walk, err})
	} else {
		for _, item := range completed.items {
			key := ackKey{completed.actor, item.answer.request}
			if failure, ok := w.failures[key]; ok && item.outcome.kind == ackAcknowledged && failure.revision <= item.answer.revision {
				delete(w.failures, key)
			}
		}
		w.failedWalks = slices.DeleteFunc(w.failedWalks, func(held walkFailure) bool { return held.walk.sameGoal(walk) })
		if next != nil {
			w.walks = append(w.walks, *next)
		}
	}
	w.ready = w.ready || len(w.updates) > 0 || len(w.walks) > 0
	a.finishedUnread(completed, err)
}

// acknowledgeAnswers writes requests.ack as actor and reads its outcomes.
func acknowledgeAnswers(core *Core, actor string, answers []unreadAnswer) (*ackCompleted, string) {
	if len(answers) == 0 {
		return &ackCompleted{actor: actor}, ""
	}
	var items []any
	for _, answer := range answers {
		items = append(items, Obj("requestId", answer.request, "revision", Num(answer.revision)))
	}
	document, err := core.APIWrite("requests.ack", Obj("items", items), actor)
	if err != nil {
		return nil, err.Error()
	}
	return readAckCompleted(actor, answers, document)
}

func readAckCompleted(actor string, answers []unreadAnswer, document any) (*ackCompleted, string) {
	items, ok := Arr(Path(document, "items"))
	if !ok || len(items) != len(answers) {
		return nil, "requests.ack returned an incomplete result"
	}
	completed := &ackCompleted{actor: actor}
	for index, answer := range answers {
		item := items[index]
		request, _ := Str(Path(item, "requestId"))
		revision, okRevision := U64(Path(item, "revision"))
		if request != answer.request || !okRevision || revision != answer.revision {
			return nil, "requests.ack returned a different request or revision"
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
				return nil, "requests.ack returned an invalid conflict revision"
			}
			outcome = ackOutcome{kind: ackConflict, current: current}
		default:
			return nil, "requests.ack returned an unknown status"
		}
		completed.items = append(completed.items, ackItem{answer, outcome})
	}
	return completed, ""
}

// step reads one answers page and acknowledges what the goal covers.
func (w answerWalk) step(core *Core) (*ackCompleted, *answerWalk, string) {
	walk := w
	if walk.before == nil && walk.kind == goalLegacy {
		config, err := LoadConfig(core)
		var markers ReadMarkers
		if err == nil {
			markers, err = config.ReadMarkers()
		}
		if err != nil {
			return nil, nil, err.Error()
		}
		walk.cutoffs = maps.Clone(walk.cutoffs)
		maps.DeleteFunc(walk.cutoffs, func(member string, cutoff uint64) bool { return markers.Get(walk.actor, member) != cutoff })
		if len(walk.cutoffs) == 0 {
			return &ackCompleted{actor: walk.actor}, nil, ""
		}
	}
	input := Obj("originatorId", w.actor, "view", "answers", "limit", Num(unreadAnswersLimit))
	if w.before != nil {
		input.Set("before", w.before)
	}
	document, err := core.API("requests.list", input)
	if err != nil {
		return nil, nil, err.Error()
	}
	page := readUnreadPage(walk.actor, document)
	if page == nil {
		return nil, nil, "requests.list returned malformed answer metadata"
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
	completed, failure := acknowledgeAnswers(core, walk.actor, answers)
	if failure != "" {
		return nil, nil, failure
	}
	next := page.nextBefore
	if found {
		next = nil
	}
	if next != nil {
		if w.before != nil {
			key := func(cursor any) (uint64, string) {
				at, _ := U64(Path(cursor, "answeredAtMs"))
				request, _ := Str(Path(cursor, "requestId"))
				return at, request
			}
			nextAt, nextRequest := key(next)
			beforeAt, beforeRequest := key(w.before)
			if nextAt > beforeAt || nextAt == beforeAt && nextRequest >= beforeRequest {
				return nil, nil, "Answer continuation did not advance"
			}
		}
		continued := walk
		continued.before = next
		return completed, &continued, ""
	}
	if walk.kind == goalLegacy {
		config, err := LoadConfig(core)
		if err == nil {
			err = config.consumeReadMarkers(walk.actor, walk.cutoffs)
		}
		if err != nil {
			return nil, nil, err.Error()
		}
	}
	return completed, nil, ""
}

// unreadSession is the writer and the answer bodies the reader painted.
type unreadSession struct {
	writer             unreadWriter
	local              unreadLocal
	painted, displayed []answerBody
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
		index := slices.IndexFunc(rendered.timelineSpans, func(span bodySpan) bool { return original >= span.start && original < span.end })
		if index < 0 {
			continue
		}
		span := rendered.timelineSpans[index]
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

// unreadDrawn feeds the writer what a drawn frame showed: only the reader
// holding focus marks an answer seen (controller.rs unread_drawn).
func (a *boardApp) unreadDrawn() {
	if a.loading {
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
		// Leaving the reader closes the conversation: opening it again is
		// the explicit retry that "Reopen the conversation" promises.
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

func (a *boardApp) finishUnread(core *Core) *SquadError {
	a.unreadObserved()
	w := &a.unread.writer
	w.queued = false
	failure := ""
	for w.ready && len(w.updates) > 0 && failure == "" {
		before := len(w.updates)
		job, ok := w.offer()
		if !ok || job.work == nil {
			break
		}
		job.work(core)(a)
		if len(w.updates) >= before {
			break
		}
		if held := w.failure(); held != "" {
			failure = held
		}
	}
	if failure == "" {
		failure = w.failure()
	}
	var problem *SquadError
	if failure != "" {
		problem = newError("SQUAD_ACK_FAILED", "Unread update failed: "+failure+" "+w.recovery())
	}
	local := &a.unread.local
	for {
		id, changes, ok := local.offer(nil)
		if !ok {
			break
		}
		marks, err := publishMarks(id, changes)
		local.settle(id, changes, marks, err)
	}
	for _, id := range slices.Sorted(maps.Keys(local.viewers)) {
		if cause := local.viewers[id].failed; cause != "" && problem == nil {
			// Native reports it as a terminal failure (board/mod.rs failed).
			problem = newError("SQUAD_TERMINAL_FAILED", "The board could not use the terminal: Local unread update failed: "+cause+" "+localUnreadText)
		}
	}
	return problem
}
