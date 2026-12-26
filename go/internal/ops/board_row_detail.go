package ops

import (
	"slices"
	"sort"
)

// The conversation's message projection over acquired snapshots
// (board/row_detail.rs Detail, Reply, Sent, Capture and the finals, sent
// and body state). Row detail fields join with the detail pane.

// convReply is one message the conversation shows.
type convReply struct {
	from string
	// age is the age when built; a header derives it again from atMS.
	age      string
	atMS     *uint64
	body     string
	key      *messageKey
	acquired bool
	// source: only a successful exact body may carry source-range links.
	source bool
	// closed is set on a question that is answered or withdrawn, and on the
	// person's answer to it.
	closed *closedQuestion
}

// ageAt is the age now, from the settled time when it is known.
func (r convReply) ageAt(clock *frameClock, now uint64) string {
	if r.atMS != nil && *r.atMS > 0 && *r.atMS <= now {
		return clock.age(now, *r.atMS)
	}
	return r.age
}

type captureState int

const (
	capturePending captureState = iota
	captureBound
	captureAnswered
	captureNoAnswer
)

// sendCapture is Core's captured turn for a passthrough send.
type sendCapture struct {
	state      captureState
	responseID *string
	text       string
	truncated  bool
	provider   string
	endedMS    uint64
	boundMS    *uint64
	settledMS  *uint64
}

func (c sendCapture) deliveryFallback() deliveryFeedback {
	if c.state == capturePending || c.state == captureBound {
		return deliveryFeedback{state: feedbackWorking, text: "working…"}
	}
	return deliveryFeedback{state: feedbackDelivered, text: "delivered"}
}

func readCapture(send *Object) *sendCapture {
	if !Equal(send.Get("mode"), "passthrough") {
		return nil
	}
	capture, _ := send.Get("passthrough").(*Object)
	state, ok := Str(capture.Get("state"))
	if !ok {
		return nil
	}
	switch state {
	case "pending":
		return &sendCapture{state: capturePending}
	case "bound":
		return &sendCapture{state: captureBound}
	case "no_answer":
		return &sendCapture{state: captureNoAnswer}
	case "answered":
		answer, _ := capture.Get("answer").(*Object)
		response, okResponse := memberString(answer, "responseId")
		text, okText := Str(answer.Get("text"))
		truncated, okTruncated := Bool(answer.Get("truncated"))
		provider, okProvider := Str(answer.Get("provider"))
		ended, okEnded := U64(answer.Get("endedMs"))
		if !okResponse || !okText || len(text) > 8192 || !okTruncated || !okProvider || !okEnded {
			return nil
		}
		answered := &sendCapture{state: captureAnswered, responseID: response, text: text, truncated: truncated, provider: provider, endedMS: ended}
		if bound, ok := U64(capture.Get("boundAtMs")); ok {
			answered.boundMS = &bound
		}
		if settled, ok := U64(capture.Get("settledAtMs")); ok {
			answered.settledMS = &settled
		}
		return answered
	}
	return nil
}

type keepReplyMark int

const (
	keepPending keepReplyMark = iota + 1
	keepKept
	keepNotKept
	keepRemoved
)

func keepReplyMarkOf(value any) keepReplyMark {
	text, _ := Str(value)
	return map[string]keepReplyMark{"pending": keepPending, "kept": keepKept, "notKept": keepNotKept, "removed": keepRemoved}[text]
}

// restoredSend is one of the viewer's own sends from the request record.
type restoredSend struct {
	request      string
	atMS         uint64
	text         string
	truncated    bool
	capture      *sendCapture
	messageState *deliveryFeedback
	canSendNow   bool
	working      bool
	keepReply    keepReplyMark
}

// waitingMessage is a message from someone else that still waits for delivery.
type waitingMessage struct {
	restoredSend
	// from is the sender's identity, nil when Core recorded none; earlier says
	// that messages older than this one were not read.
	from    *string
	earlier bool
	// unidentified: Core recorded that the sender had no identity, as opposed
	// to one that is not known here.
	unidentified bool
}

// convDetail is what a conversation shows for one row.
type convDetail struct {
	reply *convReply
	// finals are the newest settled finals, oldest first; reply is the last.
	finals  []convReply
	agent   *finalsKey
	sent    []restoredSend
	waiting []waitingMessage
}

