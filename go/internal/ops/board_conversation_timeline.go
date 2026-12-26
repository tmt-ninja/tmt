package ops

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The transcript over Core's committed stream and the legacy observations
// (board/conversation/timeline.rs, timeline/legacy.rs, committed.rs).

type bodyKind int

const (
	bodyFinal bodyKind = iota
	bodyTurn
)

// bodySpan is one painted body and the evidence that may mark it read.
type bodySpan struct {
	start, end int
	// acknowledgements nil is a legacy source; empty is a Core body with
	// no published acknowledgment keys.
	acknowledgements []timelineAcknowledgement
	legacySource     bool
	kind             bodyKind
	source           *messageKey
	legacy           *struct {
		request string
		at      uint64
	}
}

// convPaint accumulates the transcript's rows.
type convPaint struct {
	// notes are those that the chat shows and that are not painted yet, in
	// their order; those without a time are in untimed.
	notes, untimed    []workingItem
	liveNotes         []string
	clock             *frameClock
	width             int
	look              Look
	glyphs            clistyle.Glyphs
	readOnly          bool
	previousSender    exchangeSender
	previousRecipient string
	inventory         *boardInventory
	work              workReferences
	lines             []tui.Line
	mentions          [][]paintedLink
	anchors           []string
	updateRows        []int
	bodies            []bodySpan
	inputs            []string
	entries           []string
	originals         map[string][2]int
	// ours are the messages between the viewer and the agent; hidden counts
	// the agents' own messages left out since the last painted row.
	ours      []ourMessage
	oursOpen  bool
	hidden    int
	hiddenAll int
	// gapEnd is the row after the last separator, which never repeats.
	gapEnd int
	// turns says who asked, for the filter; nil without it.
	turns *askedTurns
	// folded are the oldest notes of a long turn; ends is when turns ended.
	folded map[string]bool
	ends   []uint64
	// whose says it with and without the filter.
	whose *askedTurns
	// batches are those of the page; openBatch is that of its last turn
	// while it has no answer.
	batches   map[string]bool
	openBatch *string
	// open is the entry of openTurn; asked and answers join the two ends of
	// an exchange, and left are the entries that the filter left out.
	open    int
	asked   map[string][]timelineEntry
	answers map[string]answerPlace
	left    map[string]bool
	// senders are those of the messages, and replies the ones of each turn.
	senders map[string]timelineSender
	replies map[string][]timelineEntry
	// reports are the rows that open; afterReport is whether the last thing
	// painted is a folded one.
	reports     []reportRow
	afterReport bool
	// linked counts the messages that lead to the same answer.
	linked map[string]int
	// unread: some of what the board knows belongs to an older page.
	unread    bool
	feedback  []feedbackSpan
	keepable  []keepableReply
	paneStart *int
	nextLink  int
	// Keep at most the last transcript while assembling its replacement.
	previous, bodiesByText map[string]*mdMapped
	// copy is where each row came from, for copying a selection as source;
	// authors who wrote each message row, where the transcript knows.
	copy    copyMap
	authors []string
	// sources are each row's message provenance, for Add to checklist.
	sources []noteSource
}

func (p *convPaint) line(line tui.Line, links []paintedLink, anchor string) {
	p.anchors = append(p.anchors, anchor)
	p.lines = append(p.lines, line)
	p.mentions = append(p.mentions, links)
	p.copy.rows = append(p.copy.rows, newCopyRow(nil, lineText(line), links))
	p.authors = append(p.authors, "")
	p.sources = append(p.sources, noteSource{})
}

// chrome marks the last row as a control row a copy skips.
func (p *convPaint) chrome() {
	row := &p.copy.rows[len(p.copy.rows)-1]
	row.chrome, row.shown = true, ""
}

func (p *convPaint) caption(text string) {
	for _, line := range wrapStyled(tui.StyledLine(text, p.look.role(clistyle.RoleMuted)), max(p.width-bodyIndent, 1)) {
		p.line(exchangeBody(line, p.look), nil, "")
	}
}

// state is what became of a message; in a narrow chat without the reason when
// that only explains.
func (p *convPaint) state(feedback deliveryFeedback) {
	line := tui.StyledLine(feedbackLabel(feedback, p.glyphs), p.look.role(clistyle.RoleMuted))
	for _, row := range stateRows(line, feedback.explains, max(p.width-bodyIndent, 1)) {
		p.line(exchangeBody(row, p.look), nil, "")
	}
}

func (p *convPaint) notice(text string) {
	for _, line := range wrapStyled(tui.StyledLine(text, p.look.role(clistyle.RoleMuted)), max(p.width-1, 1)) {
		line.Spans = append([]tui.Span{tui.RawSpan(" ")}, line.Spans...)
		p.line(line, nil, "")
	}
}

func (p *convPaint) separate() {
	p.afterReport = false
	if len(p.lines) > p.gapEnd {
		p.line(tui.Line{}, nil, "")
		p.gapEnd = len(p.lines)
	}
}

// gap parts two messages. The agents' messages that the viewer left out
// between them are named on that same row, so that their coming and going
// never moves the text; those after the last message are only counted in the
// header.
func (p *convPaint) gap() {
	p.afterReport = false
	if p.hidden == 0 || len(p.lines) > 0 && len(p.lines) == p.gapEnd {
		p.separate()
		return
	}
	p.endOurs()
	noun := " messages between agents"
	if p.hidden == 1 {
		noun = " message between agents"
	}
	p.line(tui.StyledLine(fitCaption("  ⋯ "+itoa(p.hidden)+noun, max(p.width, 1)), p.look.role(clistyle.RoleDim)), nil, "")
	p.chrome()
	p.hidden, p.gapEnd = 0, len(p.lines)
}

func (p *convPaint) header(sender exchangeSender, recipient, stamp string, muted bool, mark keepReplyMark, anchor string) {
	p.endOurs()
	if !muted {
		p.ours, p.oursOpen = append(p.ours, ourMessage{key: "us " + anchor, start: len(p.lines)}), true
	}
	show := mark == keepPending || mark == keepKept || mark == keepNotKept
	width := p.width
	if show {
		width = max(width-2, 0)
	}
	same := !muted && sender.name != "" && sender == p.previousSender && recipient == p.previousRecipient
	p.previousSender, p.previousRecipient = sender, recipient
	line := exchangeHeader(sender, recipient, stamp, p.readOnly, width, p.look)
	// A jump or scroll can make any header the first visible one. Keep
	// both endpoints even when consecutive messages share the same route.
	if show {
		at := 0
		if len(line.Spans) > 0 && line.Spans[0].Content == " " {
			at = 1
		}
		role := clistyle.RoleWaiting
		if mark == keepNotKept {
			role = clistyle.RoleDim
		}
		line.Spans = slices.Insert(line.Spans, at, tui.StyledSpan(clistyle.MarkKeepReply.Glyph(p.glyphs)+" ", p.look.role(role)))
	}
	if muted {
		line = muteLine(line, p.look)
	}
	role := clistyle.RoleReview
	if sender.you {
		role = clistyle.RoleAccent
	}
	if muted {
		role = clistyle.RoleMuted
	}
	if len(line.Spans) > 1 && line.Spans[0].Content == " " {
		// A one-cell edge identifies the author without introducing
		// decorations in copied text or shifting link/selection offsets.
		if ink := p.look.role(role); ink.HasFg && p.look.Depth == clistyle.TrueColor {
			line.Spans[0].Style = tui.NewStyle().WithBg(ink.Fg)
		}
	}
	if !muted && !same {
		line.Style = line.Style.Patch(p.look.wash(role, 7))
	}
	p.line(line, nil, anchor)
}

