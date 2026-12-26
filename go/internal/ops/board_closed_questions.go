package ops

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// What an agent asked the person, once Core says that it is answered or
// withdrawn: it stands in the chat at its own time (#9485). An open question
// comes with waitingOnYou of the agent's row.

const (
	closedPage = 50
	// closedPages bounds what one read of the chat asks for.
	closedPages = 4
	// closedTexts bounds how many questions one look reads in full, and
	// closedRetry is how long one that could not be read is left alone.
	closedTexts = 20
	closedRetry = 30 * time.Second
)

type closedQuestion struct {
	request string
	text    string
	atMS    uint64
	// withdrawn, or else answered; closedMS is when.
	withdrawn bool
	closedMS  uint64
	// answer is nil when Core no longer keeps it.
	answer *string
}

// closedQuestions are those as far back as the chat was read. They never
// change, so each one is read once.
type closedQuestions struct {
	items []closedQuestion // newest first
	// unread are those that Core listed and whose text is still to be read,
	// newest first: the next looks at the chat take them.
	unread []unreadQuestion
	// others are requests that are read and are no closed question.
	others map[string]bool
	// newest and oldest bound the exchanges that were looked at.
	newest, oldest uint64
}

type unreadQuestion struct {
	closedQuestion
	// after is when it may be asked for again, once it could not be read.
	after time.Time
}

func (c *closedQuestions) of(request string) *closedQuestion {
	if c == nil {
		return nil
	}
	if at := slices.IndexFunc(c.items, func(held closedQuestion) bool { return held.request == request }); at >= 0 {
		return &c.items[at]
	}
	return nil
}

// readClosedQuestions looks at the newest exchanges, and further back until
// since. Nil when Core does not say; the caller keeps what it holds.
func readClosedQuestions(core *Core, key finalsKey, held *closedQuestions, since uint64) *closedQuestions {
	result := &closedQuestions{others: map[string]bool{}}
	var before any
	for range closedPages {
		input := Obj("view", "conversation", "memberId", key.agent, "limit", Num(closedPage))
		if before != nil {
			input.Set("before", before)
		}
		page, err := core.API("requests.list", input)
		items, ok := Arr(Path(page, "items"))
		if err != nil || !ok || !Equal(Path(page, "viewerId"), key.sender) {
			if before == nil {
				return nil
			}
			break
		}
		for _, item := range items {
			if at, ok := U64(Path(item, "preparedAtMs")); ok {
				result.newest, result.oldest = max(result.newest, at), at
				result.list(held, item, at)
			}
		}
		more := Path(page, "nextBefore")
		if held != nil && before == nil && more != nil && result.oldest <= held.newest {
			result.oldest = min(result.oldest, held.oldest)
		}
		if before = more; before == nil || result.oldest <= since {
			break
		}
	}
	result.keep(held)
	return result.readTexts(core, time.Now())
}

// waits: a look at the chat has something to read, also when Core has no news.
func (c *closedQuestions) waits(now time.Time) bool {
	return c != nil && slices.ContainsFunc(c.unread, func(question unreadQuestion) bool { return !now.Before(question.after) })
}

// readTexts reads the newest ones that wait, a bounded number. One that
// cannot be read waits longer and holds up no other.
func (c *closedQuestions) readTexts(core *Core, now time.Time) *closedQuestions {
	read := &closedQuestions{items: slices.Clone(c.items), others: maps.Clone(c.others), newest: c.newest, oldest: c.oldest}
	left := closedTexts
	for _, question := range c.unread {
		if left == 0 || now.Before(question.after) {
			read.unread = append(read.unread, question)
			continue
		}
		left--
		detail, err := showRequest(core, question.request)
		if err != nil {
			question.after = now.Add(closedRetry)
			read.unread = append(read.unread, question)
			continue
		}
		text, kept := Str(Path(detail, "prompt", "message"))
		// A line for another terminal has its own card.
		if !kept || Path(detail, "terminalSend") != nil {
			read.others[question.request] = true
			continue
		}
		question.text = text
		if answer, ok := Str(Path(detail, "final", "response")); ok {
			question.answer = &answer
		}
		read.items = append(read.items, question.closedQuestion)
	}
	slices.SortStableFunc(read.items, func(a, b closedQuestion) int { return cmp.Compare(b.atMS, a.atMS) })
	return read
}

func (c *closedQuestions) equal(other *closedQuestions) bool {
	if other == nil {
		return len(c.items) == 0
	}
	return slices.EqualFunc(c.items, other.items, func(a, b closedQuestion) bool { return a.request == b.request })
}

func (a *boardApp) holdClosed(key finalsKey, read *closedQuestions) {
	if read == nil {
		return
	}
	if a.rowDetails.closed == nil {
		a.rowDetails.closed = map[finalsKey]*closedQuestions{}
	}
	a.rowDetails.closed[key] = read
}

