package ops

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Terminal sends (terminal_send.rs): an agent asks to type one line into
// one of the viewer's terminals. The request waits in the agent's Talk
// thread as a card the viewer allows or declines; settled ones show their
// outcome.

const (
	terminalSendHistory   = 50
	terminalSendRereadMS  = 4_000
	terminalSendVia       = "tmt ops"
	terminalSendFoldedRow = 6
)

type terminalSendState int

const (
	sendPendingState terminalSendState = iota
	sendAllowedState
	sendTypedState
	sendDeniedState
	sendExpiredState
	sendFailedState
)

func parseTerminalSendState(value any) (terminalSendState, bool) {
	state, ok := map[any]terminalSendState{"pending": sendPendingState, "allowed": sendAllowedState, "typed": sendTypedState,
		"denied": sendDeniedState, "expired": sendExpiredState, "failed": sendFailedState}[value]
	return state, ok
}

type terminalSend struct {
	request          string
	atMS             uint64
	memberID         string
	member, terminal *string
	line             string
	state            terminalSendState
	expiresAtMS      uint64
	settledAtMS      *uint64
	failure, via     *string
}

func (s terminalSend) waiting(nowMS uint64) bool {
	return s.state == sendPendingState && nowMS < s.expiresAtMS
}

func textMember(value any) *string {
	if text, ok := Str(value); ok {
		return &text
	}
	return nil
}

func u64Member(value any) *uint64 {
	if number, ok := U64(value); ok {
		return &number
	}
	return nil
}

func terminalSendFromHistory(item any) *terminalSend {
	send := Path(item, "terminalSend")
	request, okRequest := Str(Path(item, "requestId"))
	at, okAt := U64(Path(item, "preparedAtMs"))
	member, okMember := Str(Path(send, "memberId"))
	line, okLine := Str(Path(send, "line"))
	state, okState := parseTerminalSendState(Path(send, "state"))
	expires, okExpires := U64(Path(send, "expiresAtMs"))
	if !okRequest || !okAt || !okMember || !okLine || !okState || !okExpires {
		return nil
	}
	return &terminalSend{request: request, atMS: at, memberID: member, line: line, state: state, expiresAtMS: expires,
		settledAtMS: u64Member(Path(send, "settledAtMs")), failure: textMember(Path(send, "failure")), via: textMember(Path(send, "answeredVia"))}
}

func terminalSendFromListed(listed any) *terminalSend {
	request, okRequest := Str(Path(listed, "sendId"))
	at, okAt := U64(Path(listed, "createdAtMs"))
	member, okMember := Str(Path(listed, "memberId"))
	line, okLine := Str(Path(listed, "line"))
	state, okState := parseTerminalSendState(Path(listed, "state"))
	expires, okExpires := U64(Path(listed, "expiresAtMs"))
	if !okRequest || !okAt || !okMember || !okLine || !okState || !okExpires {
		return nil
	}
	send := &terminalSend{request: request, atMS: at, memberID: member, line: line, state: state, expiresAtMS: expires}
	send.refresh(listed)
	return send
}

func (s *terminalSend) refresh(listed any) {
	if state, ok := parseTerminalSendState(Path(listed, "state")); ok {
		s.state = state
	}
	keep := func(held **string, field string) {
		if text := textMember(Path(listed, field)); text != nil {
			*held = text
		}
	}
	keep(&s.member, "member")
	keep(&s.terminal, "terminal")
	keep(&s.failure, "failure")
	keep(&s.via, "answeredVia")
	if settled := u64Member(Path(listed, "settledAtMs")); settled != nil {
		s.settledAtMS = settled
	}
}

func terminalSendsSupported(operations []any) bool {
	return slices.Contains(operations, any("terminalSends.list")) && slices.Contains(operations, any("terminalSends.answer"))
}