// ourMessage is one message between the viewer and the agent.
type ourMessage struct {
	key        string
	start, end int
}

func (p *convPaint) endOurs() {
	if p.oursOpen {
		p.ours[len(p.ours)-1].end = len(p.lines)
		p.oursOpen = false
	}
}

func muteLine(line tui.Line, look Look) tui.Line {
	line.Style = line.Style.Patch(look.role(clistyle.RoleMuted))
	spans := slices.Clone(line.Spans)
	for index := range spans {
		spans[index].Style = spans[index].Style.Patch(look.role(clistyle.RoleMuted))
	}
	line.Spans = spans
	return line
}

func (p *convPaint) fenceStrip(fence mdFence, rows int, reference string) {
	spans, links, ok := buildFenceStrip(fence, max(p.width-bodyIndent, 1), bodyIndent, p.look, !p.readOnly)
	if ok {
		*links[0].target.fence = fenceKey{rows: rows, reference: reference, start: fence.start}
		// The viewport follows the owning message. A shared strip name would
		// resolve every code block to the last strip after a refresh.
		p.line(exchangeBody(tui.LineFromSpans(spans...), p.look), links, "")
		p.chrome()
	}
}

// body is a message body from source; author, when known, is whom a quote
// of its rows credits. A pasted message keeps the CR that its terminal sent
// for a line break, and is drawn and copied with its lines.
func (p *convPaint) body(text string, muted bool, author string, source noteSource) (int, int) {
	// Cache only the current transcript. Geometry, links, authors and copy
	// offsets are rebuilt per occurrence, even for duplicate message bodies.
	mapped := p.drawing(text)
	message := len(p.copy.messages)
	p.copy.messages = append(p.copy.messages, sanitize(lineBreaks(text)))
	codes := mapped.codeOrigins
	start := len(p.lines)
	base := p.nextLink
	for _, links := range mapped.mentions {
		for _, link := range links {
			p.nextLink = max(p.nextLink, base+link.occurrence+1)
		}
	}
	rail := clistyle.RoleReview
	if source.kind == "message" {
		rail = clistyle.RoleAccent
	}
	if muted {
		rail = clistyle.RoleDim
	}
	drawn := mapped.draw(drawnAs{muted, rail}, p.look)
	places := make([]copyAt, len(drawn.lines))
	fence := 0
	for index, line := range drawn.lines {
		if fence < len(mapped.fences) && mapped.fences[fence].row == index {
			block := mapped.fences[fence].fence
			rows := 0
			for _, code := range codes {
				if code.row != index+rows || code.origin.source[0] >= block.end {
					break
				}
				rows++
			}
			strip := len(p.lines)
			p.fenceStrip(block, rows, source.reference)
			for row := strip; row < len(p.lines); row++ {
				p.lines[row] = railLine(p.lines[row], p.look.wash(rail, 14))
				p.authors[row], p.sources[row] = author, source
			}
			fence++
		}
		links := slices.Clone(mapped.mentions[index])
		for at := range links {
			links[at].column += bodyIndent
			links[at].occurrence += base
		}
		places[index] = copyAt{message, mapped.sources[index]}
		row := newCopyRow(&places[index], drawn.shown[index], links)
		if len(codes) > 0 && codes[0].row == index {
			origin := codes[0].origin
			row.codeOrigin = &origin
			codes = codes[1:]
		}
		p.anchors = append(p.anchors, "")
		p.lines = append(p.lines, line)
		p.mentions = append(p.mentions, links)
		p.copy.rows = append(p.copy.rows, row)
		p.authors = append(p.authors, author)
		p.sources = append(p.sources, source)
	}
	return start, len(p.lines)
}

// drawing is a message as Markdown, kept with the transcript.
func (p *convPaint) drawing(text string) *mdMapped {
	mapped := p.bodiesByText[text]
	if mapped == nil {
		mapped = p.previous[text]
		if mapped == nil {
			body := renderConversation(lineBreaks(text), max(p.width-bodyIndent, 1), p.look, p.inventory, p.work)
			mapped = &body
		}
		if p.bodiesByText == nil {
			p.bodiesByText = make(map[string]*mdMapped)
		}
		p.bodiesByText[text] = mapped
	}
	return mapped
}

// drawnAs is how a message is drawn: muted or not, and the colour of its edge.
type drawnAs struct {
	muted bool
	rail  clistyle.Role
}

// drawnBody is a message's rows with their edge, and the text of each.
type drawnBody struct {
	lines []tui.Line
	shown []string
}

func (m *mdMapped) draw(as drawnAs, look Look) *drawnBody {
	if drawn := m.drawn[as]; drawn != nil {
		return drawn
	}
	drawn := &drawnBody{lines: make([]tui.Line, len(m.lines)), shown: make([]string, len(m.lines))}
	shade := look.wash(as.rail, 14)
	for index, line := range m.lines {
		drawn.shown[index] = lineText(line)
		line = exchangeBody(line, look)
		if as.muted {
			line = muteLine(line, look)
		}
		drawn.lines[index] = railLine(line, shade)
	}
	if m.drawn == nil {
		m.drawn = map[drawnAs]*drawnBody{}
	}
	m.drawn[as] = drawn
	return drawn
}

// railLine shades the first cell of a row and keeps the two-space copy gutter
// intact.
func railLine(line tui.Line, shade tui.Style) tui.Line {
	if spans := line.Spans; shade.HasBg && len(spans) > 0 && spans[0].Content == "  " {
		spans[0].Style = shade
		spans[0].Content = " "
		line.Spans = slices.Insert(spans, 1, tui.RawSpan(" "))
	}
	return line
}

// keepDrawn holds on to the drawn text of a message that the filter leaves
// out, so that it is there at once when the filter goes off.
func (p *convPaint) keepDrawn(text string) {
	if mapped := p.previous[text]; mapped != nil {
		if p.bodiesByText == nil {
			p.bodiesByText = make(map[string]*mdMapped)
		}
		p.bodiesByText[text] = mapped
	}
}

// leaveOut is a message between agents, which the filter leaves out.
func (p *convPaint) leaveOut(page *timelinePage, entry timelineEntry) {
	p.entries = append(p.entries, entry.id)
	p.left[entry.id] = true
	p.hidden++
	p.hiddenAll++
	switch {
	case entry.kind == timelineInputKind:
		p.inputs = append(p.inputs, entry.input.request)
		if entry.input.body != nil {
			p.keepDrawn(entry.input.body.text)
		}
	case entry.kind == timelineFinal:
		p.keepDrawn(page.responses[entry.responseID].text)
	case entry.body != nil:
		p.keepDrawn(entry.body.text)
	}
}

func (p *convPaint) truncated(truncated bool) {
	if truncated {
		p.caption(clistyle.MarkWarning.Glyph(p.glyphs) + " answer truncated · full text in the agent's pane")
	}
}

func (p *convPaint) original(key string, start int) {
	if _, held := p.originals[key]; !held {
		p.originals[key] = [2]int{start, len(p.lines)}
	}
}

func (p *convPaint) finish() *renderedTranscript {
	sources := make([]int, len(p.lines))
	for index := range sources {
		sources[index] = index
	}
	deadline := uint64(clockNever)
	if p.clock != nil {
		deadline = p.clock.deadline
	}
	p.endOurs()
	for _, message := range p.ours {
		p.originals[message.key] = [2]int{message.start, message.end}
	}
	return &renderedTranscript{ours: p.ours, reports: p.reports, unread: p.unread, hidden: p.hiddenAll, deadline: deadline, bodiesByText: p.bodiesByText, paneStart: p.paneStart, mapped: mdMapped{lines: p.lines, sources: sources, mentions: p.mentions},
		anchors: p.anchors, liveNotes: p.liveNotes, updateRows: p.updateRows, timelineSpans: p.bodies, timelineInputs: p.inputs, timelineEntries: p.entries,
		originals: p.originals, feedback: p.feedback, keepable: p.keepable, copy: p.copy, authors: p.authors, sources: p.sources}
}

