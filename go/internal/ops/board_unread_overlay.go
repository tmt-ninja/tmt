package ops

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Unread overlay (unread_overlay.rs): stable rows of a scope's unread
// answers and one selected detail. List previews never acknowledge; the
// detail's painted body feeds the exact-revision writer. Loading and failed
// reads grant no evidence.

type unreadScopeKind int

const (
	unreadAll unreadScopeKind = iota
	unreadMember
	unreadGroup
)

// unreadScope is which members' unread an open overlay lists.
type unreadScope struct {
	kind    unreadScopeKind
	members []string
}

// unreadPageRead is one bounded continuation of the answers pages.
type unreadPageRead struct {
	actor  string
	before any
}

func (r unreadPageRead) equal(other unreadPageRead) bool {
	return r.actor == other.actor && Equal(r.before, other.before)
}

func (r unreadPageRead) read(core *Core) (*unreadPage, string) {
	document, err := core.API("requests.list", Obj("originatorId", r.actor, "view", "answers", "limit", Num(unreadAnswersLimit), "before", r.before))
	if err != nil {
		return nil, err.Error()
	}
	page := readUnreadPage(r.actor, document)
	if page == nil {
		return nil, "Unread continuation returned malformed answer metadata"
	}
	if page.nextBefore != nil {
		at, request := cursorKey(page.nextBefore)
		beforeAt, beforeRequest := cursorKey(r.before)
		if at > beforeAt || at == beforeAt && request >= beforeRequest {
			return nil, "Unread continuation did not advance"
		}
	}
	return page, ""
}

func cursorKey(cursor any) (uint64, string) {
	at, _ := U64(Path(cursor, "answeredAtMs"))
	request, _ := Str(Path(cursor, "requestId"))
	return at, request
}

// unreadHit is a painted unread count that opens the overlay; nil target is
// everyone.
type unreadHit struct {
	area   tui.Rect
	target *OpsTarget
}

type unreadTextKind int

const (
	unreadTextWaiting unreadTextKind = iota
	unreadTextFailed
	unreadTextMissing
	unreadTextUnavailable
	unreadTextFound
)

type unreadText struct {
	kind      unreadTextKind
	text      string
	truncated bool
}

// unreadPlace is where Unread was when Esc closed it.
type unreadPlace struct {
	members []string
	key     markKey
	detail  bool
}

type unreadConfirmation struct {
	actor   string
	members []string
	answers []unreadAnswer
	before  any
}

type unreadOverlay struct {
	session uint64
	actor   *string
	members []string
	// items are every answer shown since the overlay opened; order is how
	// they show: sorted on opening, later arrivals appended.
	items     map[markKey]unreadAnswer
	order     []markKey
	pages     map[string]paneObservation
	asked     map[string]bool
	failed    map[string]bool
	visible   map[string]bool
	scroll    tui.ScrollState
	painted   []answerBody
	list      tui.ListState
	listFrame *tui.ListFrame
	hover     *int
	narrow    bool
	// detailOpen is the narrow detail screen; detailFocus the wide detail.
	detailOpen, detailFocus bool
	confirmation            *unreadConfirmation
	confirmState            tui.DialogState
	confirmHits             tui.DialogHits
	// more: Core holds older unread answers than the page the board keeps.
	more               bool
	before, nextBefore any
	pageFailed         bool
	// reading is a read in flight for this overlay; outer the last paint.
	reading bool
	outer   *tui.Rect
}

func newUnreadOverlay(session uint64, members []string) *unreadOverlay {
	return &unreadOverlay{session: session, members: members, items: map[markKey]unreadAnswer{}, pages: map[string]paneObservation{},
		asked: map[string]bool{}, failed: map[string]bool{}, visible: map[string]bool{}}
}

func (o *unreadOverlay) merge(page *unreadPage, continuation bool, local *unreadLocal) {
	opening := len(o.order) == 0
	var arrived []markKey
	for _, member := range o.members {
		for _, answer := range page.answers(member) {
			key := markKey{member, answer.request}
			if held, ok := o.items[key]; ok {
				if fresher(answer, held) {
					o.items[key] = answer
					delete(o.pages, member)
					delete(o.asked, member)
					delete(o.failed, member)
				} else if answer.revision == held.revision && answer.acknowledged {
					held.acknowledged = true
					o.items[key] = held
				}
			} else if !answer.acknowledged || local != nil && local.contains(page.actor, answer) {
				o.items[key] = answer
				arrived = append(arrived, key)
			}
		}
	}
	// members is in list order, so the opening keeps the list's grouping.
	position := func(key markKey) int {
		if opening {
			return slices.Index(o.members, key.member)
		}
		return -1
	}
	slices.SortStableFunc(arrived, func(a, b markKey) int {
		if pa, pb := position(a), position(b); pa != pb {
			return pa - pb
		}
		if at, bt := o.items[a].answeredAtMS, o.items[b].answeredAtMS; at != bt {
			if at < bt {
				return -1
			}
			return 1
		}
		return compareStrings(a.request, b.request)
	})
	// A member whose text was read is read again for its late answer.
	for _, key := range arrived {
		if _, failed := o.failed[key.member]; !failed {
			delete(o.asked, key.member)
		}
	}
	o.order = append(o.order, arrived...)
	rows := make([]tui.ListRow, len(o.order))
	for index := range o.order {
		rows[index] = tui.ListRow{ID: "answer-" + strconv.Itoa(index)}
	}
	_ = o.list.Reconcile(rows)
	if continuation {
		o.nextBefore = page.nextBefore
		o.more = o.nextBefore != nil
	}
}