// keep takes over what an earlier read found and this one did not reach.
func (c *closedQuestions) keep(held *closedQuestions) {
	if held == nil {
		return
	}
	for _, item := range held.items {
		if c.of(item.request) == nil {
			c.items = append(c.items, item)
		}
	}
	for _, question := range held.unread {
		if !c.lists(question.request) {
			c.unread = append(c.unread, question)
		}
	}
	for request := range held.others {
		c.others[request] = true
	}
}

func (c *closedQuestions) lists(request string) bool {
	return slices.ContainsFunc(c.unread, func(question unreadQuestion) bool { return question.request == request })
}

// list takes one exchange of Core's list; the text of a question that is not
// known yet is read later.
func (c *closedQuestions) list(held *closedQuestions, item any, at uint64) {
	request, ok := Str(Path(item, "requestId"))
	if !ok || !Equal(Path(item, "direction"), "fromMember") || !Equal(Path(item, "kind"), "request") {
		return
	}
	question := closedQuestion{request: request, atMS: at}
	status, _ := Str(Path(item, "final", "status"))
	switch status {
	case "withdrawn":
		question.withdrawn = true
		question.closedMS, _ = U64(Path(item, "final", "withdrawnAtMs"))
	case "retained", "expired", "unavailable":
		question.closedMS, _ = U64(Path(item, "final", "submittedAtMs"))
	default:
		return
	}
	if held != nil && (held.of(request) != nil || held.others[request]) || c.lists(request) {
		return // keep has it
	}
	unread := unreadQuestion{closedQuestion: question}
	if held != nil {
		if at := slices.IndexFunc(held.unread, func(known unreadQuestion) bool { return known.request == request }); at >= 0 {
			unread.after = held.unread[at].after
		}
	}
	c.unread = append(c.unread, unread)
}

// since is when the oldest entry of the page that has a time was sent or said.
func (p *timelinePage) since() uint64 {
	for _, entry := range p.entries {
		if at, ok := U64(entry.input.message.Get("preparedAtMs")); ok {
			return at
		}
		if item, ok := p.responses[entry.responseID]; ok && item.endedMS > 0 {
			return item.endedMS
		}
	}
	return 0
}

// messages are the closed questions as the chat holds them, each with the
// person's answer at its own time.
func (c *closedQuestions) messages(key finalsKey, squad, name string) []convReply {
	if c == nil {
		return nil
	}
	var found []convReply
	for index := range c.items {
		item := &c.items[index]
		source := messageKey{sender: key.sender, lead: key.agent, squad: squad, request: item.request, kind: exchangeQuestion}
		found = append(found, convReply{from: name, atMS: &item.atMS, body: item.text, key: &source, acquired: true, source: true, closed: item})
		if !item.withdrawn {
			answer := source
			answer.kind = exchangeAsked
			body := "(answer no longer kept)"
			if item.answer != nil {
				body = *item.answer
			}
			found = append(found, convReply{from: name, atMS: &item.closedMS, body: body, key: &answer, acquired: true, closed: item})
		}
	}
	return found
}

// closedState is the row under a closed question.
func (s *convSession) closedState(paint *convPaint, item *closedQuestion) {
	if !item.withdrawn {
		s.statusRow(paint, deliveryFeedback{state: feedbackAnswered, text: "answered"}, item.request, paint.retained)
		return
	}
	text := "withdrawn"
	if item.closedMS > 0 {
		text += " " + paint.clock.timeIn(item.closedMS, nowMS(), s.context.zoneOr())
	}
	paint.caption(text)
}

// closedAnswer names the person's answer, for the link from its question.
func closedAnswer(request string) string { return "to " + request }

// readClosed notes where each answered question has its answer, unless the
// stream has it, as a message that the agent got.
func (s *convSession) readClosed(paint *convPaint) {
	for _, reply := range s.finals {
		if reply.closed != nil && reply.key.kind == exchangeAsked {
			if _, streamed := paint.senders[reply.key.request]; streamed {
				continue
			}
			paint.answers[reply.key.request] = answerPlace{entry: closedAnswer(reply.key.request), atMS: reply.atMS, told: true}
		}
	}
}

// settledQuestions are the closed ones that the row does not hold as open.
func (a *boardApp) settledQuestions(target OpsTarget, open []convReply) []convReply {
	viewer := a.viewerID()
	if viewer == nil {
		return nil
	}
	name, ok := Str(a.targetRow(target).Get("name"))
	if !ok {
		name = "unknown agent"
	}
	squad, _ := a.targetSquad(target)
	key := finalsKey{sender: *viewer, agent: target.Identity}
	return slices.DeleteFunc(a.rowDetails.closed[key].messages(key, squad, name), func(message convReply) bool {
		return slices.ContainsFunc(open, func(held convReply) bool { return held.key.request == message.key.request })
	})
}