// messages need bodies: the finals, else the one reply.
func (d convDetail) messages() []convReply {
	if len(d.finals) > 0 {
		return d.finals
	}
	if d.reply != nil {
		return []convReply{*d.reply}
	}
	return nil
}

type heldBody struct {
	key    messageKey
	text   string
	failed bool
}

type heldFinals struct {
	key     finalsKey
	replies []*Object
}

type heldSent struct {
	key   sentKey
	sends []*Object
}

// rowDetailState holds bodies by exact request identity and each active
// agent's finals and sends.
type rowDetailState struct {
	bodies       []heldBody
	agentFinals  []heldFinals
	finalsFailed []finalsKey
	agentSent    []heldSent
	sentStale    bool
	sourceCursor *uint64
	closed       map[finalsKey]*closedQuestions
}

func (s *rowDetailState) body(key messageKey) (string, bool, bool) {
	for _, held := range s.bodies {
		if held.key == key {
			return held.text, true, held.failed
		}
	}
	return "", false, false
}

func (s *rowDetailState) hasFinals(key finalsKey) bool {
	return slices.ContainsFunc(s.agentFinals, func(held heldFinals) bool { return held.key == key })
}

func (s *rowDetailState) hasSent(key sentKey) bool {
	return slices.ContainsFunc(s.agentSent, func(held heldSent) bool { return held.key == key })
}

func detailAge(at *uint64, now uint64) string {
	if at != nil && *at > 0 && *at <= now {
		return requestAge(now, *at)
	}
	return "–"
}

// targetRow is the selected member's row while the roster holds it.
func (a *boardApp) targetRow(target OpsTarget) *Object {
	snapshot := a.snapshot()
	if snapshot == nil || !snapshot.Roster.contains(target) {
		return nil
	}
	return snapshot.Rows[target]
}

// conversationTarget is the message target whose row has an identity.
func (a *boardApp) conversationTarget() *OpsTarget {
	target := a.messageTarget()
	if target == nil {
		return nil
	}
	if _, ok := Str(a.targetRow(*target).Get("id")); !ok {
		return nil
	}
	return target
}

// messageSquad is a source key's presentation squad, not its dispatch room.
func (a *boardApp) messageSquad(target OpsTarget) (string, bool) {
	if target.Kind != TargetMember {
		return "", false
	}
	row := a.targetRow(target)
	if row == nil {
		return "", false
	}
	if squad, ok := Str(row.Get("squad")); ok {
		return squad, true
	}
	return "Common pool", true
}

// viewerID is the viewer's identity (View.me_id).
func (a *boardApp) viewerID() *string {
	if a.view == nil {
		return nil
	}
	return a.view.meID
}

// conversationDetail is row_detail for a member: its finals with the open
// questions placed by time, its restored sends and whose finals they are.
func (a *boardApp) conversationDetail(target OpsTarget) *convDetail {
	row := a.targetRow(target)
	squad, ok := a.messageSquad(target)
	if row == nil || !ok {
		return nil
	}
	id := target.Identity
	sender := a.viewerID()
	now := nowMS()
	detail := &convDetail{finals: a.detailFinals(row, squad, id, sender, now)}
	var open []convReply
	waiting, _ := Arr(row.Get("waitingOnYou"))
	for _, item := range waiting {
		if request, ok := Str(Path(item, "requestId")); ok {
			if question := a.pendingQuestion(target, &request); question != nil {
				open = append(open, *question)
			}
		}
	}
	settled := a.settledQuestions(target, open)
	place := func(question convReply) {
		at := slices.IndexFunc(detail.finals, func(held convReply) bool { return optionalLess(question.atMS, held.atMS) })
		if at < 0 {
			at = len(detail.finals)
		}
		detail.finals = slices.Insert(detail.finals, at, question)
	}
	sort.SliceStable(open, func(i, j int) bool { return optionalLess(open[i].atMS, open[j].atMS) })
	for _, question := range open {
		place(question)
	}
	if len(detail.finals) > 0 {
		last := detail.finals[len(detail.finals)-1]
		detail.reply = &last
	}
	for _, message := range settled {
		place(message)
	}
	detail.sent, detail.waiting = a.detailSent(id, sender)
	if sender != nil {
		detail.agent = &finalsKey{sender: *sender, agent: id}
	}
	return detail
}

// optionalLess orders Rust Options: None first.
func optionalLess(a, b *uint64) bool {
	return a == nil && b != nil || a != nil && b != nil && *a < *b
}