func (o *unreadOverlay) answers(actor, member string) []unreadAnswer {
	if o.actor == nil || *o.actor != actor {
		return nil
	}
	var answers []unreadAnswer
	for _, key := range o.sortedKeys() {
		if key.member == member {
			answers = append(answers, o.items[key])
		}
	}
	return answers
}

func (o *unreadOverlay) sortedKeys() []markKey {
	return unreadMarks(o.items).sortedKeys()
}

// syncMarked merges local marks and the head page, keeping old marks in
// the same grouping and time order as the head's entries.
func (o *unreadOverlay) syncMarked(actor string, local *unreadLocal, head *unreadPage) {
	if o.actor == nil || *o.actor != actor {
		return
	}
	answers := map[markKey]unreadAnswer{}
	for _, member := range o.members {
		for _, answer := range local.answers(actor, member) {
			answers[markKey{member, answer.request}] = answer
		}
		if head != nil {
			for _, answer := range head.answers(member) {
				key := markKey{member, answer.request}
				marked, ok := answers[key]
				if !ok || answer.revision > marked.revision || answer.revision == marked.revision && (answer.kind != answerUnknown || marked.kind == answerUnknown) {
					answers[key] = answer
				}
			}
		}
	}
	page := &unreadPage{actor: actor, replies: map[string][]unreadAnswer{}}
	for _, key := range unreadMarks(answers).sortedKeys() {
		page.replies[key.member] = append(page.replies[key.member], answers[key])
	}
	if head != nil {
		page.nextBefore = head.nextBefore
	}
	o.merge(page, head != nil && o.before == nil, local)
}

// additionalCount is older unread the overlay holds beyond the head page.
func (o *unreadOverlay) additionalCount(page *unreadPage, member string) unreadCount {
	if o.actor == nil || *o.actor != page.actor {
		return unreadCount{}
	}
	var count unreadCount
	for _, answer := range o.items {
		if answer.member == member && !answer.acknowledged && page.answer(member, answer.request) == nil {
			count.total++
		}
	}
	count.more = count.total > 0 && o.more
	return count
}

// nextPage: metadata reads wait until everything shown is read, and a
// failed read stays stopped until the overlay reopens.
func (o *unreadOverlay) nextPage(actor string) *unreadPageRead {
	if o.actor == nil || *o.actor != actor || o.pageFailed || o.nextBefore == nil {
		return nil
	}
	for _, answer := range o.items {
		if !answer.acknowledged {
			return nil
		}
	}
	return &unreadPageRead{actor: actor, before: o.nextBefore}
}

func (o *unreadOverlay) acknowledged(completed ackCompleted) {
	for _, item := range completed.items {
		key := keyOfMark(item.answer)
		if answer, ok := o.items[key]; ok {
			if !answer.settle(item.answer, item.outcome) {
				// Keep the painted block but never offer it again.
				answer.acknowledged = true
			}
			o.items[key] = answer
		}
	}
}

// shownMembers are the members with something to show, in list order.
func (o *unreadOverlay) shownMembers() []string {
	var shown []string
	for _, member := range o.members {
		for key := range o.items {
			if key.member == member {
				shown = append(shown, member)
				break
			}
		}
	}
	return shown
}

func (o *unreadOverlay) ordered() []unreadAnswer {
	var answers []unreadAnswer
	for _, key := range o.order {
		if answer, ok := o.items[key]; ok {
			answers = append(answers, answer)
		}
	}
	return answers
}

// nextRead prefers the selected detail's older page, then each shown
// member's head page once, starting at the selection.
func (o *unreadOverlay) nextRead() (string, bool) {
	selected := o.selectedAnswer()
	actor := ""
	if o.actor != nil {
		actor = *o.actor
	}
	if o.detailVisible() && selected != nil {
		if observation, ok := o.pages[selected.member]; ok && observation.kind == observationObserved &&
			o.text(actor, *selected).kind == unreadTextMissing && observation.page.timeline != nil && observation.page.cursor() != nil {
			return selected.member, true
		}
	}
	members := o.shownMembers()
	if selected != nil {
		if at := slices.Index(members, selected.member); at >= 0 {
			members = append(members[at:], members[:at]...)
		}
	}
	for _, member := range members {
		if !o.asked[member] {
			return member, true
		}
	}
	return "", false
}

func (o *unreadOverlay) arrivedRead(member string, observation paneObservation) {
	o.asked[member] = true
	if observation.kind == observationUnavailable {
		o.failed[member] = false
	}
	o.pages[member] = observation
}

// retryScrolledBack asks a failed read again once the reader scrolled away
// from its answers and back.
func (o *unreadOverlay) retryScrolledBack() {
	for member, away := range o.failed {
		switch {
		case !o.visible[member]:
			o.failed[member] = true
		case away:
			delete(o.failed, member)
			delete(o.asked, member)
			delete(o.pages, member)
		}
	}
}

func (o *unreadOverlay) selectedIndex() (int, bool) {
	id, ok := o.list.Selected()
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(strings.TrimPrefix(id, "answer-"))
	return index, err == nil && strings.HasPrefix(id, "answer-")
}

func (o *unreadOverlay) selectedAnswer() *unreadAnswer {
	index, ok := o.selectedIndex()
	if !ok || index >= len(o.order) {
		return nil
	}
	answer, held := o.items[o.order[index]]
	if !held {
		return nil
	}
	return &answer
}