// nextKnown is, at each position, the first known clock at or after it.
func nextKnown(times []*uint64) []*uint64 {
	known := make([]*uint64, len(times))
	var next *uint64
	for index := len(times) - 1; index >= 0; index-- {
		if times[index] != nil {
			next = times[index]
		}
		known[index] = next
	}
	return known
}

type committedKind int

const (
	committedInputs committedKind = iota
	committedFinal
	committedReply
	committedFailure
)

// committedBlock groups adjacent inputs of one batch; finals, replies and
// failures appear once.
type committedBlock struct {
	kind       committedKind
	start, end int
}

func committedBlocks(entries []timelineEntry, parted func(before, after timelineEntry) bool) []committedBlock {
	var blocks []committedBlock
	finals, replies, failures := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for index := 0; index < len(entries); index++ {
		entry := entries[index]
		switch entry.kind {
		case timelineInputKind:
			start := index
			for index+1 < len(entries) && entries[index+1].kind == timelineInputKind && entry.batch != nil && sameOptional(entry.batch, entries[index+1].batch) && !parted(entries[index], entries[index+1]) {
				index++
			}
			blocks = append(blocks, committedBlock{committedInputs, start, index + 1})
		case timelineFinal:
			if !finals[entry.responseID] {
				finals[entry.responseID] = true
				blocks = append(blocks, committedBlock{committedFinal, index, index + 1})
			}
		case timelineReply:
			if !replies[entry.request] {
				replies[entry.request] = true
				blocks = append(blocks, committedBlock{committedReply, index, index + 1})
			}
		case timelineFailure:
			if !failures[entry.id] {
				failures[entry.id] = true
				blocks = append(blocks, committedBlock{committedFailure, index, index + 1})
			}
		}
	}
	return blocks
}

func (s *convSession) inputTime(input timelineInput) *uint64 {
	if at, ok := U64(input.message.Get("preparedAtMs")); ok {
		return &at
	}
	request := input.request
	if at := slices.IndexFunc(s.sent, func(send restoredSend) bool { return send.request == request }); at >= 0 {
		return &s.sent[at].atMS
	}
	if at := slices.IndexFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(request) }); at >= 0 {
		return &s.outgoing[at].startedMS
	}
	return nil
}

func (s *convSession) replyTime(request string) *uint64 {
	if at := slices.IndexFunc(s.finals, func(reply convReply) bool { return reply.key != nil && reply.key.request == request }); at >= 0 {
		return s.finals[at].atMS
	}
	return nil
}

func (s *convSession) committedTime(block committedBlock, page *timelinePage) *uint64 {
	switch block.kind {
	case committedInputs:
		for _, entry := range page.entries[block.start:block.end] {
			if at := s.inputTime(entry.input); entry.kind == timelineInputKind && at != nil {
				return at
			}
		}
	case committedFinal:
		if item, ok := page.responses[page.entries[block.start].responseID]; ok {
			return &item.endedMS
		}
	case committedReply:
		if at := s.replyTime(page.entries[block.start].request); at != nil {
			return at
		}
	}
	return page.entries[block.start].atMS
}

func (s *convSession) keptMark(key string) keepReplyMark {
	if _, ok := slices.BinarySearch(s.keptKeys, key); key != "" && ok {
		return keepKept
	}
	return 0
}

func (s *convSession) sentMessage(p *convPaint, request string, start int) {
	if !strings.HasPrefix(request, "req_") {
		return
	}
	key := "msg_" + request
	p.original(key, start)
	p.keepable = append(p.keepable, keepableReply{key: key, start: start, end: len(p.lines), sent: true, kept: s.keptMark(key) == keepKept})
}

func (s *convSession) requestKeepReplyMark(request string) keepReplyMark {
	if s.keptMark("msg_"+request) != 0 {
		return keepKept
	}
	if at := slices.IndexFunc(s.sent, func(send restoredSend) bool { return send.request == request }); at >= 0 {
		return s.sent[at].keepReply
	}
	if slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(request) && entry.ticket.keepReply }) {
		return keepPending
	}
	return 0
}

func (s *convSession) timelineLocal(paint *convPaint, entry *outgoingEntry) {
	if s.talkRunRepresents(entry) {
		return
	}
	context := s.context
	mark := keepReplyMark(0)
	if request := entry.request(); request != nil {
		mark = s.requestKeepReplyMark(*request)
	}
	if mark == 0 && entry.ticket.keepReply {
		mark = keepPending
	}
	start := len(paint.lines)
	paint.header(exchangeSender{name: context.reader, you: true}, context.name, paint.clock.stamp("", &entry.startedMS), false, mark, entry.anchor())
	reference := "local send"
	if request := entry.request(); request != nil {
		reference = "request " + *request
	}
	started := entry.startedMS
	paint.body(entry.ticket.text, false, context.reader, noteSource{kind: "message", author: context.reader, atMS: &started, reference: reference})
	if request := entry.request(); request != nil {
		s.sentMessage(paint, *request, start)
	}
	s.timelineStatus(paint, entry)
	if slices.ContainsFunc(s.sent, func(send restoredSend) bool {
		return entry.requestIs(send.request) && send.capture != nil && send.capture.state == captureNoAnswer
	}) {
		paint.caption("No turn output was captured for this message.")
	}
}

func (s *convSession) timelineStatus(paint *convPaint, entry *outgoingEntry) {
	if s.talkRunRepresents(entry) {
		return
	}
	coreState := entry.outcome != nil && entry.outcome.accepted != nil && entry.outcome.accepted.messageState != nil
	if request := entry.request(); !coreState && request != nil && slices.ContainsFunc(s.finals, func(reply convReply) bool {
		return reply.acquired && reply.source && reply.key != nil && reply.key.kind == exchangeReply && reply.key.request == *request
	}) {
		return
	}
	start := len(paint.lines)
	request := ""
	if id := entry.request(); id != nil {
		request = *id
	}
	s.statusRow(paint, entry.status(), request, func(feedback deliveryFeedback) tui.Line { return feedbackContent(feedback, paint.look, paint.glyphs) })
	if len(paint.lines) == start {
		paint.line(tui.Line{}, nil, "")
	}
	paint.feedback = append(paint.feedback, feedbackSpan{start, len(paint.lines), entry.ticket.sequence})
}

func (s *convSession) timelineCapture(response string) *sendCapture {
	for _, send := range s.sent {
		if send.capture != nil && send.capture.responseID != nil && *send.capture.responseID == response {
			return send.capture
		}
	}
	return nil
}