// detailSent is the viewer's own sends, and the others that still wait.
func (a *boardApp) detailSent(id string, sender *string) ([]restoredSend, []waitingMessage) {
	var sends []restoredSend
	var waiting []waitingMessage
	for _, held := range a.rowDetails.agentSent {
		if sender == nil || held.key.sender != *sender || held.key.agent != id {
			continue
		}
		for _, send := range held.sends {
			request, okRequest := Str(send.Get("requestId"))
			at, okAt := U64(send.Get("preparedAtMs"))
			text, okText := Str(send.Get("text"))
			if !okRequest || !okAt || !okText {
				continue
			}
			truncated, _ := Bool(send.Get("truncated"))
			held := restoredSend{request: request, atMS: at, text: text, truncated: truncated, capture: readCapture(send),
				messageState: messageState(send), canSendNow: canSendNow(send), working: isWorking(send), keepReply: keepReplyMarkOf(send.Get("keepReply"))}
			if other, ok := send.Get("waitingFrom").(*Object); ok {
				message := waitingMessage{restoredSend: held, earlier: other.Get("earlier") == true, unidentified: other.Get("unidentified") == true}
				if from, ok := Str(other.Get("identityId")); ok {
					message.from = &from
				}
				waiting = append(waiting, message)
				continue
			}
			sends = append(sends, held)
		}
	}
	return sends, waiting
}

// detailFinals are the newest settled finals to the viewer's requests,
// oldest first, from the bounded originator and room pages.
func (a *boardApp) detailFinals(row *Object, squad, id string, sender *string, now uint64) []convReply {
	var settled []*Object
	candidates := slices.Clone(a.leads.replies)
	if a.view != nil {
		candidates = append(candidates, a.view.replies...)
	}
	for _, held := range a.rowDetails.agentFinals {
		if sender != nil && held.key.sender == *sender && held.key.agent == id {
			candidates = append(candidates, held.replies...)
		}
	}
	for _, reply := range candidates {
		if !Equal(reply.Get("recipientId"), id) {
			continue
		}
		at := slices.IndexFunc(settled, func(held *Object) bool { return Equal(held.Get("requestId"), reply.Get("requestId")) })
		switch {
		case at < 0:
			settled = append(settled, reply)
		case settled[at].Get("response") == nil:
			// The room page carries a body when it already read one.
			if _, ok := Str(reply.Get("response")); ok {
				settled[at] = reply
			}
		}
	}
	sort.SliceStable(settled, func(i, j int) bool {
		a, okA := U64(settled[i].Get("submittedAtMs"))
		b, okB := U64(settled[j].Get("submittedAtMs"))
		if okA != okB || a != b {
			return !okA && okB || okA && okB && a < b
		}
		x, okX := Str(settled[i].Get("requestId"))
		y, okY := Str(settled[j].Get("requestId"))
		return !okX && okY || okX && okY && x < y
	})
	settled = settled[max(len(settled)-rowDetailFinals, 0):]
	name, ok := Str(row.Get("name"))
	if !ok {
		name = "–"
	}
	replies := make([]convReply, 0, len(settled))
	for _, reply := range settled {
		var key *messageKey
		if request, ok := Str(reply.Get("requestId")); ok && sender != nil {
			key = &messageKey{sender: *sender, lead: id, squad: squad, request: request, kind: exchangeReply}
		}
		body, hasBody := Str(reply.Get("response"))
		failed := false
		if !hasBody && key != nil {
			body, hasBody, failed = a.rowDetails.body(*key)
		}
		_, inline := Str(reply.Get("response"))
		var at *uint64
		if value, ok := U64(reply.Get("submittedAtMs")); ok {
			at = &value
		}
		shown := body
		if !hasBody {
			shown = "(reading reply…)"
		}
		replies = append(replies, convReply{from: name, age: detailAge(at, now), atMS: at, body: shown,
			source: hasBody && (inline || key == nil || !failed), key: key, acquired: hasBody})
	}
	return replies
}

// oldestWaiting is the row's oldest open question.
func oldestWaiting(row *Object) any {
	items, _ := Arr(row.Get("waitingOnYou"))
	var oldest any
	var least uint64
	for _, item := range items {
		at, ok := U64(Path(item, "preparedAtMs"))
		if !ok {
			at = ^uint64(0)
		}
		if oldest == nil || at < least {
			oldest, least = item, at
		}
	}
	return oldest
}