func (o *unreadOverlay) place() *unreadPlace {
	index, ok := o.selectedIndex()
	if !ok || index >= len(o.order) {
		return nil
	}
	return &unreadPlace{members: o.members, key: o.order[index], detail: o.detailOpen}
}

// restore reopens on place when the same scope still holds its answer.
func (o *unreadOverlay) restore(place *unreadPlace) {
	if !slices.Equal(place.members, o.members) {
		return
	}
	index := slices.Index(o.order, place.key)
	if index < 0 {
		return
	}
	o.list.Select("answer-" + strconv.Itoa(index))
	o.detailOpen, o.detailFocus = place.detail, place.detail
	o.selectionChanged()
}

func (o *unreadOverlay) selectionChanged() {
	o.scroll.Step(tui.TopStep())
	o.painted, o.hover = nil, nil
}

func (o *unreadOverlay) detailVisible() bool { return !o.narrow || o.detailOpen }

func countOf(count int, word string) string {
	if count == 1 {
		return strconv.Itoa(count) + " " + word
	}
	return strconv.Itoa(count) + " " + word + "s"
}

func (o *unreadOverlay) title(names func(string) string) string {
	answers, members := len(o.items), len(o.shownMembers())
	switch {
	case members == 0:
		return "Unread"
	case len(o.members) == 1:
		return "Unread · " + names(o.members[0]) + " · " + countOf(answers, "answer")
	}
	return "Unread · " + countOf(answers, "answer") + " from " + countOf(members, "agent")
}

func (o *unreadOverlay) text(actor string, answer unreadAnswer) unreadText {
	observation, ok := o.pages[answer.member]
	switch {
	case !ok || observation.kind == observationPending:
		return unreadText{kind: unreadTextWaiting}
	case observation.kind == observationUnavailable:
		return unreadText{kind: unreadTextFailed}
	}
	return unreadTextOf(observation.page, actor, answer)
}

func (o *unreadOverlay) invalidate() {
	o.listFrame, o.hover, o.painted = nil, nil, nil
	o.confirmHits = tui.DialogHits{}
	o.scroll.Update(tui.Rect{}, o.scroll.Content(), nil)
}

// unreadTextOf is one answer's text in a member's loaded answers: the reply
// to the request for a final, the turn acknowledging it for a turn.
func unreadTextOf(page *recentPage, actor string, answer unreadAnswer) unreadText {
	if page == nil || page.timeline == nil {
		return unreadText{kind: unreadTextMissing}
	}
	timeline := page.timeline
	for _, entry := range timeline.entries {
		switch {
		case entry.kind == timelineReply && answer.kind == answerFinal && entry.request == answer.request:
			if entry.body == nil {
				return unreadText{kind: unreadTextUnavailable}
			}
			return unreadText{kind: unreadTextFound, text: entry.body.text, truncated: entry.body.truncated}
		case entry.kind == timelineFinal && answer.kind == answerTurn && slices.ContainsFunc(entry.acknowledgements, func(key timelineAcknowledgement) bool {
			return key.identity == actor && key.request == answer.request
		}):
			item, ok := timeline.responses[entry.responseID]
			if !ok || !entry.available {
				return unreadText{kind: unreadTextUnavailable}
			}
			return unreadText{kind: unreadTextFound, text: item.text, truncated: item.truncated}
		}
	}
	return unreadText{kind: unreadTextMissing}
}

func (o *unreadOverlay) prompt(actor string, answer unreadAnswer) (string, bool) {
	observation, ok := o.pages[answer.member]
	if !ok || observation.kind != observationObserved || observation.page.timeline == nil {
		return "", false
	}
	for _, entry := range observation.page.timeline.entries {
		if entry.kind == timelineInputKind && entry.input.request == answer.request && entry.input.sender.identity != nil &&
			*entry.input.sender.identity == actor {
			if entry.input.body == nil {
				return "", false
			}
			return entry.input.body.text, true
		}
	}
	return "", false
}

func unreadFirstLine(text string) string {
	line := ""
	for _, candidate := range strings.Split(text, "\n") {
		if strings.TrimSpace(candidate) != "" {
			line = candidate
			break
		}
	}
	if runes := []rune(line); len(runes) > 512 {
		line = string(runes[:512])
	}
	return sanitize(line)
}

// unreadCaption is a detail caption; its dim style is the line's and the
// feedback gutter keeps only spans, so it paints unstyled as natively.
func unreadCaption(text string, _ Look) tui.Line {
	return feedbackLineIndent(tui.LineFromSpans(tui.RawSpan(text)))
}