// timelineTranscript paints the committed stream, interleaving the legacy
// observations by their clocks.
func (s *convSession) timelineTranscript(width int, look Look, glyphs clistyle.Glyphs, inventory *boardInventory, work workReferences, previous map[string]*mdMapped) *renderedTranscript {
	page := &timelinePage{}
	if s.paneOutput.kind == observationObserved {
		page = &timelinePage{coverage: s.paneOutput.page.coverage, capture: s.paneOutput.page.capture}
		if s.paneOutput.page.timeline != nil {
			page = s.paneOutput.page.timeline
		}
	}
	context := s.context
	// The transcript is kept between frames: it holds its own clock deadline
	// and is rebuilt once that passes.
	clock := frameClock{}
	clock.begin()
	paint := &convPaint{previous: previous, width: width, look: look, glyphs: glyphs, readOnly: context.readOnly, inventory: inventory, work: work, originals: map[string][2]int{}, clock: &clock}
	if page.coverage.olderDropped && s.paneOutput.kind == observationObserved && s.paneOutput.page.cursor() == nil {
		if context.droppedAge != nil {
			paint.notice("○ older answers not kept · at or before " + *context.droppedAge)
		} else {
			paint.notice("○ older answers not kept")
		}
	}
	if page.capture != nil && !*page.capture {
		paint.notice("◆ answers are not captured for this agent: run tmt setup")
	}
	if s.paneFailure == answerOlder {
		paint.notice("✕ older answers unavailable · scroll up to retry")
	} else if context.enabled && (s.paneFailure != answerOK || s.paneOutput.kind == observationUnavailable) {
		paint.notice("Recent pane output unavailable")
	}
	pending := slices.ContainsFunc(s.outgoing, (*outgoingEntry).pending)
	paint.readExchanges(page, context.viewer)
	paint.turns = s.askedTurns(paint.whose)
	paint.readTurns(page)
	if activity := context.activity; activity != nil {
		for _, caption := range activity.captions {
			paint.notice(caption)
		}
	}
	// Only an own input after everything already painted can be the
	// optimistic body's twin.
	lastPainted := -1
	if s.rendered != nil {
		painted := s.rendered.entryIDs
		for index := len(page.entries) - 1; index >= 0; index-- {
			if painted[page.entries[index].id] {
				lastPainted = index
				break
			}
		}
	}
	var inputs []timelineEntry
	paintedInputs := map[string]bool{}
	for _, entry := range page.entries {
		if entry.atMS != nil && (entry.kind == timelineFinal || entry.kind == timelineFailure) {
			paint.ends = append(paint.ends, *entry.atMS)
		}
	}
	s.notesOf(paint)
	blocks := committedBlocks(page.entries, func(before, after timelineEntry) bool { return s.noteBetween(paint, before, after) })
	times := make([]*uint64, len(blocks))
	for index, block := range blocks {
		times[index] = s.committedTime(block, page)
	}
	clocks := nextKnown(times)
	history := newLegacyHistory(s, page)
	if page.nextBefore != nil && len(clocks) > 0 && clocks[0] != nil {
		paint.unread = history.leaveBefore(*clocks[0])
	}
	runs := s.talkRuns
	for index, block := range blocks {
		at := ^uint64(0)
		if clocks[index] != nil {
			at = *clocks[index]
		}
		history.through(s, paint, at, paintedInputs)
		for clocks[index] != nil && len(runs) > 0 && runs[0].startedMS < at {
			s.timelineRun(paint, runs[0])
			runs = runs[1:]
		}
		if block.kind == committedReply && paint.repeats(page, page.entries[block.start]) {
			paint.entries = append(paint.entries, page.entries[block.start].id)
			continue
		}
		if s.onlyUs && s.betweenAgents(paint, block, page) {
			if block.kind == committedInputs {
				inputs = page.entries[block.start:block.end]
			}
			for _, entry := range page.entries[block.start:block.end] {
				if entry.kind == timelineInputKind {
					paintedInputs[entry.input.request] = true
				}
				paint.leaveOut(page, entry)
			}
			// Another agent's message can join the viewer's own turn.
			if block.kind != committedInputs || (paint.open < block.start || paint.open >= block.end) && endedWithout(page, block) {
				if batch := page.entries[block.start].batch; batch != nil {
					s.untimedNotes(paint, batch)
				}
			}
			continue
		}
		if times[index] != nil {
			// A message that is left out parts nothing: the next row that shows
			// takes the notes.
			s.notesThrough(paint, at)
		}
		history.boundary()
		if block.kind == committedInputs {
			history.localsBefore(s, paint, page.entries[block.start:block.end])
		}
		var after []string
		if block.kind == committedFinal {
			after = paint.reportAfter(page.entries[block.start], paint.askedBy(page.entries[block.start], inputs), context.viewer)
		}
		folded := after != nil && s.folded(page.entries[block.start].id)
		switch {
		case after == nil || !s.onlyUs:
			paint.gap()
		default:
			// The row itself says what it came after.
			paint.hidden = 0
			if !paint.afterReport {
				paint.separate()
			}
		}
		if paint.paneStart == nil {
			start := len(paint.lines)
			paint.paneStart = &start
		}
		switch block.kind {
		case committedInputs:
			inputs = page.entries[block.start:block.end]
			var previousSender *timelineSender
			var previousBody *string
			for inputIndex, entry := range inputs {
				input := entry.input
				own := input.sender.identity != nil && context.viewer != nil && *input.sender.identity == *context.viewer
				known := pending && (slices.ContainsFunc(s.sent, func(send restoredSend) bool { return send.request == input.request }) ||
					slices.ContainsFunc(s.outgoing, func(send *outgoingEntry) bool { return send.requestIs(input.request) }) ||
					s.rendered != nil && slices.Contains(s.rendered.timelineInputs, input.request))
				trailing := lastPainted < 0 || block.start+inputIndex > lastPainted
				if own && pending && !known && trailing {
					history.locals(s, paint, (*outgoingEntry).pending)
					previousSender, previousBody = nil, nil
					continue
				}
				paintedInputs[input.request] = true
				if s.leavesOutInput(entry) {
					// One delivery can carry the viewer's message and others'.
					paint.leaveOut(page, entry)
					continue
				}
				paint.inputs = append(paint.inputs, input.request)
				paint.entries = append(paint.entries, entry.id)
				if own && slices.ContainsFunc(s.outgoing, func(send *outgoingEntry) bool { return send.requestIs(input.request) && s.talkRunRepresents(send) }) {
					previousSender, previousBody = nil, nil
					continue
				}
				// A send of this session keeps the card that it was sent with:
				// its header, its place and its state.
				// So does one whose state Core tells: a row for its state from
				// the start, so that no change moves the text below.
				var local *outgoingEntry
				told := own && input.message != nil
				if at := slices.IndexFunc(s.outgoing, func(send *outgoingEntry) bool { return own && send.requestIs(input.request) }); at >= 0 {
					local = s.outgoing[at]
				}
				if local != nil || told {
					if inputIndex > 0 {
						paint.separate()
					}
					previousSender, previousBody = nil, nil
				}
				other, sender := input.sender.other(context.viewer), input.sender.heading()
				if own {
					sender = context.reader
				}
				sameSender := previousSender != nil && previousSender.identity != nil && sameOptional(previousSender.identity, input.sender.identity)
				start := len(paint.lines)
				mark := keepReplyMark(0)
				if own {
					mark = s.requestKeepReplyMark(input.request)
				}
				if !sameSender || mark == keepKept || mark == keepPending || mark == keepNotKept {
					sameSender = false
					var stamp *uint64
					for _, next := range inputs[inputIndex:] {
						if next.kind != timelineInputKind || next.id != entry.id && (input.sender.identity == nil || !sameOptional(next.input.sender.identity, input.sender.identity)) {
							break
						}
						if stamp = s.inputTime(next.input); stamp != nil {
							break
						}
					}
					anchor := "input " + entry.id
					if local != nil {
						anchor = local.anchor()
					}
					by := ""
					if own && input.sender.job != "" {
						by = "sent by " + singleLine(input.sender.job) // a run by hand: the viewer did not write it
					}
					paint.header(exchangeSender{name: sender, you: own}, context.name, paint.clock.stamp(by, stamp), other, mark, anchor)
				}
				sender0 := input.sender
				previousSender = &sender0
				if input.body != nil {
					if sameSender && previousBody != nil && (strings.Contains(strings.TrimSpace(*previousBody), "\n\n") || strings.Contains(strings.TrimSpace(input.body.text), "\n\n")) {
						paint.separate()
						start = len(paint.lines)
					}
					text := input.body.text
					previousBody = &text
					paint.body(text, other, input.sender.label(), noteSource{kind: "message", author: input.sender.label(), reference: "request " + input.request})
					if input.body.truncated {
						paint.caption(clistyle.MarkWarning.Glyph(paint.glyphs) + " input truncated · source not fully retained")
					}
					paint.original(input.request, start)
					if own {
						s.sentMessage(paint, input.request, start)
					}
				} else {
					paint.caption("○ input text unavailable")
				}
				if input.uncertain && !told && local == nil {
					paint.caption(clistyle.MarkWarning.Glyph(paint.glyphs) + " delivery uncertain")
				}
				if local != nil {
					s.timelineStatus(paint, local)
				} else if told || input.waits && input.message != nil {
					if state := s.toldState(input); state != nil {
						s.statusRow(paint, *state, input.request, paint.retained)
					}
				}
				if local != nil || told {
					previousSender, previousBody = nil, nil
				}
			}
			for index := len(inputs) - 1; index >= 0 && !page.messages; index-- {
				if inputs[index].kind != timelineInputKind {
					continue
				}
				last := inputs[index].input.request
				if slices.ContainsFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(last) }) {
					break // painted with its message
				}
				if at := slices.IndexFunc(s.sent, func(send restoredSend) bool { return send.request == last }); at >= 0 {
					if label := s.sent[at].messageState; label != nil {
						paint.state(*label)
					}
					if capture := s.sent[at].capture; capture != nil && capture.state == captureNoAnswer {
						paint.caption("No turn output was captured for this message.")
					}
				}
				break
			}
			if (paint.open < block.start || paint.open >= block.end) && endedWithout(page, block) {
				s.untimedNotes(paint, page.entries[block.start].batch)
			}
		case committedFinal, committedReply:
			entry := page.entries[block.start]
			if entry.batch != nil {
				s.untimedNotes(paint, entry.batch)
			}
			s.paintCommittedAnswer(paint, page, entry, after)
			paint.afterReport = folded
		case committedFailure:
			if entry := page.entries[block.start]; entry.batch != nil {
				s.untimedNotes(paint, entry.batch)
			}
			paint.entries = append(paint.entries, page.entries[block.start].id)
			paint.caption("✕ reply not captured · see the agent's pane")
		}
	}
	runs = history.finish(s, paint, runs)
	for _, card := range runs {
		s.timelineRun(paint, card)
	}
	s.liveNotes(paint)
	if len(paint.lines) == 0 {
		paint.gap() // nothing but messages that the viewer left out
	}
	empty := len(paint.lines) == 0 && context.exchanges != exchangesUnavailable && context.exchanges != exchangesPendingLoading
	if len(paint.lines) == 0 {
		switch context.exchanges {
		case exchangesKnown:
			paint.notice("(no response in loaded history)")
		case exchangesUnavailable:
			paint.notice("Exchange history unavailable")
		case exchangesPendingLoading:
			paint.notice("Loading exchanges…")
		default:
			paint.notice("")
		}
	}
	result := paint.finish()
	result.emptyHistory = empty
	return result
}