// pendingQuestion is one held question for the conversation and answers.
func (a *boardApp) pendingQuestion(target OpsTarget, request *string) *convReply {
	row := a.targetRow(target)
	if row == nil {
		return nil
	}
	var question any
	if request != nil {
		items, ok := Arr(row.Get("waitingOnYou"))
		if !ok {
			return nil
		}
		for _, item := range items {
			if Equal(Path(item, "requestId"), *request) {
				question = item
				break
			}
		}
	} else {
		question = oldestWaiting(row)
	}
	id, okID := Str(Path(question, "requestId"))
	identity, okIdentity := Str(row.Get("id"))
	if question == nil || !okID || !okIdentity || a.view == nil {
		return nil
	}
	var key *messageKey
	if sender := a.view.meID; sender != nil {
		squad, _ := a.targetSquad(target)
		key = &messageKey{sender: *sender, lead: identity, squad: squad, request: id, kind: exchangeQuestion}
	}
	var body string
	held, failed := false, false
	if key != nil {
		body, held, failed = a.rowDetails.body(*key)
	}
	if !held {
		body = "(question unavailable)"
		if preview, ok := Str(Path(question, "preview")); ok {
			body = preview
		}
	}
	name, ok := Str(row.Get("name"))
	if !ok {
		name = "unknown agent"
	}
	var at *uint64
	if value, ok := U64(Path(question, "preparedAtMs")); ok {
		at = &value
	}
	return &convReply{from: name, age: detailAge(at, nowMS()), atMS: at, body: body, acquired: held, source: held && key != nil && !failed, key: key}
}

// conversationFinals is whose finals the painted conversation shows; only
// that conversation reads an agent's whole run of finals.
func (a *boardApp) conversationFinals() *finalsKey {
	if a.loading || !a.paneOutputEnabled() || !a.scrollVisible(PaneReplies) && !a.notesModal() {
		return nil
	}
	target := a.conversationTarget()
	if target == nil {
		return nil
	}
	if detail := a.conversationDetail(*target); detail != nil {
		return detail.agent
	}
	return nil
}

// paneOutputEnabled: pane output joins the Agents tab's conversation.
func (a *boardApp) paneOutputEnabled() bool {
	return a.snapshot() == nil || a.tab == TabAgents
}

// finalsRead is the conversation's agent until its finals were read once.
func (a *boardApp) finalsRead() *finalsKey {
	key := a.conversationFinals()
	if key == nil || a.rowDetails.hasFinals(*key) {
		return nil
	}
	return key
}

// sentRead is the agent once its finals are in and its sends are not.
func (a *boardApp) sentRead() *sentKey {
	owner := a.conversationFinals()
	if owner == nil {
		return nil
	}
	key := sentKey(*owner)
	if !a.rowDetails.hasFinals(*owner) || !a.rowDetails.sentStale && a.rowDetails.hasSent(key) {
		return nil
	}
	return &key
}

// exchangesRead is how far Core has answered for the shown exchanges.
type exchangesRead int

const (
	exchangesPending exchangesRead = iota
	exchangesObserved
	exchangesFailed
)

func (a *boardApp) exchangesRead(agent *finalsKey) exchangesRead {
	switch {
	case agent != nil && slices.Contains(a.rowDetails.finalsFailed, *agent):
		return exchangesFailed
	case agent != nil && a.rowDetails.hasFinals(*agent):
		return exchangesObserved
	case agent != nil:
		return exchangesPending
	case a.leads.resultsObservedFor(a.viewerID()):
		return exchangesObserved
	case a.leads.resultsFailedFor(a.viewerID()):
		return exchangesFailed
	}
	return exchangesPending
}

func (a *boardApp) applyFinals(key finalsKey, replies []*Object, err *SquadError) {
	if err == nil {
		a.notes.observeAskFinals(key.sender, key.agent, replies)
	}
	if owner := a.conversationFinals(); owner == nil || *owner != key {
		return
	}
	a.rowDetails.agentFinals = slices.DeleteFunc(a.rowDetails.agentFinals, func(held heldFinals) bool { return held.key == key })
	a.rowDetails.finalsFailed = slices.DeleteFunc(a.rowDetails.finalsFailed, func(held finalsKey) bool { return held == key })
	if err != nil {
		a.rowDetails.finalsFailed = append(a.rowDetails.finalsFailed, key)
		replies = nil
	}
	a.rowDetails.agentFinals = append(a.rowDetails.agentFinals, heldFinals{key, replies})
}