// buildDetail is the selected answer's header, prompt and body; body is the
// range that counts as seen.
func (o *unreadOverlay) buildDetail(a *boardApp, actor string, width int) ([]tui.Line, [2]int) {
	look := a.look
	answer := o.selectedAnswer()
	if answer == nil {
		return nil, [2]int{}
	}
	now := nowMS()
	age := ageStamp(a.clock.age(now, answer.answeredAtMS))
	stamp := "in turn · " + age
	if a.localZone != nil {
		stamp = "in turn · " + a.clock.timeIn(answer.answeredAtMS, now, a.localZone) + " · " + age
	}
	lines := []tui.Line{exchangeHeader(exchangeSender{name: a.memberLabel(answer.member)}, "you", stamp, false, width, look)}
	prompt := "request text unavailable"
	if text, ok := o.prompt(actor, *answer); ok {
		prompt = unreadFirstLine(text)
	}
	lines = append(lines, tui.StyledLine(" re: "+prompt, look.role(clistyle.RoleDim)), tui.Line{})
	start := len(lines)
	text := o.text(actor, *answer)
	switch text.kind {
	case unreadTextFound:
		mapped := renderConversation(sanitize(text.text), max(width-bodyIndent, 1), look, &a.references, nil)
		for _, line := range mapped.lines {
			lines = append(lines, exchangeBody(line, look))
		}
		if text.truncated {
			lines = append(lines, unreadCaption(clistyle.MarkWarning.Glyph(a.glyphs())+" answer truncated · full text in the agent's pane", look))
		}
	case unreadTextWaiting:
		lines = append(lines, unreadCaption("Loading answers…", look))
	case unreadTextFailed:
		lines = append(lines, unreadCaption("✕ Answers unavailable · r retry", look))
	case unreadTextMissing:
		lines = append(lines, unreadCaption("○ answer not loaded · open it in chat", look))
	case unreadTextUnavailable:
		lines = append(lines, unreadCaption("○ reply text unavailable", look))
	}
	if text.kind == unreadTextWaiting || text.kind == unreadTextFailed {
		return lines, [2]int{}
	}
	return lines, [2]int{start, len(lines)}
}

func (o *unreadOverlay) renderList(buffer *tui.Buffer, a *boardApp, actor string, area tui.Rect) {
	look := a.look
	now := nowMS()
	ordered := o.ordered()
	selected, hasSelected := o.selectedIndex()
	type listLine struct {
		index int
		line  tui.Line
	}
	var lines []listLine
	var positions [][2]int
	current := ""
	for index, answer := range ordered {
		if index == 0 || current != answer.member {
			if index > 0 {
				lines = append(lines, listLine{-1, tui.Line{}})
			}
			current = answer.member
			count := 0
			for _, other := range ordered {
				if other.member == answer.member {
					count++
				}
			}
			lines = append(lines, listLine{-1, tui.StyledLine("── "+a.memberLabel(answer.member)+" · "+strconv.Itoa(count), look.role(clistyle.RoleMuted))})
		}
		var preview string
		switch text := o.text(actor, answer); text.kind {
		case unreadTextFound:
			preview = unreadFirstLine(text.text)
		case unreadTextWaiting:
			preview = "Loading answers…"
		case unreadTextFailed:
			preview = "✕ Answers unavailable · r retry"
		case unreadTextMissing:
			preview = "○ answer not loaded"
		case unreadTextUnavailable:
			preview = "○ reply text unavailable"
		}
		read := !a.answerUnread(actor, answer)
		mark, markRole := "● Unread", clistyle.RoleUnread
		if read {
			mark, markRole = "○ Read", clistyle.RoleDim
		}
		chosen := hasSelected && selected == index
		background := look.role(clistyle.RoleText)
		if chosen || o.hover != nil && *o.hover == index {
			background = look.selection()
		}
		rowBackground := background
		rowBackground.HasFg = false
		pointer := "  "
		if chosen {
			pointer = "▸ "
		}
		line := tui.LineFromSpans(
			tui.StyledSpan(pointer, look.role(clistyle.RoleAccent).Patch(rowBackground)),
			tui.StyledSpan(clistyle.Fit(mark, 8, clistyle.AlignLeft, clistyle.TruncateEnd)+" ", look.role(markRole).Patch(rowBackground)),
			tui.StyledSpan(a.clock.age(now, answer.answeredAtMS)+" · ", look.role(clistyle.RoleDim).Patch(rowBackground)),
		)
		preview = clistyle.Fit(preview, max(int(area.Width)-line.Width(), 0), clistyle.AlignLeft, clistyle.TruncateEnd)
		line.Spans = append(line.Spans, tui.StyledSpan(preview, look.role(clistyle.RoleText).Patch(rowBackground)))
		if pad := int(area.Width) - line.Width(); pad > 0 {
			line.Spans = append(line.Spans, tui.StyledSpan(strings.Repeat(" ", pad), background))
		}
		positions = append(positions, [2]int{index, len(lines)})
		lines = append(lines, listLine{index, line})
	}
	if len(lines) == 0 {
		label := "No unread"
		switch {
		case o.pageFailed:
			label = "✕ Older answers unavailable · r retry"
		case o.more:
			label = "Loading older answers…"
		}
		lines = append(lines, listLine{-1, tui.StyledLine(label, look.role(clistyle.RoleDim))})
	}
	var selectedRange *tui.LineRange
	for _, position := range positions {
		if hasSelected && position[0] == selected {
			selectedRange = &tui.LineRange{Start: position[1], End: position[1] + 1}
		}
	}
	o.list.Scroll.Update(area, len(lines), selectedRange)
	offset := o.list.Scroll.Offset()
	for row := 0; row < int(area.Height) && offset+row < len(lines); row++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(row), area.Width, 1), lines[offset+row].line)
	}
	var geometry []tui.RowGeometry
	for _, position := range positions {
		at := position[1]
		visible := tui.Rect{}
		if at >= offset && at < offset+int(area.Height) {
			visible = tui.NewRect(area.X, area.Y+uint16(at-offset), area.Width, 1)
		}
		geometry = append(geometry, tui.RowGeometry{ID: "answer-" + strconv.Itoa(position[0]), Lines: tui.LineRange{Start: at, End: at + 1}, Visible: visible})
	}
	o.listFrame = &tui.ListFrame{Rows: slices.Clone(o.list.Rows()), Geometry: geometry, Viewport: area, Offset: offset}
}