// betweenAgents: the viewer neither wrote nor asked for this block.
func (s *convSession) betweenAgents(paint *convPaint, block committedBlock, page *timelinePage) bool {
	viewer := s.context.viewer
	if viewer == nil {
		return false
	}
	switch block.kind {
	case committedInputs:
		return !slices.ContainsFunc(page.entries[block.start:block.end], func(entry timelineEntry) bool {
			return entry.kind != timelineInputKind || !entry.input.sender.other(viewer)
		})
	case committedFinal, committedReply:
		return paint.addressees(page, page.entries[block.start], viewer) != nil
	}
	return false
}

func (s *convSession) paintCommittedAnswer(paint *convPaint, page *timelinePage, entry timelineEntry, after []string) {
	context := s.context
	paint.entries = append(paint.entries, entry.id)
	addressees := paint.addressees(page, entry, context.viewer)
	muted, stamp, recipient := addressees != nil, "in turn", context.reader
	if muted {
		recipient = strings.Join(addressees, ", ")
	} else if sender, known := paint.senders[entry.request]; known && entry.kind == timelineReply && sender.identity == nil {
		recipient = senderNotKnown
	}
	var text *string
	truncated := false
	var at *uint64
	kind := bodyTurn
	var request *string
	if entry.kind == timelineFinal {
		if item, ok := page.responses[entry.responseID]; ok && entry.available {
			text, truncated, at = &item.text, item.truncated, &item.endedMS
		} else if capture := s.timelineCapture(entry.responseID); capture != nil && capture.state == captureAnswered {
			text, truncated, at = &capture.text, capture.truncated, &capture.endedMS
		}
	} else {
		if entry.body != nil {
			text, truncated = &entry.body.text, entry.body.truncated
		}
		at, kind, request = s.replyTime(entry.request), bodyFinal, &entry.request
	}
	start := len(paint.lines)
	// The key Core keeps this reply by: its request, or a terminal final.
	keepKey := entry.responseID
	if entry.kind != timelineFinal {
		keepKey = ""
		if request != nil {
			keepKey = *request
		}
	}
	// A passthrough capture can be pinned by its canonical request key.
	for _, ack := range entry.acknowledgements {
		if context.viewer != nil && ack.identity == *context.viewer && s.keptMark(ack.request) != 0 {
			keepKey = ack.request
			break
		}
	}
	mark := s.keptMark(keepKey)
	kept := mark == keepKept
	switch {
	case muted:
		paint.header(exchangeSender{name: context.name}, recipient, paint.clock.stamp(stamp, at), true, mark, reportKey(entry.id))
	case after != nil:
		paint.report(entry, context.name, after, text, at, s.onlyUs, !s.folded(entry.id))
	default:
		stamp = s.answersLate(paint, page, entry, at, mark, stamp)
		paint.header(exchangeSender{name: context.name}, recipient, paint.clock.stamp(stamp, at), false, mark, reportKey(entry.id))
	}
	defer func() { paint.originals["answer "+entry.id] = [2]int{start, len(paint.lines)} }()
	if after != nil && !muted && s.folded(entry.id) {
		if text != nil {
			paint.keepDrawn(*text)
		}
		return
	}
	if text == nil {
		paint.caption("○ reply text unavailable")
		return
	}
	var source *messageKey
	if request != nil && !truncated {
		for _, reply := range append(slices.Clone(s.finals), s.localFinals()...) {
			if reply.acquired && reply.source && reply.key != nil && reply.key.request == *request && context.viewer != nil &&
				reply.key.sender == *context.viewer && reply.key.kind == exchangeReply {
				key := *reply.key
				source = &key
				break
			}
		}
	}
	reference := "response " + entry.responseID
	if entry.kind != timelineFinal {
		reference = "request " + *request
	}
	bodyStart, bodyEnd := paint.body(*text, muted, "", noteSource{kind: "reply", author: context.name, atMS: at, reference: reference})
	paint.bodies = append(paint.bodies, bodySpan{start: bodyStart, end: bodyEnd, acknowledgements: slices.Clone(entry.acknowledgements), kind: kind, source: source})
	paint.truncated(truncated)
	if entry.kind == timelineFinal {
		paint.original(entry.responseID, start)
	}
	// Only the viewer's own replies can be kept.
	if !muted && after == nil && keepKey != "" {
		paint.originals[keepKey] = [2]int{start, len(paint.lines)}
		paint.keepable = append(paint.keepable, keepableReply{response: entry.responseID, key: keepKey, start: start, end: len(paint.lines),
			atMS: at, excerpt: keepableExcerpt(*text), kept: kept})
	}
}