// readTerminalSends is the agent's sends to me: its results history joined
// with Core's open list.
func readTerminalSends(core *Core, me, agent string) ([]terminalSend, string) {
	page, err := core.API("requests.list", Obj("view", "results", "originatorId", agent, "recipientId", me, "limit", Num(terminalSendHistory)))
	if err != nil {
		return nil, err.Error()
	}
	items, _ := Arr(Path(page, "items"))
	var sends []terminalSend
	for _, item := range items {
		if send := terminalSendFromHistory(item); send != nil {
			sends = append(sends, *send)
		}
	}
	listed, err := core.API("terminalSends.list", Obj())
	if err != nil {
		return nil, err.Error()
	}
	open, _ := Arr(Path(listed, "sends"))
	for _, entry := range open {
		if sender, _ := Str(Path(entry, "senderId")); sender != agent {
			continue
		}
		request, ok := Str(Path(entry, "sendId"))
		if !ok {
			continue
		}
		if at := slices.IndexFunc(sends, func(send terminalSend) bool { return send.request == request }); at >= 0 {
			sends[at].refresh(entry)
		} else if send := terminalSendFromListed(entry); send != nil {
			sends = append(sends, *send)
		}
	}
	slices.SortStableFunc(sends, func(a, b terminalSend) int {
		if a.atMS != b.atMS {
			if a.atMS < b.atMS {
				return -1
			}
			return 1
		}
		return compareStrings(a.request, b.request)
	})
	return sends, ""
}

// terminalSends is the selected agent's sends and what the viewer did.
type terminalSends struct {
	supported *bool
	agent     *string
	readMS    *uint64
	sends     []terminalSend
	stale     bool
	answering *string
	refusals  map[string]string
	zoomed    map[string]bool
}

func (s *terminalSends) due(agent string, open []string, nowMS uint64) bool {
	if s.supported != nil && !*s.supported || s.answering != nil {
		return false
	}
	if s.agent == nil || *s.agent != agent || s.stale {
		return true
	}
	if s.readMS != nil && satSub(nowMS, *s.readMS) < terminalSendRereadMS {
		return false
	}
	for _, request := range open {
		if !slices.ContainsFunc(s.sends, func(send terminalSend) bool { return send.request == request }) {
			return true
		}
	}
	return slices.ContainsFunc(s.sends, func(send terminalSend) bool { return send.state == sendPendingState })
}

func (s *terminalSends) failed(agent string, nowMS uint64) {
	if s.agent == nil || *s.agent != agent {
		s.publish(agent, nil, nowMS)
	}
	s.readMS, s.stale = &nowMS, false
}

func (s *terminalSends) publish(agent string, sends []terminalSend, nowMS uint64) {
	if s.agent == nil || *s.agent != agent {
		s.refusals, s.zoomed = nil, nil
	}
	s.agent, s.readMS, s.stale = &agent, &nowMS, false
	maps.DeleteFunc(s.refusals, func(request, _ string) bool {
		return !slices.ContainsFunc(sends, func(send terminalSend) bool { return send.request == request && send.state == sendPendingState })
	})
	s.sends = sends
}

func (s *terminalSends) forAgent(agent string) []terminalSend {
	if s.agent != nil && *s.agent == agent {
		return s.sends
	}
	return nil
}

// terminalSendsDue is whether the conversation read should read the
// agent's sends, and what is known of Core's support.
func (a *boardApp) terminalSendsDue(agent string) (bool, *bool) {
	target := a.conversationTarget()
	if target == nil {
		return false, nil
	}
	var open []string
	waiting, _ := Arr(a.targetRow(*target).Get("waitingOnYou"))
	for _, item := range waiting {
		if request, ok := Str(Path(item, "requestId")); ok {
			open = append(open, request)
		}
	}
	return a.terminalSendState.due(agent, open, nowMS()), a.terminalSendState.supported
}

// terminalShown is what a transcript paints of the agent's sends.
type terminalShown struct {
	sends     []terminalSend
	answering *string
	refusals  map[string]string
	zoomed    map[string]bool
	waiting   map[string]uint64
}

func (s terminalShown) equal(other terminalShown) bool {
	return slices.EqualFunc(s.sends, other.sends, terminalSendEqual) && sameOptional(s.answering, other.answering) &&
		maps.Equal(s.refusals, other.refusals) && maps.Equal(s.zoomed, other.zoomed) && maps.Equal(s.waiting, other.waiting)
}