func (o *unreadOverlay) renderDetail(buffer *tui.Buffer, a *boardApp, actor string, area tui.Rect) {
	lines, body := o.buildDetail(a, actor, int(area.Width))
	o.scroll.Update(area, len(lines), nil)
	offset := o.scroll.Offset()
	end := offset + int(area.Height)
	for row := 0; row < int(area.Height) && offset+row < len(lines); row++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(row), area.Width, 1), lines[offset+row])
	}
	answer := o.selectedAnswer()
	if body[0] < end && body[1] > offset && !area.IsEmpty() && answer != nil && answer.kind != answerUnknown {
		o.painted = append(o.painted, answerBody{actor: actor, member: answer.member, request: answer.request, kind: answer.kind,
			atMS: ptr(answer.answeredAtMS), revision: ptr(answer.revision)})
	}
	if answer != nil {
		o.visible[answer.member] = true
	}
}

func unreadConfirmButtons(enabled bool) []tui.Button {
	return []tui.Button{tui.PrimaryButton("Mark all read").WithEnabled(enabled), tui.SecondaryButton("Cancel").WithEnabled(enabled)}
}

func (o *unreadOverlay) renderConfirmation(buffer *tui.Buffer, a *boardApp, body tui.Rect) {
	if o.confirmation == nil {
		return
	}
	look := a.look
	dialog := tui.Dialog{Title: "Mark all read", Kind: tui.DialogConfirm, Placement: tui.PlacementCenter, Buttons: unreadConfirmButtons(true)}
	areas := dialog.Areas(body, [2]uint16{70, 7}, false)
	ready := areas.Content.Width >= 30 && areas.Content.Height >= 3
	if !ready {
		dialog.Buttons = nil
	}
	o.confirmHits = dialog.Paint(areas, &o.confirmState, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	if !ready {
		tui.PaintLeft(buffer, areas.Footer, tui.StyledLine("Enlarge terminal · Esc cancels", look.role(clistyle.RoleDim)))
		return
	}
	count := len(o.confirmation.members)
	for row, text := range []string{"Mark all unread answers read?", "Scope: " + countOf(count, "agent"), "Includes older answers."} {
		tui.PaintLeft(buffer, tui.NewRect(areas.Content.X, areas.Content.Y+uint16(row), areas.Content.Width, 1), tui.StyledLine(text, look.role(clistyle.RoleText)))
	}
}

func (o *unreadOverlay) render(buffer *tui.Buffer, a *boardApp, body tui.Rect) {
	o.painted, o.listFrame, o.outer = nil, nil, nil
	o.visible = map[string]bool{}
	if a.view == nil || a.view.meID == nil || o.actor == nil || *o.actor != *a.view.meID {
		return
	}
	actor := *o.actor
	look := a.look
	o.narrow = body.Width < 100
	modal := tui.Modal{Title: o.title(a.memberLabel), Placement: tui.PlacementBody}
	areas := modal.Areas(body, [2]uint16{body.Width, body.Height}, true, true)
	o.outer = &areas.Outer
	modal.Paint(areas, buffer, look.Theme, look.Depth)
	if o.narrow && o.detailOpen {
		o.renderDetail(buffer, a, actor, areas.Content)
	} else {
		listWidth := areas.Content.Width
		if !o.narrow {
			listWidth = min(uint16(uint32(body.Width)*2/5), 58, areas.Content.Width)
		}
		list := tui.NewRect(areas.Content.X, areas.Content.Y, listWidth, areas.Content.Height)
		o.renderList(buffer, a, actor, list)
		if !o.narrow {
			right := tui.NewRect(list.Right()+1, areas.Content.Y, satSub16(areas.Content.Width, listWidth+1), areas.Content.Height)
			for row := uint16(0); row < areas.Content.Height; row++ {
				tui.PaintLeft(buffer, tui.NewRect(list.Right(), areas.Content.Y+row, 1, 1), tui.StyledLine("│", look.role(clistyle.RoleDim)))
			}
			o.renderDetail(buffer, a, actor, right)
		}
	}
	unread := 0
	for _, answer := range o.items {
		if a.answerUnread(actor, answer) {
			unread++
		}
	}
	tui.PaintLeft(buffer, areas.Position, tui.StyledLine("● "+strconv.Itoa(unread)+" unread · ○ "+strconv.Itoa(len(o.items)-unread)+" read", look.role(clistyle.RoleDim)))
	switch {
	case o.pageFailed:
		tui.PaintLeft(buffer, areas.Status, tui.StyledLine("✕ Older answers unavailable · r retry", look.role(clistyle.RoleBlocked)))
	case o.more:
		tui.PaintLeft(buffer, areas.Status, tui.StyledLine("○ Older unread answers are not loaded · they appear as these are read", look.role(clistyle.RoleDim)))
	}
	footer := "↑↓ choose · Enter chat · r toggle read · a all read · → read detail · Esc close"
	switch {
	case o.narrow && !o.detailOpen:
		footer = "↑↓ choose · Enter read · r toggle read · a all read · Esc close"
	case o.narrow:
		footer = "↑↓ PgUp PgDn scroll · Enter chat · r read · a all read · ← list · Esc close"
	}
	tui.PaintLeft(buffer, areas.Footer, tui.StyledLine(tui.FitFooter(footer, " · ", int(areas.Footer.Width)), look.role(clistyle.RoleDim)))
	if o.confirmation != nil {
		o.painted = nil
		o.renderConfirmation(buffer, a, body)
	}
}

// pointer moves the list hover; true when it changed.
func (o *unreadOverlay) pointer(at *tui.Position) bool {
	var next *int
	if at != nil && o.confirmation == nil && o.listFrame != nil && o.listFrame.Offset == o.list.Scroll.Offset() &&
		slices.Equal(o.listFrame.Rows, o.list.Rows()) {
		for _, row := range o.listFrame.Geometry {
			if row.Visible.Contains(*at) {
				if index, err := strconv.Atoi(strings.TrimPrefix(row.ID, "answer-")); err == nil {
					next = &index
				}
				break
			}
		}
	}
	changed := (next == nil) != (o.hover == nil) || next != nil && *next != *o.hover
	o.hover = next
	return changed
}

// The board side (unread_overlay.rs impl App).

func (a *boardApp) memberLabel(member string) string {
	if snapshot := a.snapshot(); snapshot != nil {
		if held := snapshot.Roster.Members[member]; held != nil {
			return held.Name
		}
	}
	return "agent"
}

func (a *boardApp) answerUnread(actor string, answer unreadAnswer) bool {
	return !answer.acknowledged || a.unread.local.contains(actor, answer)
}

// unreadScopeMembers are the scope's members in the Agents list's order.
func (a *boardApp) unreadScopeMembers(scope unreadScope) []string {
	var listed []string
	for _, row := range a.rows() {
		if row.Target.Kind == TargetMember {
			listed = append(listed, row.Target.Identity)
		}
	}
	var members []string
	switch scope.kind {
	case unreadAll:
		if snapshot := a.snapshot(); snapshot != nil {
			members = slices.Sorted(maps.Keys(snapshot.Roster.Members))
		}
	default:
		members = slices.Clone(scope.members)
	}
	position := func(member string) int {
		if at := slices.Index(listed, member); at >= 0 {
			return at
		}
		return len(listed)
	}
	slices.SortStableFunc(members, func(x, y string) int { return position(x) - position(y) })
	return slices.Compact(members)
}

func (a *boardApp) pushUnreadHit(area tui.Rect, target *OpsTarget) {
	if !area.IsEmpty() {
		a.unreadHits = append(a.unreadHits, unreadHit{area: area, target: target})
	}
}

// pushUnreadRowHit records a row's state count when it has one.
func (a *boardApp) pushUnreadRowHit(area tui.Rect, target OpsTarget) {
	if a.unreadCounted && a.unreadTarget(target).total > 0 {
		a.pushUnreadHit(area, &target)
	}
}

// paintUnreadHover marks the painted count under the pointer as a control.
func (a *boardApp) paintUnreadHover(buffer *tui.Buffer) {
	area := a.unreadHover
	if area == nil || a.modalOpen() || a.input != nil || !slices.ContainsFunc(a.unreadHits, func(hit unreadHit) bool { return hit.area == *area }) {
		return
	}
	style := tui.ScreenChip(a.look.Theme, tui.ChipKindSecondary, tui.ChipStateHot, a.look.Depth)
	for y := area.Y; y < area.Bottom(); y++ {
		for x := area.X; x < area.Right(); x++ {
			if cell := buffer.At(x, y); cell != nil {
				cell.SetStyle(style)
			}
		}
	}
}

// unreadCountMouse opens the overlay for a pressed painted count.
func (a *boardApp) unreadCountMouse(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	for _, hit := range a.unreadHits {
		if hit.area.Contains(at) {
			a.openUnread(a.unreadScopeOf(hit.target))
			return true
		}
	}
	return false
}

func (a *boardApp) unreadScopeOf(target *OpsTarget) unreadScope {
	snapshot := a.snapshot()
	switch {
	case target == nil:
	case target.Kind == TargetMember:
		return unreadScope{kind: unreadMember, members: []string{target.Identity}}
	case target.Kind == TargetSquad && snapshot != nil:
		for _, squad := range snapshot.Roster.Squads {
			if squad.RoomID == target.Room {
				return unreadScope{kind: unreadGroup, members: slices.Clone(squad.Members)}
			}
		}
	case target.Kind == TargetPool && snapshot != nil:
		var members []string
		for _, member := range snapshot.Roster.pool() {
			members = append(members, member.ID)
		}
		return unreadScope{kind: unreadGroup, members: members}
	}
	return unreadScope{kind: unreadAll}
}

// workspaceUnread is u: the selected agent, squad or pool, else everyone.
func (a *boardApp) workspaceUnread() {
	var selected *OpsTarget
	if a.selectionVisible() {
		selected = a.workspace.Selected
	}
	a.openUnread(a.unreadScopeOf(selected))
}

// openUnread opens the scope, including its explicit empty state.
func (a *boardApp) openUnread(scope unreadScope) {
	members := a.unreadScopeMembers(scope)
	a.unreadSession++
	overlay := newUnreadOverlay(a.unreadSession, members)
	if a.view == nil || a.view.meID == nil {
		a.say("Nothing unread here.")
		return
	}
	actor := *a.view.meID
	overlay.actor = &actor
	overlay.syncMarked(actor, &a.unread.local, a.leads.unreadFor(actor))
	if a.unreadPlace != nil {
		overlay.restore(a.unreadPlace)
		a.unreadPlace = nil
	}
	a.unreadOverlay = overlay
}

// closeUnread is Esc or an outside press; it remembers where it was.
func (a *boardApp) closeUnread() {
	if a.unreadOverlay != nil {
		a.unreadPlace = a.unreadOverlay.place()
	}
	a.unreadOverlay = nil
	a.unread.displayed = nil
}

// openMemberConversation selects member and shows their conversation.
func (a *boardApp) openMemberConversation(member string) {
	target := OpsTarget{Kind: TargetMember, Identity: member}
	if snapshot := a.snapshot(); snapshot != nil {
		for _, squad := range snapshot.Roster.Squads {
			if slices.Contains(squad.Members, member) {
				target.Room, target.HasRoom = squad.RoomID, true
				break
			}
		}
	}
	a.showConversation(target)
}

// Keep the exact occurrence when a member belongs to multiple squads.
func (a *boardApp) showConversation(target OpsTarget) {
	a.selectTab(TabAgents)
	a.selectRightTab(RightTalk)
	var room *string
	if target.HasRoom {
		room = &target.Room
		if a.workspace.Expanded == nil {
			a.workspace.Expanded = map[string]bool{}
		}
		a.workspace.Expanded[target.Room] = true
	} else {
		a.workspace.PoolExpanded = true
	}
	if order, ok := a.workspace.Placements.group(room); ok {
		// Malformed placement cycles are roots in the tree. Bound the walk here too.
		parent := order.parent(target.Identity)
		for remaining := len(order); parent != nil && remaining > 0; remaining-- {
			delete(a.workspace.FoldedMembers, memberTarget(room, *parent))
			parent = order.parent(*parent)
		}
	}
	a.workspace.Selected = &target
	a.follow = true
	a.focus = 1
	a.unread.displayed = nil
}

// unreadOverlayDrawn feeds the writer the detail bodies a drawn frame
// showed at their exact revisions.
func (a *boardApp) unreadOverlayDrawn() {
	a.unreadOverlaySync()
	o := a.unreadOverlay
	if o == nil {
		return
	}
	o.retryScrolledBack()
	if a.view == nil || a.view.meID == nil {
		return
	}
	actor := *a.view.meID
	var next []answerBody
	for _, body := range o.painted {
		answer, ok := o.items[markKey{body.member, body.request}]
		if body.actor == actor && ok && !answer.acknowledged && body.revision != nil && answer.revision == *body.revision && answer.kind == body.kind {
			next = append(next, body)
		}
	}
	for _, seen := range next {
		if !slices.ContainsFunc(a.unread.displayed, seen.equal) {
			a.unread.writer.body(seen)
		}
	}
	a.unread.displayed = next
}

// unreadOverlaySync joins new unread answers below what the overlay shows.
func (a *boardApp) unreadOverlaySync() {
	if a.view == nil || a.view.meID == nil || a.unreadOverlay == nil {
		return
	}
	actor := *a.view.meID
	a.unreadOverlay.syncMarked(actor, &a.unread.local, a.leads.unreadFor(actor))
}

// unreadOverlayJob is the overlay's own read: an older answers page, else
// the next member's answers, one at a time on the read lane.
func (a *boardApp) unreadOverlayJob() (LaneJob, bool) {
	o := a.unreadOverlay
	if o == nil || o.reading || a.loading || a.view == nil || a.view.meID == nil || o.actor == nil || *o.actor != *a.view.meID {
		return LaneJob{}, false
	}
	actor, session := *a.view.meID, o.session
	if read := o.nextPage(actor); read != nil {
		o.reading = true
		held := *read
		return LaneJob{work: func(core *Core) func(a *boardApp) {
			page, failure := held.read(core)
			return func(a *boardApp) { a.unreadPageArrived(session, held, page, failure) }
		}}, true
	}
	member, ok := o.nextRead()
	if !ok {
		return LaneJob{}, false
	}
	read := answerRead{key: conversationKey{viewer: &actor, agent: member}}
	if selected := o.selectedAnswer(); o.detailVisible() && selected != nil && selected.member == member && o.text(actor, *selected).kind == unreadTextMissing {
		if observation, ok := o.pages[member]; ok && observation.kind == observationObserved && observation.page.timeline != nil && observation.page.cursor() != nil {
			read.held, read.before = observation.page, observation.page.cursor()
		}
	}
	o.reading = true
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		observation := read.read(func(operation string, input *Object) any {
			value, err := core.API(operation, input)
			if err != nil {
				return nil
			}
			return value
		})
		return func(a *boardApp) {
			if o := a.unreadOverlay; o != nil && o.session == session {
				o.reading = false
				o.arrivedRead(member, observation)
			}
		}
	}}, true
}