func keepableExcerpt(text string) string {
	words := strings.Join(strings.Fields(text), " ")
	runes := []rune(words)
	return string(runes[:min(len(runes), 160)])
}

// Run and Copy share a strip. The source and byte offset distinguish
// identical blocks across repaints when a source reference is available.
type fenceKey struct {
	rows, start int
	reference   string
}

func (k *fenceKey) same(other *fenceKey) bool {
	return k == other || k != nil && other != nil && k.reference != "" && k.reference == other.reference && k.start == other.start
}

// buildFenceStrip is the code block's controls row: its language, Run when
// it is a command and copy.
func buildFenceStrip(fence mdFence, bodyWidth, columnOffset int, look Look, talk bool) ([]tui.Span, []paintedLink, bool) {
	if fence.body == nil {
		return nil, nil, false
	}
	bodyWidth = max(bodyWidth, 1)
	key := new(fenceKey)
	code := look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack))
	keycap := look.keycap(false)
	run, copyText := "▶ Run…", "⎘ Copy"
	if talk {
		run = "▶ Run"
	}
	canRun := fence.command != nil && (talk || ptyprotocol.ValidCommand(*fence.command))
	// The visible padding is part of the target. Keep a neutral gap between actions.
	pad := 2
	if canRun && bodyWidth < clistyle.DisplayWidth(run+copyText)+9 {
		pad = 1
	}
	if bodyWidth < clistyle.DisplayWidth(copyText)+pad*2 {
		pad = 0
		copyText = "⎘"
	}
	button := func(label string) string {
		space := strings.Repeat(" ", pad)
		return space + label + space
	}
	run, copyText = button(run), button(copyText)
	copyWidth := clistyle.DisplayWidth(copyText)
	runWidth := 0
	if canRun && bodyWidth >= copyWidth+clistyle.DisplayWidth(run)+1 {
		runWidth = clistyle.DisplayWidth(run) + 1
	}
	left := bodyWidth - copyWidth - runWidth
	language := ""
	if fence.language != "" && clistyle.DisplayWidth(fence.language)+1 < left {
		language = " " + fence.language
	}
	if n := strings.Count(strings.TrimSuffix(*fence.body, "\n"), "\n") + 1; n > 1 {
		caption := language + "  ·  " + itoa(n) + " lines"
		if language == "" {
			caption = " " + itoa(n) + " lines"
		}
		if clistyle.DisplayWidth(caption)+1 < left {
			language = caption
		}
	}
	spans := []tui.Span{tui.StyledSpan(language, code.Patch(look.role(clistyle.RoleMuted)).WithModifier(tui.ModifierBold)), tui.StyledSpan(strings.Repeat(" ", left-clistyle.DisplayWidth(language)), code)}
	var links []paintedLink
	if runWidth > 0 {
		spans = append(spans, tui.StyledSpan(run, keycap), tui.StyledSpan(" ", code))
		links = append(links, paintedLink{column: columnOffset + left, width: runWidth - 1, target: linkTarget{kind: linkFenceRun, value: *fence.command, fence: key, talk: talk}})
	}
	spans = append(spans, tui.StyledSpan(copyText, keycap))
	links = append(links, paintedLink{column: columnOffset + left + runWidth, width: copyWidth, target: linkTarget{kind: linkFenceCopy, value: *fence.body, fence: key}})
	return spans, links, true
}

// legacyKind is one borrowed, unlinked observation.
type legacyKind int

const (
	legacyInput legacyKind = iota
	legacyLocal
	legacyCapture
	legacyReply
	legacyRecent
	legacyTerminalSend
	legacyChecklist
	legacyWaiting
)

// waitingShown is how many waiting messages of others the chat lists.
const waitingShown = 20

type legacyEntry struct {
	kind      legacyKind
	send      restoredSend
	local     *outgoingEntry
	request   string
	capture   *sendCapture
	reply     convReply
	placement *[3]uint64
	item      recentItem
	anchor    string
	index     int
	terminal  terminalSend
	checklist *notesPresentation
	waiting   waitingMessage
	// more counts the older waiting messages above the first listed one.
	more int
}

func (e legacyEntry) time() uint64 {
	switch e.kind {
	case legacyInput:
		return e.send.atMS
	case legacyWaiting:
		return e.waiting.atMS
	case legacyLocal:
		return e.local.startedMS
	case legacyCapture:
		if e.capture.state == captureAnswered {
			return e.capture.endedMS
		}
		return 0
	case legacyTerminalSend:
		return e.terminal.atMS
	case legacyChecklist:
		return e.checklist.rows[e.index].atMS
	case legacyReply:
		if e.placement != nil {
			return e.placement[0]
		}
		if e.reply.atMS != nil {
			return *e.reply.atMS
		}
		return 0
	}
	return e.item.endedMS
}

func (e legacyEntry) follows() *string {
	switch {
	case e.kind == legacyCapture:
		return &e.request
	case e.kind == legacyReply && e.reply.key != nil && e.reply.key.kind == exchangeReply:
		return &e.reply.key.request
	}
	return nil
}

// legacyHistory paints observations the committed stream does not link.
type legacyHistory struct {
	events            []legacyEntry
	committedInputs   map[string]bool
	previousChecklist bool
}