func terminalSendEqual(a, b terminalSend) bool {
	return a.request == b.request && a.atMS == b.atMS && a.memberID == b.memberID && sameOptional(a.member, b.member) &&
		sameOptional(a.terminal, b.terminal) && a.line == b.line && a.state == b.state && a.expiresAtMS == b.expiresAtMS &&
		sameU64(a.settledAtMS, b.settledAtMS) && sameOptional(a.failure, b.failure) && sameOptional(a.via, b.via)
}

func terminalMinutesLeft(send terminalSend, nowMS uint64) uint64 {
	return max((satSub(send.expiresAtMS, nowMS)+59_999)/60_000, 1)
}

func (a *boardApp) terminalSendsShown(agent string) terminalShown {
	sends := slices.Clone(a.terminalSendState.forAgent(agent))
	now := nowMS()
	waiting := map[string]uint64{}
	for _, send := range sends {
		if send.waiting(now) {
			waiting[send.request] = terminalMinutesLeft(send, now)
			a.clock.untilCeil(now, send.expiresAtMS, 60_000)
			a.clock.changesAt(send.expiresAtMS)
		}
	}
	return terminalShown{sends: sends, answering: a.terminalSendState.answering, refusals: maps.Clone(a.terminalSendState.refusals),
		zoomed: maps.Clone(a.terminalSendState.zoomed), waiting: waiting}
}

type terminalSendAction int

const (
	terminalAllow terminalSendAction = iota
	terminalDecline
	terminalZoom
)

func (action terminalSendAction) hint(zoomed bool) (string, string) {
	switch action {
	case terminalAllow:
		return "a", "Allow"
	case terminalDecline:
		return "d", "Decline"
	case terminalZoom:
		if zoomed {
			return "z", "fold line"
		}
	}
	return "z", "show whole line"
}

// terminalSendTarget is the link a card's action paints.
func terminalSendTarget(request string, action terminalSendAction) linkTarget {
	return linkTarget{kind: linkTerminalSend, value: request, actionID: uint64(action)}
}

// focusedTerminalSend is the send whose control holds the reader's focus.
func (a *boardApp) focusedTerminalSend() (string, bool) {
	focused := a.links.focused
	if focused == nil || !a.links.contains(*focused) || focused.target.kind != linkTerminalSend {
		return "", false
	}
	return focused.target.value, true
}

func (a *boardApp) linkPainted(target linkTarget) bool {
	return slices.ContainsFunc(a.links.hits, func(hit linkHit) bool { return hit.reader && hit.target.equal(target) })
}

// terminalSendKey is a, d or z on a focused card, or Esc leaving it.
func (a *boardApp) terminalSendKey(key tui.KeyEvent) bool {
	if key.Modifiers != 0 {
		return false
	}
	request, ok := a.focusedTerminalSend()
	if !ok {
		return false
	}
	switch {
	case key.Code.Kind == tui.KeyEsc:
		a.links.focused = nil
	case key.Code == tui.CharKey('a'):
		a.terminalSendAction(request, terminalAllow)
	case key.Code == tui.CharKey('d'):
		a.terminalSendAction(request, terminalDecline)
	case key.Code == tui.CharKey('z'):
		a.terminalSendAction(request, terminalZoom)
	default:
		return false
	}
	return true
}

func (a *boardApp) terminalSendAction(request string, action terminalSendAction) {
	s := &a.terminalSendState
	if action == terminalZoom {
		if s.zoomed[request] {
			delete(s.zoomed, request)
		} else {
			if s.zoomed == nil {
				s.zoomed = map[string]bool{}
			}
			s.zoomed[request] = true
		}
		return
	}
	at := slices.IndexFunc(s.sends, func(send terminalSend) bool { return send.request == request })
	if at < 0 || s.answering != nil || !s.sends[at].waiting(nowMS()) {
		return
	}
	if !a.linkPainted(terminalSendTarget(request, action)) {
		a.say("Show the whole line with z before you answer.")
		return
	}
	s.answering = &request
	delete(s.refusals, request)
	allow := action == terminalAllow
	a.submit("", func(core *Core) func(*boardApp) {
		settled, err := core.API("terminalSends.answer", Obj("sendId", request, "allow", allow, "via", terminalSendVia))
		return func(a *boardApp) { a.finishedTerminalSend(request, settled, err) }
	})
}

