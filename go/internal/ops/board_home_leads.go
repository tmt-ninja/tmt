package ops

import (
	"slices"
	"sort"
	"unicode/utf8"
)

// Latest exchanges, shared by conversation placements (board/home_leads.rs):
// submitted replies come from the originator results view. The HOME lead
// roster joins with the HOME view.

const leadsLimit = 50

// exchangeKind is who spoke last: the agent asked, you asked, or it replied.
type exchangeKind int

const (
	exchangeQuestion exchangeKind = iota
	exchangeAsked
	exchangeReply
)

// finalsKey is one agent's settled finals to one viewer.
type finalsKey struct{ sender, agent string }

// rowDetailFinals is how many settled finals a conversation holds per agent.
const rowDetailFinals = 8

// read is the newest settled finals by this agent to this viewer, as the
// rows the windows produce; any failure means no more than the windows show.
func (k finalsKey) read(core *Core) ([]*Object, *SquadError) {
	document, err := core.API("requests.list", Obj("originatorId", k.sender, "recipientId", k.agent, "view", "results", "limit", Num(rowDetailFinals)))
	if err != nil {
		return nil, err
	}
	items, err := requestsPage(document)
	if err != nil {
		return nil, err
	}
	var replies []*Object
	collectReplies(&replies, items, k.sender)
	return slices.DeleteFunc(replies, func(reply *Object) bool { return !Equal(reply.Get("recipientId"), k.agent) }), nil
}

const (
	// sentRestored own sends to one agent are restored, newest first.
	sentRestored = 20
	// sentShows full prompts are read per refresh, newest first.
	sentShows = 5
	sentPage  = 50
	// sentPreview is where Core cuts a preview, in characters; a shorter
	// preview is the whole prompt.
	sentPreview    = 160
	sentCacheItems = 256
	sentCacheBytes = 2 * 1024 * 1024
)

// sentTexts are prompts already read by request: a text, or nil for a
// prompt that is gone. A prepared prompt never changes.
type sentTexts struct {
	known map[string]*string
	bytes int
}

func (t *sentTexts) remember(request string, text *string) {
	if t.known == nil || len(t.known) >= sentCacheItems || t.bytes >= sentCacheBytes {
		*t = sentTexts{known: map[string]*string{}}
	}
	if text != nil {
		t.bytes += len(*text)
	}
	t.known[request] = text
}

// sentKey is one agent's durable requests from this viewer.
type sentKey struct{ sender, agent string }

// readWith is what the committed conversation cannot hold: the newest own
// sends as {requestId, preparedAtMs, truncated, text}, oldest first, then the
// messages of others that still wait for delivery (waitingFrom). It takes one
// list, then for own sends at most sentShows full prompts that their preview
// cuts, the cache lacks and streamed does not hold. A cut
// preview still waiting for its prompt ends in "…"; truncated is only for a
// prompt Core no longer retains.
func (k sentKey) readWith(core *Core, texts *sentTexts, streamed func(string) bool, show func(string) (any, *SquadError)) ([]*Object, *SquadError) {
	document, err := core.API("requests.list", Obj("recipientId", k.agent, "limit", Num(sentPage)))
	if err != nil {
		return nil, err
	}
	items, err := requestsPage(document)
	if err != nil {
		return nil, err
	}
	var own, others []*Object
	for _, item := range items {
		_, prepared := U64(item.Get("preparedAtMs"))
		switch {
		case !Equal(item.Get("kind"), "request") || !Equal(item.Get("recipientId"), k.agent) || !prepared:
		case Equal(Path(item, "sender", "identityId"), k.sender):
			own = append(own, item)
		case waitsForDelivery(item):
			others = append(others, item)
		}
	}
	oldestFirst := func(items []*Object) {
		sort.SliceStable(items, func(i, j int) bool {
			a, _ := U64(items[i].Get("preparedAtMs"))
			b, _ := U64(items[j].Get("preparedAtMs"))
			return a < b
		})
	}
	oldestFirst(own)
	oldestFirst(others)
	kept := own[max(len(own)-sentRestored, 0):]
	budget := sentShows
	for index := len(kept) - 1; index >= 0 && budget > 0; index-- {
		request, _ := Str(kept[index].Get("requestId"))
		if _, held := texts.known[request]; held || wholePreview(kept[index]) || streamed(request) {
			continue
		}
		budget--
		if detail, err := show(request); err == nil {
			var full *string
			if Equal(Path(detail, "prompt", "status"), "retained") {
				if text, ok := Str(Path(detail, "prompt", "message")); ok {
					full = &text
				}
			}
			texts.remember(request, full)
		}
	}
	var sends []*Object
	for _, item := range kept {
		request, _ := Str(item.Get("requestId"))
		full, read := texts.known[request]
		text, retained := Str(item.Get("preview"))
		switch {
		case full != nil:
			text = *full
		case retained && !wholePreview(item):
			text += "…"
		}
		send := Obj("requestId", request, "preparedAtMs", item.Get("preparedAtMs"), "truncated", full == nil && (read || !retained), "text", text)
		if _, ok := item.Get("messageState").(*Object); ok {
			send.Set("messageState", item.Get("messageState"))
		}
		if Equal(item.Get("mode"), "passthrough") {
			send.Set("mode", item.Get("mode"))
			send.Set("passthrough", item.Get("passthrough"))
		}
		sends = append(sends, send)
	}
	_, pageCut := Path(document, "nextBefore").(*Object)
	for index, item := range others {
		sends = append(sends, waitingFrom(item, pageCut && index == 0))
	}
	return sends, nil
}