func newLegacyHistory(s *convSession, page *timelinePage) *legacyHistory {
	inputs, replies, finals := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, entry := range page.entries {
		switch entry.kind {
		case timelineInputKind:
			inputs[entry.input.request] = true
		case timelineReply:
			replies[entry.request] = true
		case timelineFinal:
			finals[entry.responseID] = true
		}
	}
	var events []legacyEntry
	for _, send := range s.terminal.sends {
		events = append(events, legacyEntry{kind: legacyTerminalSend, terminal: send})
	}
	for _, send := range s.restoredSends() {
		if !inputs[send.request] {
			events = append(events, legacyEntry{kind: legacyInput, send: send})
		}
	}
	events = append(events, s.waitingEntries(inputs)...)
	for _, entry := range s.outgoing {
		if request := entry.request(); request == nil || !inputs[*request] {
			events = append(events, legacyEntry{kind: legacyLocal, local: entry})
		}
	}
	// A capture is an independent answer; its request copy survives pruning.
	for _, send := range s.sent {
		if send.capture != nil && send.capture.state == captureAnswered && (send.capture.responseID == nil || !finals[*send.capture.responseID]) {
			if send.capture.responseID != nil {
				finals[*send.capture.responseID] = true
			}
			events = append(events, legacyEntry{kind: legacyCapture, request: send.request, capture: send.capture})
		}
	}
	var candidates []convReply
	candidates = append(candidates, s.finals...)
	candidates = append(candidates, s.localFinals()...)
	for _, held := range []*convReply{s.beforeSend, s.tail, s.reply} {
		if held != nil {
			candidates = append(candidates, *held)
		}
	}
	for _, entry := range s.outgoing {
		if entry.leadIn != nil {
			candidates = append(candidates, *entry.leadIn)
		}
	}
	var seen []convReply
	for _, reply := range candidates {
		// A terminal send's request shows as its card, never as a plain question.
		if reply.key != nil && reply.key.kind == exchangeQuestion && s.terminal.send(reply.key.request) != nil {
			continue
		}
		linked := reply.key != nil && (reply.key.kind == exchangeReply && replies[reply.key.request] || reply.key.kind != exchangeReply && inputs[reply.key.request])
		if linked || slices.ContainsFunc(seen, func(held convReply) bool { return sameReplySource(held, reply) }) {
			continue
		}
		seen = append(seen, reply)
		// Unknown clocks stay unknown; arrival boundaries only place a live
		// question relative to the send around it.
		var placement *[3]uint64
		if reply.atMS == nil {
			for _, entry := range s.outgoing {
				if entry.leadIn != nil && sameReplySource(*entry.leadIn, reply) {
					placement = &[3]uint64{entry.startedMS, entry.ticket.sequence, 0}
					break
				}
			}
			if placement == nil && s.tail != nil && sameReplySource(*s.tail, reply) && len(s.outgoing) > 0 {
				last := s.outgoing[len(s.outgoing)-1]
				placement = &[3]uint64{last.startedMS, last.ticket.sequence, 2}
			}
			if placement == nil && reply.key != nil && reply.key.kind == exchangeReply {
				if at := slices.IndexFunc(s.outgoing, func(entry *outgoingEntry) bool { return entry.requestIs(reply.key.request) }); at >= 0 {
					placement = &[3]uint64{s.outgoing[at].startedMS, s.outgoing[at].ticket.sequence, 2}
				}
			}
		}
		events = append(events, legacyEntry{kind: legacyReply, reply: reply, placement: placement})
	}
	order := func(event legacyEntry) [3]uint64 {
		switch {
		case event.kind == legacyLocal:
			return [3]uint64{event.local.startedMS, event.local.ticket.sequence, 1}
		case event.kind == legacyReply && event.placement != nil:
			return *event.placement
		}
		return [3]uint64{event.time(), 0, 1}
	}
	slices.SortStableFunc(events, func(a, b legacyEntry) int {
		x, y := order(a), order(b)
		for index := range x {
			if x[index] != y[index] {
				if x[index] < y[index] {
					return -1
				}
				return 1
			}
		}
		return 0
	})
	var items []recentItem
	if s.paneOutput.kind == observationObserved && s.paneOutput.page.timeline == nil {
		items = s.paneOutput.page.items
	}
	// Anchors name each pane answer by its content and occurrence.
	anchors := make([]string, len(items))
	occurrences := map[uint64]int{}
	for index := len(items) - 1; index >= 0; index-- {
		hash := fnv.New64a()
		item := items[index]
		response, session := "", ""
		if item.responseID != nil {
			response = "+" + *item.responseID
		}
		if item.session != nil {
			session = "+" + *item.session
		}
		fmt.Fprintf(hash, "%s|%s|%s|%d|%t|%d|%s", response, item.text, item.provider, item.endedMS, item.truncated, item.originalBytes, session)
		id := hash.Sum64()
		occurrences[id]++
		anchors[index] = fmt.Sprintf("legacy-answer:%016x:%d", id, occurrences[id])
	}
	times := make([]uint64, len(events))
	for index, event := range events {
		times[index] = event.time()
	}
	var ordered []legacyEntry
	for _, source := range s.mergeActivity(times, items) {
		if source.checklist {
			ordered = append(ordered, legacyEntry{kind: legacyChecklist, checklist: s.context.activity, index: source.index})
			continue
		}
		if !source.pane {
			ordered = append(ordered, events[source.index])
			continue
		}
		item := items[source.index]
		if item.responseID == nil || !finals[*item.responseID] {
			if item.responseID != nil {
				finals[*item.responseID] = true
			}
			ordered = append(ordered, legacyEntry{kind: legacyRecent, item: item, anchor: anchors[source.index], index: source.index})
		}
	}
	return &legacyHistory{events: ordered, committedInputs: inputs}
}

// waitingEntries are the waiting messages the committed stream does not hold
// yet: the newest waitingShown, and those the viewer's filter leaves out.
func (s *convSession) waitingEntries(committed map[string]bool) []legacyEntry {
	var entries []legacyEntry
	shown, first := 0, -1
	for index := len(s.waiting) - 1; index >= 0; index-- {
		message := s.waiting[index]
		if committed[message.request] {
			continue
		}
		if !s.leavesOut(message) {
			if shown == waitingShown {
				entries[first].more++
				entries[first].waiting.earlier = entries[first].waiting.earlier || message.earlier
				continue
			}
			shown, first = shown+1, len(entries)
		}
		entries = append(entries, legacyEntry{kind: legacyWaiting, waiting: message})
	}
	return entries
}

// leavesOut is betweenAgents for a waiting message.
func (s *convSession) leavesOut(message waitingMessage) bool { return s.onlyUs && message.from != nil }

// leaveBefore drops what is older than the messages that were read, and says
// whether there was any. Its place is among those of an older page, which
// brings it back; until then it would stand above messages that are newer
// than those around it. What waits for somebody stays in view.
func (h *legacyHistory) leaveBefore(start uint64) bool {
	known := len(h.events)
	h.events = slices.DeleteFunc(h.events, func(event legacyEntry) bool {
		switch event.kind {
		case legacyLocal, legacyWaiting:
			return false
		case legacyInput:
			if state := event.send.messageState; state.waits() || state != nil && state.state == feedbackNotSent {
				return false
			}
		case legacyReply:
			if event.reply.key == nil || event.reply.key.kind != exchangeReply {
				return false
			}
		}
		at := event.time()
		return at > 0 && at < start
	})
	return len(h.events) < known
}

func (h *legacyHistory) boundary() { h.previousChecklist = false }

// underway: the agent does not have this message yet, as far as Core's
// stream says. It stays below what is there, because that is where the
// stream will have it.
func (e legacyEntry) underway() bool {
	return e.kind == legacyWaiting || e.kind == legacyLocal && e.local.underway()
}

func (h *legacyHistory) through(s *convSession, paint *convPaint, through uint64, painted map[string]bool) {
	for at := 0; at < len(h.events); {
		event := h.events[at]
		if event.underway() {
			at++
			continue
		}
		follows := event.follows()
		if event.time() > through || follows != nil && h.committedInputs[*follows] && !painted[*follows] {
			return
		}
		h.paintAt(s, paint, at)
	}
}

// locals paints the session's own sends that match, in their order.
func (h *legacyHistory) locals(s *convSession, paint *convPaint, match func(*outgoingEntry) bool) {
	for at := 0; at < len(h.events); {
		if event := h.events[at]; event.kind == legacyLocal && match(event.local) {
			h.paintAt(s, paint, at)
		} else {
			at++
		}
	}
}

// localsBefore keeps the session's own sends in their order when a later one
// reaches the agent first.
func (h *legacyHistory) localsBefore(s *convSession, paint *convPaint, inputs []timelineEntry) {
	for _, entry := range inputs {
		if at := slices.IndexFunc(s.outgoing, func(send *outgoingEntry) bool { return send.requestIs(entry.input.request) }); at >= 0 {
			sequence := s.outgoing[at].ticket.sequence
			h.locals(s, paint, func(send *outgoingEntry) bool { return send.ticket.sequence < sequence })
			return
		}
	}
}

// finish paints the rest. A command that ran before a send stays above it.
func (h *legacyHistory) finish(s *convSession, paint *convPaint, runs []talkRunCard) []talkRunCard {
	for len(h.events) > 0 {
		for event := h.events[0]; event.kind == legacyLocal && len(runs) > 0 && runs[0].startedMS < event.time(); runs = runs[1:] {
			s.timelineRun(paint, runs[0])
		}
		h.paintAt(s, paint, 0)
	}
	return runs
}