func (a *boardApp) finishedTerminalSend(request string, settled any, err *SquadError) {
	s := &a.terminalSendState
	s.answering, s.stale = nil, true
	if err != nil {
		if s.refusals == nil {
			s.refusals = map[string]string{}
		}
		s.refusals[request] = err.Message
		return
	}
	if at := slices.IndexFunc(s.sends, func(send terminalSend) bool { return send.request == request }); at >= 0 {
		s.sends[at].refresh(settled)
	}
}

// sendUnit is one shown character of a typed line; substituted marks a
// stand-in for one that would not show.
type sendUnit struct {
	text        string
	substituted bool
}

func unitsLine(units []sendUnit, code, substituted tui.Style) tui.Line {
	var spans []tui.Span
	run := ""
	var marked *bool
	flush := func() {
		style := code
		if marked != nil && *marked {
			style = substituted
		}
		spans = append(spans, tui.StyledSpan(run, style))
		run = ""
	}
	for _, unit := range units {
		if marked != nil && *marked != unit.substituted {
			flush()
		}
		held := unit.substituted
		marked = &held
		run += unit.text
	}
	if marked != nil {
		flush()
	}
	return tui.LineFromSpans(spans...)
}

// runOutline lifts the shared outline into the transcript's row stream
// (timeline.rs RunOutline).
type runOutline struct {
	top, bottom tui.Line
	edge        tui.Span
	inner       int
}

const (
	runOutlineLeft         = 1
	runOutlineContentStart = runOutlineLeft + 2
)

func liftRow(buffer *tui.Buffer, y uint16) tui.Line {
	var spans []tui.Span
	var last *tui.Style
	skip := 0
	for x := buffer.Area.X; x < buffer.Area.Right(); x++ {
		if skip > 0 {
			skip--
			continue
		}
		cell := buffer.At(x, y)
		skip = max(clistyle.DisplayWidth(cell.Symbol)-1, 0)
		style := tui.Style{Fg: cell.Fg, HasFg: true, Bg: cell.Bg, HasBg: true, AddModifier: cell.Modifier}
		if last != nil && *last == style {
			spans[len(spans)-1].Content += cell.Symbol
		} else {
			spans = append(spans, tui.StyledSpan(cell.Symbol, style))
		}
		held := style
		last = &held
	}
	return tui.LineFromSpans(spans...)
}

func newRunOutline(paint *convPaint, title, status string, mark *clistyle.Mark) *runOutline {
	width := max(paint.width-(runOutlineLeft+1), 0)
	inner := width - 4
	if inner <= 0 {
		return nil
	}
	ascii := paint.glyphs == clistyle.GlyphsASCII
	dash := "─"
	if ascii {
		dash = "-"
	}
	status = " " + strings.TrimRight(fit(singleLine(status), inner/2), " ") + " "
	spans := []tui.Span{tui.RawSpan(" ")}
	if mark != nil {
		glyph := mark.Glyph(paint.glyphs)
		if *mark == clistyle.MarkRunning && !ascii {
			glyph = feedbackGlyph(0, true)
		}
		role := clistyle.RoleAccent
		switch *mark {
		case clistyle.MarkDone:
			role = clistyle.RoleWorking
		case clistyle.MarkFailed:
			role = clistyle.RoleBlocked
		}
		spans = append(spans, tui.StyledSpan(glyph+" ", paint.look.role(role)))
	}
	used := func() int {
		total := 0
		for _, span := range spans {
			total += span.Width()
		}
		return total
	}
	textSpace := max((width-2)-(used()+clistyle.DisplayWidth(status)+1), 0)
	spans = append(spans, tui.RawSpan(strings.TrimRight(fit(title, textSpace), " ")), tui.RawSpan(" "))
	fill := max((width-2)-(used()+clistyle.DisplayWidth(status)), 0)
	border := paint.look.role(clistyle.RoleDim)
	spans = append(spans, tui.StyledSpan(strings.Repeat(dash, fill), border), tui.StyledSpan(status, paint.look.role(clistyle.RoleMuted)))
	area := tui.NewRect(0, 0, uint16(width), 3)
	buffer := tui.EmptyBuffer(area)
	tui.Outline{Title: tui.LineFromSpans(spans...), TitleStyle: paint.look.role(clistyle.RoleText), Border: border}.PaintNoted(area, buffer, tui.OutlineSquare, nil, ascii)
	return &runOutline{top: liftRow(buffer, 0), bottom: liftRow(buffer, 2), edge: tui.StyledSpan(buffer.At(0, 1).Symbol, border), inner: inner}
}