// waitsForDelivery: nothing of this message reached the agent yet, and it can
// still go. Any later state is the committed conversation's to show.
func waitsForDelivery(item *Object) bool {
	label := messageState(item)
	return label != nil && (label.state == feedbackSent || label.state == feedbackBatched || label.state == feedbackWaiting)
}

// waitingFrom is another sender's message that still waits. Its text is the
// list's preview; earlier says that the list ended before older messages.
func waitingFrom(item *Object, earlier bool) *Object {
	text, retained := Str(item.Get("preview"))
	if retained && !wholePreview(item) {
		text += "…"
	}
	return Obj("requestId", item.Get("requestId"), "preparedAtMs", item.Get("preparedAtMs"), "truncated", !retained, "text", text,
		"messageState", item.Get("messageState"), "waitingFrom", Obj("identityId", Path(item, "sender", "identityId"), "unidentified", Equal(Path(item, "sender", "kind"), "unknown"), "earlier", earlier))
}

// wholePreview: Core cut nothing from this item's prompt.
func wholePreview(item *Object) bool {
	preview, ok := Str(item.Get("preview"))
	return ok && utf8.RuneCountInString(preview) < sentPreview
}

// messageKey anchors a body read to the viewer, the agent and the exchange.
type messageKey struct {
	sender, lead, squad, request string
	kind                         exchangeKind
}

// sameSource: a squad is presentation context, not provenance.
func (k messageKey) sameSource(other messageKey) bool {
	return k.sender == other.sender && k.lead == other.lead && k.request == other.request && k.kind == other.kind
}

func (k messageKey) read(core *Core) (string, *SquadError) {
	detail, err := showRequest(core, k.request)
	if err != nil {
		return "", err
	}
	return k.body(detail)
}

// body is the exact retained bytes: source ranges need them.
func (k messageKey) body(detail any) (string, *SquadError) {
	from, to := k.sender, k.lead
	if k.kind == exchangeQuestion {
		from, to = k.lead, k.sender
	}
	if !Equal(Path(detail, "requestId"), k.request) || !Equal(Path(detail, "sender", "identityId"), from) ||
		!Equal(Path(detail, "recipientId"), to) || !Equal(Path(detail, "kind"), "request") {
		return "", newError("SQUAD_CORE_UNAVAILABLE", "The request no longer matches this lead exchange.")
	}
	part, field := Path(detail, "prompt"), "message"
	if k.kind == exchangeReply {
		part, field = Path(detail, "final"), "response"
	}
	switch status, _ := Str(Path(part, "status")); status {
	case "retained":
		if text, ok := Str(Path(part, field)); ok {
			return text, nil
		}
		return "", newError("SQUAD_CORE_UNAVAILABLE", "The retained message body is unavailable.")
	case "expired":
		return "", newError("SQUAD_RESPONSE_UNAVAILABLE", "The message expired.")
	case "not_submitted":
		return "", newError("SQUAD_RESPONSE_UNAVAILABLE", "The reply has not been submitted.")
	}
	return "", newError("SQUAD_RESPONSE_UNAVAILABLE", "The message is unavailable.")
}

// leadsRead is one originator results read (home_leads.rs Read, without
// the HOME lead histories).
type leadsRead struct {
	sender  *string
	replies []*Object
	// unread is the sender's answers page; nil leaves the held one.
	unread  *unreadPage
	failure *string
	calls   int
}