func (h *legacyHistory) paintAt(s *convSession, paint *convPaint, at int) {
	context := s.context
	event := h.events[at]
	h.events = slices.Delete(h.events, at, at+1)
	if event.kind == legacyWaiting && s.leavesOut(event.waiting) {
		paint.hidden++
		paint.hiddenAll++
		return
	}
	if at := event.time(); at > 0 {
		s.notesThrough(paint, at)
	}
	checklist := event.kind == legacyChecklist
	if !checklist || !h.previousChecklist {
		paint.gap()
	}
	h.previousChecklist = checklist
	switch event.kind {
	case legacyChecklist:
		for _, line := range wrapStyled(tui.StyledLine(event.checklist.rows[event.index].text, paint.look.role(clistyle.RoleMuted)), max(paint.width-1, 1)) {
			paint.line(line, nil, event.checklist.anchor(event.index))
		}
	case legacyInput:
		send := event.send
		start := len(paint.lines)
		paint.header(exchangeSender{name: context.reader, you: true}, context.name, ageStamp(requestAge(nowMS(), send.atMS)), false, s.requestKeepReplyMark(send.request), "request "+send.request)
		paint.inputs = append(paint.inputs, send.request)
		at := send.atMS
		paint.body(send.text, false, context.reader, noteSource{kind: "message", author: context.reader, atMS: &at, reference: "request " + send.request})
		paint.original(send.request, start)
		s.sentMessage(paint, send.request, start)
		if send.truncated {
			paint.caption(clistyle.MarkWarning.Glyph(paint.glyphs) + " input truncated · source not fully retained")
		}
		if send.messageState != nil {
			paint.state(*send.messageState)
		} else if send.capture != nil {
			paint.state(send.capture.deliveryFallback())
		}
		if send.capture != nil && send.capture.state == captureNoAnswer {
			paint.caption("No turn output was captured for this message.")
		}
	case legacyWaiting:
		message := event.waiting
		if event.more > 0 {
			count := itoa(event.more)
			if message.earlier {
				count += "+"
			}
			paint.notice(feedbackLabel(deliveryFeedback{state: feedbackWaiting, text: count + " more waiting for delivery"}, paint.glyphs))
			paint.separate()
		}
		name := senderNotKnown
		if message.unidentified {
			name = "a sender without an identity"
		}
		if message.from != nil {
			name = "unknown agent"
			if agent, ok := paint.inventory.agents[*message.from]; ok {
				name = agent.name
			}
		}
		start, at := len(paint.lines), message.atMS
		paint.header(exchangeSender{name: "from " + name}, context.name, paint.clock.stamp("", &at), true, 0, "request "+message.request)
		paint.body(message.text, true, name, noteSource{kind: "message", author: name, atMS: &at, reference: "request " + message.request})
		paint.original(message.request, start)
		if message.truncated {
			paint.caption(clistyle.MarkWarning.Glyph(paint.glyphs) + " input truncated · source not fully retained")
		}
		paint.state(*message.messageState)
	case legacyLocal:
		s.timelineLocal(paint, event.local)
	case legacyTerminalSend:
		s.timelineTerminalSend(paint, event.terminal)
	case legacyCapture:
		capture := event.capture
		messageStart := len(paint.lines)
		paint.header(exchangeSender{name: context.name}, context.reader, paint.clock.stamp("in turn", &capture.endedMS), false, s.keptMark(event.request), "captured request "+event.request)
		ended := capture.endedMS
		start, end := paint.body(capture.text, false, "", noteSource{kind: "turn output", author: context.name, atMS: &ended, reference: "request " + event.request})
		span := bodySpan{start: start, end: end, legacySource: true, kind: bodyTurn}
		if capture.settledMS != nil {
			span.legacy = &struct {
				request string
				at      uint64
			}{event.request, *capture.settledMS}
		}
		paint.bodies = append(paint.bodies, span)
		paint.truncated(capture.truncated)
		s.legacyKeep(paint, event.request, messageStart, capture.text, &capture.endedMS)
	case legacyReply:
		reply := event.reply
		asked := reply.key != nil && reply.key.kind == exchangeAsked
		answer := reply.key != nil && reply.key.kind == exchangeReply
		sender, recipient := exchangeSender{name: reply.from}, context.reader
		if asked {
			sender, recipient = exchangeSender{name: context.reader, you: true}, context.name
		}
		stamp := paint.clock.stamp("", reply.atMS)
		if at := slices.IndexFunc(s.finals, func(held convReply) bool { return sameReplySource(held, reply) }); at >= 0 && s.change != changeCurrent && at < len(context.finalAges) {
			stamp = context.finalAges[at]
		}
		anchor := "unlinked message"
		if reply.key != nil {
			anchor = "request " + reply.key.request
		}
		acquired := reply.acquired && reply.source
		key := ""
		if acquired && reply.key != nil && context.viewer != nil && reply.key.sender == *context.viewer {
			if answer {
				key = reply.key.request
			} else if asked {
				key = "msg_" + reply.key.request
			}
		}
		messageStart := len(paint.lines)
		paint.header(sender, recipient, stamp, false, s.keptMark(key), anchor)
		var source noteSource
		if acquired && reply.key != nil {
			source = noteSource{kind: "message", author: reply.from, atMS: reply.atMS, reference: "request " + reply.key.request}
			if reply.key.kind == exchangeReply {
				source.kind = "final"
			}
		}
		start, end := paint.body(reply.body, false, "", source)
		if key != "" {
			if asked {
				s.sentMessage(paint, reply.key.request, messageStart)
			} else {
				s.legacyKeep(paint, key, messageStart, reply.body, reply.atMS)
			}
		}
		span := bodySpan{start: start, end: end, legacySource: acquired, kind: bodyFinal}
		if acquired && reply.key != nil {
			key := *reply.key
			span.source = &key
			if answer && reply.atMS != nil {
				span.legacy = &struct {
					request string
					at      uint64
				}{key.request, *reply.atMS}
			}
		}
		paint.bodies = append(paint.bodies, span)
	case legacyRecent:
		item := event.item
		start := len(paint.lines)
		if paint.paneStart == nil {
			paint.paneStart = &start
		}
		var ended *uint64
		if item.endedMS > 0 {
			ended = &item.endedMS
		}
		key := ""
		if item.responseID != nil {
			key = *item.responseID
		}
		paint.header(exchangeSender{name: context.name}, context.reader, paint.clock.stamp("in turn", ended), false, s.keptMark(key), event.anchor)
		observation := "observation " + itoa(event.index+1)
		if item.responseID != nil {
			observation = "response " + *item.responseID
		}
		endedAt := item.endedMS
		bodyStart, bodyEnd := paint.body(item.text, false, "", noteSource{kind: "reply", author: context.name, atMS: &endedAt,
			reference: "member " + context.member + " · provider " + item.provider + " · " + observation})
		paint.bodies = append(paint.bodies, bodySpan{start: bodyStart, end: bodyEnd, kind: bodyTurn})
		paint.truncated(item.truncated)
		if item.responseID != nil {
			s.legacyKeep(paint, *item.responseID, start, item.text, ended)
		}
	}
}

func (s *convSession) legacyKeep(p *convPaint, key string, start int, text string, at *uint64) {
	if key == "" {
		return
	}
	p.originals[key] = [2]int{start, len(p.lines)}
	p.keepable = append(p.keepable, keepableReply{key: key, start: start, end: len(p.lines), excerpt: keepableExcerpt(text), kept: s.keptMark(key) != 0, atMS: at})
}