func (o *runOutline) line(paint *convPaint, line tui.Line, links []paintedLink) {
	paint.line(tui.LineFromSpans(append([]tui.Span{tui.RawSpan(strings.Repeat(" ", runOutlineLeft))}, line.Spans...)...), links, "")
}

func (o *runOutline) body(paint *convPaint, line tui.Line, links []paintedLink, fill tui.Style) {
	padding := max(o.inner-line.Width(), 0)
	spans := append([]tui.Span{o.edge, tui.RawSpan(" ")}, line.Spans...)
	spans = append(spans, tui.StyledSpan(strings.Repeat(" ", padding), fill), tui.RawSpan(" "), o.edge)
	o.line(paint, tui.LineFromSpans(spans...), links)
}

func (o *runOutline) actions(paint *convPaint, spans *[]tui.Span, links *[]paintedLink) {
	if len(*spans) == 0 {
		return
	}
	held := (*spans)[:len(*spans)-1]
	o.body(paint, tui.LineFromSpans(held...), *links, tui.Style{})
	*spans, *links = nil, nil
}

// timelineTerminalSend paints one send: a waiting card or its outcome.
func (s *convSession) timelineTerminalSend(paint *convPaint, send terminalSend) {
	context := s.context
	member := send.memberID
	if send.member != nil {
		member = *send.member
	}
	terminal := "terminal"
	if send.terminal != nil {
		terminal = *send.terminal
	}
	place := member + " › " + terminal
	minutes, waiting := s.terminal.waiting[send.request]
	at := send.expiresAtMS
	if send.settledAtMS != nil {
		at = *send.settledAtMS
	}
	if waiting {
		at = send.atMS
	}
	paint.header(exchangeSender{name: context.name}, context.reader, paint.clock.stamp("", &at), false, 0, "request "+send.request)
	if waiting {
		s.terminalSendCard(paint, send, place, minutes)
	} else {
		terminalSendOutcome(paint, send, place)
	}
}

