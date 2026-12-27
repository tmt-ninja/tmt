package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The two ends of an exchange (#9365). A message stays where it was sent and
// its answer comes at the end, so each names the other, in rows that are there
// anyway: the state below the message, and the title of the answer.

// answerPlace is the answer to a message in the page.
type answerPlace struct {
	entry string
	atMS  *uint64
	// told: Core ties the answer to this message, not only to its turn.
	told bool
}

// lateQuote is how much of a message the title of its answer quotes.
const lateQuote = 21

// readExchanges notes who asked for each turn, and where each message of the
// viewer has its answer.
func (p *convPaint) readExchanges(page *timelinePage, viewer *string) {
	p.whose = newAskedTurns(page, viewer)
	p.senders, p.replies = map[string]timelineSender{}, map[string][]timelineEntry{}
	p.asked, p.answers, p.left, p.linked = map[string][]timelineEntry{}, map[string]answerPlace{}, map[string]bool{}, map[string]int{}
	asked := map[string][]timelineEntry{}
	for _, entry := range page.entries {
		if entry.kind == timelineInputKind {
			p.senders[entry.input.request] = entry.input.sender
		}
		if entry.batch != nil {
			if entry.kind == timelineReply {
				p.replies[*entry.batch] = append(p.replies[*entry.batch], entry)
			}
			if entry.kind == timelineInputKind {
				asked[*entry.batch] = append(asked[*entry.batch], entry)
			}
			p.asked[entry.id] = asked[*entry.batch]
		}
		place := answerPlace{entry: entry.id}
		switch entry.kind {
		case timelineFinal:
			if item, ok := page.responses[entry.responseID]; ok {
				place.atMS = &item.endedMS
			}
		case timelineReply:
		default:
			continue
		}
		note := func(request string, told bool) {
			if held, ok := p.answers[request]; !ok || told && !held.told {
				place.told = told
				p.answers[request] = place
			}
		}
		if entry.kind == timelineReply {
			note(entry.request, true)
		}
		for _, key := range entry.acknowledgements {
			if viewer != nil && key.identity == *viewer {
				note(key.request, true)
			}
		}
		if entry.batch != nil && entry.kind == timelineFinal {
			for _, input := range p.asked[entry.id] {
				note(input.input.request, false)
			}
		}
	}
}

// askedBy are the messages of an answer's turn, wherever they stand; without
// one in the page, those before it.
func (p *convPaint) askedBy(entry timelineEntry, before []timelineEntry) []timelineEntry {
	if asked := p.asked[entry.id]; len(asked) > 0 && entry.kind != timelineInputKind {
		return asked
	}
	return before
}

// toldState is what the board knows of a message in the stream: the held send
// can be newer than the page.
func (s *convSession) toldState(input timelineInput) *deliveryFeedback {
	if at := slices.IndexFunc(s.sent, func(send restoredSend) bool { return send.request == input.request }); at >= 0 {
		return s.sent[at].messageState
	}
	return messageState(input.message)
}

// retained is the state of a message as a caption.
func (p *convPaint) retained(feedback deliveryFeedback) tui.Line {
	return tui.StyledLine(feedbackLabel(feedback, p.glyphs), p.look.role(clistyle.RoleMuted))
}

// statusRow paints what became of a message. That is one row at every width
// (stateRows), so a change above the reader moves no text (#9071); only a
// state that tells the person what to do may take more.
func (s *convSession) statusRow(paint *convPaint, feedback deliveryFeedback, request string, content func(deliveryFeedback) tui.Line) {
	width := max(paint.width-bodyIndent, 1)
	place, answered := paint.answers[request]
	if answered && place.told && feedback.state != feedbackUnknown {
		feedback.state = feedbackAnswered
	}
	if feedback.state == feedbackAnswered {
		feedback = deliveryFeedback{state: feedbackAnswered, text: "answered"}
		if answered && place.atMS != nil {
			feedback.text += " " + paint.clock.timeIn(*place.atMS, nowMS(), s.context.zoneOr())
		}
	}
	for _, line := range stateRows(content(feedback), feedback.explains, width) {
		var links []paintedLink
		if answered && feedback.state == feedbackAnswered {
			// The row is under nearly every message: only its last word, the
			// time, looks like a link, and the whole row takes the click.
			links = []paintedLink{{column: bodyIndent, width: line.Width(), target: linkTarget{kind: linkAnswer, value: place.entry}, occurrence: paint.linked[place.entry]}}
			paint.linked[place.entry]++
			line = underlineLast(line)
		}
		paint.line(feedbackLineIndent(line), links, "")
	}
}

// underlineLast underlines a line's last word.
func underlineLast(line tui.Line) tui.Line {
	spans := slices.Clone(line.Spans)
	last := len(spans) - 1
	if last < 0 {
		return line
	}
	text, style := spans[last].Content, spans[last].Style
	at := strings.LastIndex(text, " ") + 1
	spans = append(spans[:last], tui.StyledSpan(text[:at], style), tui.StyledSpan(text[at:], style.WithModifier(tui.ModifierUnderlined)))
	return tui.Line{Style: line.Style, Spans: spans}
}

// openAnswer goes to an answer in the chat.
func (a *boardApp) openAnswer(entry string) {
	if a.conversation.active == nil {
		return
	}
	s := a.conversation.sessions[*a.conversation.active]
	key := "answer " + entry
	if s == nil || s.rendered == nil {
		return
	}
	if _, ok := s.rendered.originals[key]; !ok {
		return
	}
	s.setFollow(false)
	s.keptAnchor = &keptAnchor{key: key, untilMS: nowMS() + keptHighlightMS}
	a.conversation.selection = nil
}

// answersLate is the title of an answer that does not stand below its message:
// it says which one it answers. The quote yields first, then the time.
func (s *convSession) answersLate(paint *convPaint, page *timelinePage, answer timelineEntry, at *uint64, mark keepReplyMark, near string) string {
	viewer := s.context.viewer
	if viewer == nil {
		return near
	}
	var mine []timelineInput
	apart, between := false, false
	for _, entry := range page.entries {
		if entry.id == answer.id {
			break
		}
		own := entry.kind == timelineInputKind && entry.input.sender.identity != nil && *entry.input.sender.identity == *viewer
		switch {
		case own && paint.answers[entry.input.request].entry == answer.id:
			mine, apart = append(mine, entry.input), apart || between
			between = false
		case len(mine) == 0 || paint.left[entry.id]:
		case own || entry.kind == timelineReply:
			between = true // another exchange, also of the same turn
		case entry.kind == timelineReview: // a line of this turn, and no exchange
		case entry.batch == nil || !sameOptional(entry.batch, answer.batch):
			between = true
		}
	}
	if len(mine) == 0 || !apart && !between {
		return near
	}
	first := s.inputTime(mine[0])
	if first == nil {
		return near
	}
	when := paint.clock.timeIn(*first, nowMS(), s.context.zoneOr())
	forms := []string{"answers yours of " + when, "answers yours"}
	if len(mine) > 1 {
		forms = []string{"answers " + itoa(len(mine)) + " of yours, first " + when, "answers " + itoa(len(mine)) + " of yours"}
	} else if body := mine[0].body; body != nil {
		text := body.text
		if tag := " · " + s.context.name + "] "; strings.HasPrefix(text, "[") {
			// The board added which squad and member it is for (messageTag).
			if before, rest, found := strings.Cut(text, tag); found && !strings.ContainsAny(before, "]\n") {
				text = rest
			}
		}
		if quote := strings.Join(strings.Fields(sanitize(text)), " "); quote != "" {
			forms = slices.Insert(forms, 0, forms[0]+" \""+fitCaption(quote, lateQuote)+"\"")
		}
	}
	// The names keep their room: the title yields.
	room := paint.width - clistyle.DisplayWidth(s.context.name) - clistyle.DisplayWidth(s.context.reader) - 7
	if mark != 0 {
		room -= 2
	}
	for _, form := range forms {
		if clistyle.DisplayWidth(paint.clock.stamp(form, at)) <= room {
			return form
		}
	}
	return near
}