// readLeadResults reads the viewer's originator results page.
func readLeadResults(core *Core, sender *string) leadsRead {
	return readLeadPages(func(input *Object) (any, *SquadError) { return core.API("requests.list", input) }, sender)
}

// readLeadPages is readLeadResults over one requests.list reader.
func readLeadPages(list func(*Object) (any, *SquadError), sender *string) leadsRead {
	read := leadsRead{sender: sender}
	if sender == nil {
		return read
	}
	read.calls++
	document, err := list(Obj("originatorId", *sender, "view", "results", "limit", Num(leadsLimit)))
	var results []*Object
	if err == nil {
		results, err = requestsPage(document)
	}
	if err != nil {
		text := err.Error()
		read.failure = &text
	}
	// What answered the sender's messages, finals and captured turns alike,
	// for the unread counts.
	read.calls++
	if answers, err := list(Obj("originatorId", *sender, "view", "answers", "limit", Num(unreadAnswersLimit))); err == nil {
		read.unread = readUnreadPage(*sender, answers)
	}
	collectReplies(&read.replies, results, *sender)
	sort.SliceStable(read.replies, func(i, j int) bool {
		a, okA := U64(read.replies[i].Get("submittedAtMs"))
		b, okB := U64(read.replies[j].Get("submittedAtMs"))
		return okA && (!okB || a > b)
	})
	return read
}

// leadsState holds the originator page for one viewer.
type leadsState struct {
	sender          *string
	resultsObserved bool
	// replies are bounded result metadata from the originator read.
	replies []*Object
	unread  *unreadPage
	failure *string
}

// unreadFor is the answers page of exactly this actor.
func (s *leadsState) unreadFor(actor string) *unreadPage {
	if s.sender == nil || *s.sender != actor || s.unread == nil || s.unread.actor != actor {
		return nil
	}
	return s.unread
}

func (s *leadsState) resultsObservedFor(sender *string) bool {
	return sender != nil && sameOptional(s.sender, sender) && s.resultsObserved && s.failure == nil
}

func (s *leadsState) resultsFailedFor(sender *string) bool {
	return sender != nil && sameOptional(s.sender, sender) && s.failure != nil
}

func (s *leadsState) setSender(sender *string) {
	if !sameOptional(s.sender, sender) {
		*s = leadsState{sender: sender}
	}
}

func (s *leadsState) replace(read leadsRead) {
	if !sameOptional(s.sender, read.sender) {
		return
	}
	if s.sender != nil && read.calls > 0 && read.failure == nil {
		s.resultsObserved = true
	}
	if read.unread != nil {
		read.unread.retainAcknowledged(s.unread)
		s.unread = read.unread
	}
	if read.failure == nil {
		s.replies = read.replies
	}
	s.failure = read.failure
}

// collectReplies keeps reply identities from acquired pages, never bodies.
func collectReplies(replies *[]*Object, items []*Object, sender string) {
	for _, item := range items {
		status, _ := Str(Path(item, "final", "status"))
		if !Equal(item.Get("kind"), "request") || !Equal(Path(item, "sender", "identityId"), sender) ||
			status != "retained" && status != "expired" && status != "unavailable" ||
			slices.ContainsFunc(*replies, func(reply *Object) bool { return Equal(reply.Get("requestId"), item.Get("requestId")) }) {
			continue
		}
		*replies = append(*replies, Obj("requestId", item.Get("requestId"), "recipientId", item.Get("recipientId"),
			"submittedAtMs", Path(item, "final", "submittedAtMs"), "status", Path(item, "final", "status")))
	}
}

func requestsPage(value any) ([]*Object, *SquadError) {
	items, ok := Arr(Path(value, "items"))
	if !ok {
		return nil, newError("SQUAD_CORE_UNAVAILABLE", "requests.list returned no items array.")
	}
	page := make([]*Object, 0, len(items))
	for _, item := range items {
		object, _ := item.(*Object)
		page = append(page, object)
	}
	return page, nil
}

// leadsJob reads the viewer's originator results and answers once per
// arrived view; the result applies only for the same viewer.
func (a *boardApp) leadsJob() (LaneJob, bool) {
	if !a.leadsDue || a.view == nil {
		return LaneJob{}, false
	}
	a.leadsDue = false
	sender := a.view.meID
	a.leads.setSender(sender)
	if sender == nil {
		return LaneJob{}, false
	}
	held := *sender
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		read := readLeadResults(core, &held)
		return func(a *boardApp) {
			a.leads.replace(read)
			a.unreadObserved()
		}
	}}, true
}