func (a *boardApp) applySent(key sentKey, sends []*Object, err *SquadError) {
	if owner := a.conversationFinals(); owner == nil || sentKey(*owner) != key {
		return
	}
	// A history read can see a stored request before its receipt reaches
	// the board: keep the admitted history until the outcome arrives.
	if a.awaitsSendReceipt(key) {
		return
	}
	a.rowDetails.sentStale = false
	if err != nil && a.rowDetails.hasSent(key) {
		return // A failed refresh cannot erase an acquired capture.
	}
	a.rowDetails.agentSent = slices.DeleteFunc(a.rowDetails.agentSent, func(held heldSent) bool { return held.key == key })
	if err != nil {
		sends = nil
	}
	if a.kept.pendingKeepRequests == nil {
		a.kept.pendingKeepRequests, a.kept.notifiedUnkept = map[string]bool{}, map[string]bool{}
	}
	for _, item := range sends {
		request, ok := Str(item.Get("requestId"))
		if !ok {
			continue
		}
		mark := keepReplyMarkOf(item.Get("keepReply"))
		if mark == keepPending {
			a.kept.pendingKeepRequests[request] = true
		}
		sawPending := false
		if mark == keepNotKept {
			held := a.kept.pendingKeepRequests[request]
			delete(a.kept.pendingKeepRequests, request)
			sawPending = held || a.hasOutgoingKeepRequest(request)
		}
		if !sawPending || a.kept.notifiedUnkept[request] {
			continue
		}
		a.kept.notifiedUnkept[request] = true
		reason := "not captured"
		switch {
		case Path(item, "passthrough", "folded") == true:
			reason = "turn folded"
		case Equal(Path(item, "passthrough", "state"), "no_answer"):
			reason = "no answer"
		}
		a.notice = &boardNotice{text: "Reply not kept: " + reason + ".", failed: true}
	}
	a.rowDetails.agentSent = append(a.rowDetails.agentSent, heldSent{key, sends})
}

// applyMessage holds a body for a message an active detail still shows.
func (a *boardApp) applyMessage(key messageKey, body string, err *SquadError) {
	target := a.conversationTarget()
	if a.loading || target == nil {
		return
	}
	detail := a.conversationDetail(*target)
	if detail == nil || !slices.ContainsFunc(detail.messages(), func(reply convReply) bool { return reply.key != nil && *reply.key == key }) {
		return
	}
	a.rowDetails.bodies = slices.DeleteFunc(a.rowDetails.bodies, func(held heldBody) bool { return held.key == key })
	held := heldBody{key: key, text: body}
	if err != nil {
		what := "reply"
		if key.kind == exchangeQuestion {
			what = "question"
		}
		held = heldBody{key: key, text: "(" + what + " unavailable: " + sanitize(err.Error()) + ")", failed: true}
	}
	a.rowDetails.bodies = append(a.rowDetails.bodies, held)
}

// observeCursor is a view read at Core's change cursor (nil: unreadable,
// so it moved). When it moved, the requests behind the shown conversation
// are read again, and the finals of an agent a checklist ask waits on are
// dropped so its answer is read anew. A batched send's countdown is read
// on every refresh.
func (a *boardApp) observeCursor(cursor *uint64) {
	unchanged := cursor != nil && a.rowDetails.sourceCursor != nil && *cursor == *a.rowDetails.sourceCursor
	a.rowDetails.sourceCursor = cursor
	if !unchanged {
		a.rowDetails.agentFinals = slices.DeleteFunc(a.rowDetails.agentFinals, func(held heldFinals) bool {
			return a.notes.awaitingAsk(held.key.sender, held.key.agent)
		})
	}
	if !unchanged || a.shownSendBatched() {
		a.rowDetails.sentStale = true
	}
}

func (a *boardApp) shownSendBatched() bool {
	owner := a.conversationFinals()
	if owner == nil {
		return false
	}
	for _, held := range a.rowDetails.agentSent {
		if held.key == sentKey(*owner) && slices.ContainsFunc(held.sends, func(send *Object) bool {
			state, _ := Str(Path(send, "messageState", "state"))
			return state == "batched"
		}) {
			return true
		}
	}
	return false
}