func (s *convSession) terminalSendCard(paint *convPaint, send terminalSend, place string, minutes uint64) {
	shown := s.terminal
	answering := shown.answering != nil && *shown.answering == send.request
	refusal, refused := shown.refusals[send.request]
	mark, heading := clistyle.MarkDecision, "Waiting for you"
	switch {
	case answering:
		mark, heading = clistyle.MarkRunning, "Sending your answer"
	case refused:
		mark, heading = clistyle.MarkFailed, "Answer not delivered"
	}
	status := fmt.Sprintf("expires in %d min", minutes)
	title := s.context.name + " wants to type one line into " + place
	outline := newRunOutline(paint, heading, status, &mark)
	if outline == nil {
		paint.caption(title + " · " + status)
		return
	}
	outline.line(paint, outline.top, nil)
	paint.chrome()
	look := paint.look
	muted := look.role(clistyle.RoleMuted)
	for _, line := range wrapStyled(tui.StyledLine(title, look.role(clistyle.RoleText).WithModifier(tui.ModifierBold)), outline.inner) {
		outline.body(paint, line, nil, tui.Style{})
	}
	code := look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack))
	substituted := code.Patch(look.role(clistyle.RoleWaiting))
	var rows []tui.Line
	for _, row := range hardWrap(visibleUnits(send.line), outline.inner) {
		rows = append(rows, unitsLine(row, code, substituted))
	}
	zoomed := shown.zoomed[send.request]
	folded := len(rows) > terminalSendFoldedRow && !zoomed
	hidden := max(len(rows)-terminalSendFoldedRow, 0)
	if folded {
		rows = rows[:terminalSendFoldedRow]
	}
	for _, line := range rows {
		outline.body(paint, line, nil, code)
	}
	note := tui.StyledLine("Only this line is typed, then Enter.", muted)
	if folded {
		word := "rows"
		if hidden == 1 {
			word = "row"
		}
		note = tui.StyledLine(fmt.Sprintf("%s %d more %s of this line · show all of it to answer", clistyle.MarkWarning.Glyph(paint.glyphs), hidden, word),
			look.role(clistyle.RoleWaiting))
	}
	for _, line := range wrapStyled(note, outline.inner) {
		outline.body(paint, line, nil, tui.Style{})
	}
	if refused {
		for _, line := range wrapStyled(tui.StyledLine(refusal, look.role(clistyle.RoleBlocked)), outline.inner) {
			outline.body(paint, line, nil, tui.Style{})
		}
	}
	if !paint.readOnly && !answering {
		actions := []terminalSendAction{terminalAllow, terminalDecline}
		switch {
		case folded:
			actions = []terminalSendAction{terminalZoom}
		case hidden > 0:
			actions = append(actions, terminalZoom)
		}
		var spans []tui.Span
		var links []paintedLink
		column := 0
		for _, action := range actions {
			key, word := action.hint(zoomed)
			keycap := keycapSpan(key, false, look)
			width := keycap.Width() + 1 + clistyle.DisplayWidth(word)
			if column+width > outline.inner && len(spans) > 0 {
				outline.actions(paint, &spans, &links)
				column = 0
			}
			if width > outline.inner {
				continue
			}
			spans = append(spans, keycap, tui.RawSpan(" "), tui.StyledSpan(word, muted))
			links = append(links, paintedLink{column: column + runOutlineContentStart, width: width, target: terminalSendTarget(send.request, action)})
			spans = append(spans, tui.RawSpan("  "))
			column += width + 2
		}
		outline.actions(paint, &spans, &links)
	}
	outline.line(paint, outline.bottom, nil)
	paint.chrome()
}

func terminalSendOutcome(paint *convPaint, send terminalSend, place string) {
	look := paint.look
	glyph := func(mark clistyle.Mark) string { return mark.Glyph(paint.glyphs) }
	var outcome string
	var role clistyle.Role
	switch send.state {
	case sendTypedState, sendAllowedState:
		outcome, role = glyph(clistyle.MarkDone)+" Allowed", clistyle.RoleWorking
	case sendDeniedState:
		outcome, role = glyph(clistyle.MarkFailed)+" Declined", clistyle.RoleBlocked
	case sendFailedState:
		failure := "UNKNOWN"
		if send.failure != nil {
			failure = *send.failure
		}
		outcome, role = glyph(clistyle.MarkFailed)+" Not typed: "+failure, clistyle.RoleBlocked
	default:
		outcome, role = glyph(clistyle.MarkOffline)+" Expired", clistyle.RoleMuted
	}
	muted := look.role(clistyle.RoleMuted)
	spans := []tui.Span{tui.StyledSpan(outcome, look.role(role)), tui.StyledSpan(" · "+place, muted)}
	if send.via != nil {
		spans = append(spans, tui.StyledSpan(" · "+*send.via, muted))
	}
	if send.state == sendTypedState || send.state == sendAllowedState {
		spans = append(spans, tui.StyledSpan(" · ", muted))
		code := look.role(clistyle.RoleCode)
		spans = append(spans, unitsLine(visibleUnits(send.line), code, code.Patch(look.role(clistyle.RoleWaiting))).Spans...)
	}
	for _, line := range wrapStyled(tui.LineFromSpans(spans...), max(paint.width-bodyIndent, 1)) {
		paint.line(exchangeBody(line, look), nil, "")
	}
}

func (s terminalShown) send(request string) *terminalSend {
	for index := range s.sends {
		if s.sends[index].request == request {
			return &s.sends[index]
		}
	}
	return nil
}