func (a *boardApp) unreadPageArrived(session uint64, read unreadPageRead, page *unreadPage, failure string) {
	o := a.unreadOverlay
	if o == nil || o.session != session {
		return
	}
	o.reading = false
	if a.view == nil || a.view.meID == nil || *a.view.meID != read.actor {
		return
	}
	if next := o.nextPage(read.actor); next == nil || !next.equal(read) {
		return
	}
	if failure != "" {
		o.pageFailed = true
		a.say("Older unread answers unavailable: " + failure + " · reopen Unread to retry")
		return
	}
	o.before = read.before
	o.merge(page, true, nil)
}

// localUnreadChanged repaints what local marks change.
func (a *boardApp) localUnreadChanged() {
	a.unreadOverlaySync()
	if a.unreadOverlay != nil {
		a.unreadOverlay.invalidate()
	}
}

// explicitAnswersRead marks answers read: local marks go once Core
// acknowledges the read.
func (a *boardApp) explicitAnswersRead(actor string, answers []unreadAnswer) {
	for _, answer := range answers {
		if a.unread.local.contains(actor, answer) {
			a.unread.local.readAfterAck(actor, answer)
		}
	}
	for _, answer := range answers {
		answer.acknowledged = false
		a.unread.writer.seen(actor, answer)
	}
	a.localUnreadChanged()
}

// unreadOverlayEvent is one event while the overlay is open.
func (a *boardApp) unreadOverlayEvent(event tui.Event) {
	o := a.unreadOverlay
	if a.view == nil || a.view.meID == nil || o.actor == nil || *o.actor != *a.view.meID {
		return
	}
	actor := *o.actor
	if o.confirmation != nil {
		buttons := unreadConfirmButtons(len(o.confirmHits.Buttons) > 0 && !slices.Contains(o.confirmHits.Buttons, nil))
		var input tui.DialogInput
		switch event.Kind {
		case tui.EventKey:
			input = o.confirmState.Key(tui.DialogConfirm, event.Key, nil, buttons)
		case tui.EventMouse:
			input = o.confirmState.Mouse(event.Mouse, o.confirmHits, buttons)
		default:
			return
		}
		switch {
		case input.Kind == tui.DialogInputCancel, input.Kind == tui.DialogInputChoose && input.Index == 1:
			o.confirmation, o.confirmHits, o.painted = nil, tui.DialogHits{}, nil
		case input.Kind == tui.DialogInputChoose:
			confirmation := o.confirmation
			o.confirmation, o.confirmHits, o.painted = nil, tui.DialogHits{}, nil
			a.explicitAnswersRead(confirmation.actor, confirmation.answers)
			if confirmation.before != nil {
				members := map[string]bool{}
				for _, member := range confirmation.members {
					members[member] = true
				}
				a.unread.writer.walk(answerWalk{actor: confirmation.actor, kind: goalMembers, members: members, before: confirmation.before}, true)
			}
		case input.Kind == tui.DialogInputMoved:
			o.painted = nil
		}
		return
	}
	if event.Kind == tui.EventKey && event.Key.Kind != tui.KeyRelease && event.Key.Modifiers&(tui.KeyModControl|tui.KeyModAlt) == 0 {
		code := event.Key.Code
		switch {
		case code.Kind == tui.KeyEsc || code == tui.CharKey('q'):
			a.closeUnread()
			return
		case code.Kind == tui.KeyLeft:
			if o.narrow && o.detailOpen {
				o.detailOpen, o.painted = false, nil
			}
			o.detailFocus = false
			return
		case code.Kind == tui.KeyRight && !o.narrow:
			o.detailFocus = true
			return
		case code.Kind == tui.KeyEnter:
			if o.narrow && !o.detailOpen {
				o.detailOpen, o.detailFocus = true, true
				o.selectionChanged()
				return
			}
			if answer := o.selectedAnswer(); answer != nil {
				a.unreadOverlay = nil
				a.unread.displayed = nil
				a.openMemberConversation(answer.member)
			}
			return
		case code == tui.CharKey('r'):
			if o.pageFailed {
				o.pageFailed = false
				return
			}
			answer := o.selectedAnswer()
			if answer == nil {
				return
			}
			if _, failed := o.failed[answer.member]; failed {
				delete(o.failed, answer.member)
				delete(o.asked, answer.member)
				delete(o.pages, answer.member)
				return
			}
			if answer.acknowledged && !a.unread.local.contains(actor, *answer) {
				if err := a.unread.local.mark(actor, *answer); err != nil {
					a.say(err.Error())
					return
				}
				a.localUnreadChanged()
				return
			}
			a.explicitAnswersRead(actor, []unreadAnswer{*answer})
			return
		case code == tui.CharKey('a'):
			var answers []unreadAnswer
			for _, key := range o.sortedKeys() {
				if answer := o.items[key]; !answer.acknowledged || a.unread.local.contains(actor, answer) {
					answers = append(answers, answer)
				}
			}
			o.confirmation = &unreadConfirmation{actor: actor, members: slices.Sorted(slices.Values(slices.Clone(o.members))), answers: answers, before: o.nextBefore}
			o.confirmState = tui.NewDialogState(nil, unreadConfirmButtons(true))
			o.confirmHits, o.painted = tui.DialogHits{}, nil
			return
		}
	}
	if event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) {
		at := tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}
		if o.listFrame != nil && o.listFrame.Viewport.Contains(at) {
			o.detailFocus = false
		} else if o.detailVisible() && o.scroll.Viewport().Contains(at) {
			o.detailFocus = true
		}
	}
	detailInput := o.detailVisible() && (o.narrow && o.detailOpen || o.detailFocus ||
		event.Kind == tui.EventMouse && o.scroll.Viewport().Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}))
	if detailInput && o.scroll.Input(event) {
		return
	}
	if o.listFrame != nil {
		if changed := o.list.Input(event, *o.listFrame); changed != nil && changed.Kind == tui.ListChanged {
			o.selectionChanged()
		}
	}
}

// composerUnreadHit is the composer's painted unread chip and whose it is.
type composerUnreadHit struct {
	area tui.Rect
	key  draftKey
}

// composerUnreadMouse opens the composer recipient's unread on a press.
func (a *boardApp) composerUnreadMouse(event tui.MouseEvent) bool {
	hit := a.composerUnreadHit
	if !left(event, tui.MouseDown) || hit == nil || !hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		return false
	}
	if projection := a.composerProjection(); projection == nil || projection.key == nil || *projection.key != hit.key {
		a.say("The painted unread count changed; repaint before marking read.")
		return true
	}
	a.openUnread(unreadScope{kind: unreadMember, members: []string{hit.key.recipient}})
	return true
}
