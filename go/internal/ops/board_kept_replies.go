package ops

import (
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Kept lists sent messages and answers above a one-to-one conversation.
// Ctrl+K acts on the selected message or marks a draft for its future answer.
// K opens the recent-answer picker.

const keptListLimit = 64

type keptSource int

const (
	keptFromRequest keptSource = iota
	keptFromPassthrough
	keptFromTerminal
	keptFromSent
)

func parseKeptSource(raw any) keptSource {
	switch raw {
	case "sent":
		return keptFromSent
	case "passthrough":
		return keptFromPassthrough
	case "terminal":
		return keptFromTerminal
	}
	return keptFromRequest
}

type keptSummary struct {
	key, member string
	source      keptSource
	atMS        uint64
	excerpt     string
}

type keptDetail struct {
	key, member string
	source      keptSource
	atMS        uint64
	text        string
	truncated   bool
}

type keptRowAction int

const (
	keptJump keptRowAction = iota
	keptToggle
	keptUnpin
)

type keptRowHit struct {
	area, toggle tui.Rect
	unpin        *tui.Rect
	member, key  string
}

// keepHit ties each visible message to its last painted button.
type keepHit struct {
	unkeep bool
	rows   tui.Rect
	button *tui.Rect
	key    string
}

type keptJumpState struct {
	identity sessionKey
	item     keptSummary
	cursor   *recentCursor
	pages    uint8
}

type unpinPress struct {
	member, key string
	start       tui.Position
	dragged     bool
}

type keepPickerRow struct {
	key, time, excerpt string
	kept               bool
}

type keepPicker struct {
	member, agent string
	rows          []keepPickerRow
	selected      int
}

func (p *keepPicker) step(delta int) {
	for at := p.selected + delta; at >= 0 && at < len(p.rows); at += delta {
		if !p.rows[at].kept {
			p.selected = at
			return
		}
	}
}

// keptState is the selected agent's kept replies and the kept-reply marks
// a send history reports.
type keptState struct {
	member                *string
	items                 []keptSummary
	supported, addSupport *bool
	focused, unpinFocused bool
	selectedKey           *string
	expandedKey           *string
	reader                *keptDetail
	jump                  *keptJumpState
	collapsed             bool
	collapsedHit          *tui.Rect
	pressedUnpin          *unpinPress
	hits                  []keptRowHit
	hover                 *string
	keepHits              []keepHit
	picker                *keepPicker
	pendingKeepRequests   map[string]bool
	notifiedUnkept        map[string]bool
}

func (s *keptState) invalidateHits() { s.hits, s.collapsedHit = nil, nil }

func (s *keptState) clearForSwitch(member *string) {
	if sameOptional(s.member, member) {
		return
	}
	s.member, s.items = member, nil
	s.focused, s.unpinFocused = false, false
	s.selectedKey, s.expandedKey, s.reader, s.jump = nil, nil, nil, nil
	s.collapsed, s.pressedUnpin, s.hover, s.picker, s.keepHits = false, nil, nil, nil, nil
	s.invalidateHits()
}

func (s *keptState) owns(member string) bool { return s.member != nil && *s.member == member }

func (s *keptState) addConfirmed(item keptSummary) bool {
	if !s.owns(item.member) {
		return false
	}
	s.items = slices.DeleteFunc(s.items, func(kept keptSummary) bool { return kept.key == item.key })
	at := slices.IndexFunc(s.items, func(kept keptSummary) bool { return kept.atMS < item.atMS })
	if at < 0 {
		at = len(s.items)
	}
	s.items = slices.Insert(s.items, at, item)
	s.hover = nil
	s.reconcileSelection()
	return true
}

func (s *keptState) holds(key string) bool {
	return slices.ContainsFunc(s.items, func(item keptSummary) bool { return item.key == key })
}

func (s *keptState) publish(member string, items []keptSummary) {
	if !s.owns(member) {
		return
	}
	s.items = items
	if s.jump != nil && !s.holds(s.jump.item.key) {
		s.jump = nil
	}
	if s.expandedKey != nil && !s.holds(*s.expandedKey) {
		s.expandedKey, s.reader = nil, nil
	}
	s.reconcileSelection()
}

func (s *keptState) reconcileSelection() {
	if len(s.items) == 0 {
		s.focused, s.unpinFocused, s.collapsed = false, false, false
		s.jump, s.selectedKey, s.expandedKey, s.reader = nil, nil, nil, nil
		return
	}
	if s.selectedKey != nil && s.holds(*s.selectedKey) {
		return
	}
	s.unpinFocused, s.selectedKey = false, nil
	if s.focused {
		s.selectedKey = ptr(s.items[0].key)
	}
}

func (s *keptState) focus() bool {
	if len(s.items) == 0 {
		s.focused, s.unpinFocused, s.selectedKey = false, false, nil
		return false
	}
	s.focused, s.unpinFocused = true, false
	s.reconcileSelection()
	if s.selectedKey == nil {
		s.selectedKey = ptr(s.items[0].key)
	}
	return true
}

func (s *keptState) show() bool {
	if !s.focus() {
		return false
	}
	s.collapsed, s.collapsedHit = false, nil
	return true
}

func (s *keptState) unfocus() { s.focused, s.unpinFocused = false, false }

func (s *keptState) moveSelection(delta int) {
	if len(s.items) == 0 {
		s.selectedKey = nil
		return
	}
	current := 0
	if s.selectedKey != nil {
		current = max(slices.IndexFunc(s.items, func(item keptSummary) bool { return item.key == *s.selectedKey }), 0)
	}
	next := min(max(current+delta, 0), len(s.items)-1)
	s.selectedKey = ptr(s.items[next].key)
}

func (s *keptState) selectedItem() *keptSummary {
	if s.selectedKey == nil {
		return nil
	}
	if at := slices.IndexFunc(s.items, func(item keptSummary) bool { return item.key == *s.selectedKey }); at >= 0 {
		return &s.items[at]
	}
	return nil
}

func (s *keptState) removeConfirmed(member, key string) bool {
	if !s.owns(member) {
		return false
	}
	at := slices.IndexFunc(s.items, func(item keptSummary) bool { return item.key == key })
	if at < 0 {
		return false
	}
	var next *string
	if at+1 < len(s.items) {
		next = &s.items[at+1].key
	} else if at > 0 {
		next = &s.items[at-1].key
	}
	if next != nil {
		held := *next
		next = &held
	}
	s.items = slices.Delete(s.items, at, at+1)
	s.unpinFocused = false
	if s.selectedKey != nil && *s.selectedKey == key {
		s.selectedKey = next
	}
	if s.expandedKey != nil && *s.expandedKey == key {
		s.expandedKey = nil
	}
	if s.reader != nil && s.reader.key == key {
		s.reader = nil
	}
	s.reconcileSelection()
	return true
}

func (s *keptState) hitAt(member string, at tui.Position) (string, keptRowAction, bool) {
	for _, hit := range s.hits {
		if hit.member != member || !hit.area.Contains(at) {
			continue
		}
		switch {
		case hit.unpin != nil && hit.unpin.Contains(at):
			return hit.key, keptUnpin, true
		case hit.toggle.Contains(at):
			return hit.key, keptToggle, true
		}
		return hit.key, keptJump, true
	}
	return "", keptJump, false
}

func keptCapabilities(operations []any) (supported, add bool) {
	has := func(name string) bool { return slices.Contains(operations, any(name)) }
	supported = has("keptReplies.list") && has("keptReplies.show") && has("keptReplies.remove")
	return supported, supported && has("keptReplies.add")
}

func parseKeptItems(document any) []keptSummary {
	rows, _ := Arr(Path(document, "items"))
	var items []keptSummary
	for _, row := range rows {
		key, okKey := Str(Path(row, "key"))
		member, okMember := Str(Path(row, "memberId"))
		if !okKey || !okMember {
			continue
		}
		at, _ := U64(Path(row, "atMs"))
		excerpt, _ := Str(Path(row, "excerpt"))
		items = append(items, keptSummary{key: key, member: member, source: parseKeptSource(Path(row, "source")), atMS: at, excerpt: excerpt})
	}
	return items
}

func listKept(core *Core, member string) ([]keptSummary, string) {
	document, err := core.API("keptReplies.list", Obj("memberId", member, "limit", Num(keptListLimit)))
	if err != nil {
		return nil, err.Error()
	}
	return parseKeptItems(document), ""
}

func showKept(core *Core, key string) (*keptDetail, string) {
	document, err := core.API("keptReplies.show", Obj("key", key))
	if err != nil {
		return nil, err.Error()
	}
	held, ok := Str(Path(document, "key"))
	if !ok || held != key {
		return nil, "Core did not return the requested kept message."
	}
	text, ok := Str(Path(document, "text"))
	if !ok {
		return nil, "Kept reply response missing text."
	}
	member, _ := Str(Path(document, "memberId"))
	at, _ := U64(Path(document, "atMs"))
	truncated, _ := Path(document, "truncated").(bool)
	return &keptDetail{key: held, member: member, source: parseKeptSource(Path(document, "source")), atMS: at, text: text, truncated: truncated}, ""
}

func removeKept(core *Core, key string) string {
	document, err := core.API("keptReplies.remove", Obj("key", key))
	if err != nil {
		return err.Error()
	}
	if Path(document, "removed") != true || Path(document, "key") != key {
		return "Core did not confirm removing the kept reply."
	}
	return ""
}

func addKept(core *Core, key string) (*keptSummary, *SquadError) {
	document, err := core.API("keptReplies.add", Obj("key", key))
	if err != nil {
		return nil, err
	}
	items := parseKeptItems(Obj("items", []any{document}))
	if len(items) == 0 {
		return nil, newError("KEPT_REPLY_INVALID", "Core did not return the kept reply.")
	}
	return &items[len(items)-1], nil
}

func keepRefusal(err *SquadError, agent string) string {
	switch err.Code {
	case "KEPT_REPLY_NOT_FOUND":
		return "Can't keep it: that message has expired."
	case "KEPT_REPLY_NOT_YOURS":
		return "Can't keep it: that reply answered someone else's message."
	case "KEPT_REPLY_NO_ANSWER":
		return "Nothing to keep yet: " + agent + " hasn't answered that message."
	case "KEEP_REPLY_LIMIT":
		return "Kept replies is full (64). Unpin one to keep another."
	case "API_INPUT_INVALID":
		return "This Core can't keep earlier messages. Upgrade tmt."
	}
	return err.Message
}

func unpinExcerpt(raw string) string {
	clean := []rune(strings.Join(strings.Fields(raw), " "))
	if len(clean) > 24 {
		return strings.TrimRight(string(clean[:24]), " \t\n") + "…"
	}
	return string(clean)
}

// The board side.

func (a *boardApp) keepReplyCapable() bool { return a.kept.supported != nil && *a.kept.supported }

func (a *boardApp) keepMessageCapable() bool {
	return a.keepReplyCapable() && a.kept.addSupport != nil && *a.kept.addSupport
}

// keptReplyKeys are this agent's kept replies, sorted.
func (a *boardApp) keptReplyKeys(member string) []string {
	if !a.kept.owns(member) {
		return nil
	}
	var keys []string
	for _, item := range a.kept.items {
		keys = append(keys, item.key)
	}
	slices.Sort(keys)
	return keys
}

func (a *boardApp) conversationMemberID() (string, bool) {
	target := a.conversationTarget()
	if target == nil {
		return "", false
	}
	return Str(a.targetRow(*target).Get("id"))
}

func (a *boardApp) conversationAgentName() string {
	if target := a.conversationTarget(); target != nil {
		if name, ok := Str(a.targetRow(*target).Get("name")); ok {
			return name
		}
	}
	return "the agent"
}

// composerKeepReplyKey is the key bound to KeepReply, as the composer shows it.
func (a *boardApp) composerKeepReplyKey() string {
	for _, event := range sortedEvents(a.bindings()) {
		if action := a.bindings()[event]; uiIs(action, "KeepReply") {
			if rest, ok := strings.CutPrefix(event, "ctrl-"); ok && len([]rune(rest)) == 1 {
				return "^" + strings.ToUpper(rest)
			}
			return keyLabel(event)
		}
	}
	return ""
}

func (a *boardApp) ownsKeepReplyKey() bool {
	if a.modalOpen() || a.input == nil || a.input.compose != composeTalk {
		return false
	}
	if _, _, shell := shellPrefix(a.input.text.String()); shell {
		return false
	}
	projection := a.composerProjection()
	return projection != nil && projection.focused
}

func (r *renderedTranscript) keepTarget(line int) *keepableReply {
	if items := visibleKeepable(r.keepable, line, line+1); len(items) > 0 {
		return &items[0]
	}
	return nil
}

func (r *renderedTranscript) keepKeyAt(line int) string {
	if item := r.keepTarget(line); item != nil {
		if item.response != "" {
			return item.response
		}
		return item.key
	}
	return ""
}

func (a *boardApp) selectedKeepKey() string {
	sel := a.conversation.selection
	if sel == nil || sel.message == "" || !a.keepMessageCapable() || a.kept.focused || a.conversation.screenMode || !a.kept.owns(sel.key.agent) {
		return ""
	}
	r := a.activeRendered(sel.key)
	target := a.conversationTarget()
	if r == nil || target == nil || sel.target != *target {
		return ""
	}
	first, last := sel.lines()
	item := r.keepTarget(first)
	if item == nil || last >= item.end || r.keepKeyAt(first) != sel.message {
		return ""
	}
	return item.key
}

func (a *boardApp) keepLabel(key string) string {
	if a.kept.holds(key) {
		return "Unkeep message"
	}
	return "Keep message"
}

func (a *boardApp) toggleKeepReply() {
	if a.input == nil && a.focused() == PaneReplies {
		if key := a.selectedKeepKey(); key != "" {
			member := a.conversation.selection.key.agent
			if a.kept.holds(key) {
				a.keptRemove(member, key)
			} else {
				a.keptAdd(member, key)
			}
		} else {
			a.say("Select one of your sent messages or an agent reply in Talk.")
		}
		return
	}
	switch {
	case !a.ownsKeepReplyKey():
		a.say("Keep reply is only available while composing a one-to-one Talk message.")
	case !a.keepReplyCapable():
		a.say("Kept replies require a newer Core (keptReplies API unavailable).")
	default:
		a.input.keepReply = !a.input.keepReply
		a.rememberDraft()
	}
}

func (a *boardApp) keptShow(member, key string) {
	a.submit("Loading kept message…", func(core *Core) func(*boardApp) {
		detail, failure := showKept(core, key)
		return func(a *boardApp) { a.finishedKeptShow(member, detail, failure) }
	})
}

func (a *boardApp) keptRemove(member, key string) {
	a.submit("Removing kept message…", func(core *Core) func(*boardApp) {
		failure := removeKept(core, key)
		return func(a *boardApp) { a.finishedKeptRemove(member, key, failure) }
	})
}

func (a *boardApp) keptAdd(member, key string) {
	progress := "Keeping reply…"
	if strings.HasPrefix(key, "msg_") {
		progress = "Keeping message…"
	}
	a.submit(progress, func(core *Core) func(*boardApp) {
		item, err := addKept(core, key)
		return func(a *boardApp) { a.finishedKeptAdd(member, key, item, err) }
	})
}

func (a *boardApp) jumpToKept(item keptSummary) {
	if a.conversation.active == nil {
		return
	}
	a.kept.jump = &keptJumpState{identity: *a.conversation.active, item: item}
	a.advanceKeptJump()
}

func (a *boardApp) toggleKeptInline(member, key string) {
	a.kept.jump = nil
	if a.kept.expandedKey != nil && *a.kept.expandedKey == key {
		a.kept.expandedKey, a.kept.reader = nil, nil
		return
	}
	a.keptShow(member, key)
}

// keptHighlightMS is how long a jumped-to reply stays highlighted.
const keptHighlightMS = 1_500

// advanceKeptJump finds the jumped-to reply in the transcript, reading up
// to eight older pages, else shows the kept text.
func (a *boardApp) advanceKeptJump() {
	jump := a.kept.jump
	if jump == nil {
		return
	}
	identity := a.conversation.active
	if identity == nil || *identity != jump.identity || identity.agent != jump.item.member {
		a.kept.jump = nil
		return
	}
	session := a.conversation.sessions[*identity]
	if session == nil || session.stale {
		return
	}
	prefix := "req_"
	if jump.item.source == keptFromSent {
		prefix = "msg_req_"
	} else if jump.item.source == keptFromTerminal {
		prefix = "rsp_"
	}
	if strings.HasPrefix(jump.item.key, prefix) && session.rendered != nil {
		if _, ok := session.rendered.originals[jump.item.key]; ok {
			session.keptAnchor = &keptAnchor{key: jump.item.key, untilMS: nowMS() + keptHighlightMS}
			session.setFollow(false)
			a.kept.jump, a.kept.collapsed = nil, true
			a.kept.expandedKey, a.kept.reader = nil, nil
			a.kept.unfocus()
			a.kept.invalidateHits()
			return
		}
	}
	canRead := a.paneOutputEnabled() && canonicalIdentity(identity.agent)
	if session.olderDemand || !session.paneFresh && canRead {
		return
	}
	if canRead && session.paneFailure == answerOK && session.paneOutput.kind == observationObserved {
		if cursor := session.paneOutput.page.cursor(); cursor != nil && !cursorsEqual(jump.cursor, cursor) && jump.pages < 8 {
			jump.cursor = cursor
			jump.pages++
			session.olderDemand = true
			return
		}
	}
	a.kept.jump = nil
	key := jump.item.key
	a.kept.selectedKey = &key
	a.notice = &boardNotice{text: "Original not in loaded history. Showing kept message."}
	if a.kept.expandedKey == nil || *a.kept.expandedKey != key {
		a.keptShow(jump.item.member, key)
	}
}

// keptAnchor highlights a jumped-to reply until untilMS.
type keptAnchor struct {
	key     string
	untilMS uint64
}

func (s *convSession) keptHighlight(a *boardApp) *[2]int {
	if s.keptAnchor == nil || s.rendered == nil {
		return nil
	}
	span, ok := s.rendered.originals[s.keptAnchor.key]
	if !ok {
		return nil
	}
	a.alignTop(PaneReplies, span[0])
	if nowMS() >= s.keptAnchor.untilMS {
		return nil
	}
	return &span
}

// Only a jump from Kept replies highlights the message. Hover reveals its button.
func (s *convSession) keptLine(source int, line tui.Line, highlight *[2]int, width uint16, look Look) tui.Line {
	line = s.feedbackLine(source, line, nowMS())
	if highlight == nil || source < highlight[0] || source >= highlight[1] {
		return line
	}
	selection := look.role(clistyle.RoleSelection)
	style := tui.Style{AddModifier: tui.ModifierReversed}
	if selection.HasBg {
		style = tui.Style{Bg: selection.Bg, HasBg: true}
	}
	painted := tui.Line{Spans: slices.Clone(line.Spans), Style: line.Style}
	if pad := int(width) - painted.Width(); pad > 0 {
		painted.Spans = append(painted.Spans, tui.RawSpan(strings.Repeat(" ", pad)))
	}
	for index := range painted.Spans {
		painted.Spans[index].Style = painted.Spans[index].Style.Patch(style)
	}
	return painted
}

func (a *boardApp) hoveredKeepable(r *renderedTranscript) *keepableReply {
	if a.kept.hover == nil {
		return nil
	}
	if index, ok := r.keepIndex[*a.kept.hover]; ok && !r.keepable[index].kept {
		return &r.keepable[index]
	}
	return nil
}

// The action belongs to the reply's last line. Use empty space at the
// right edge, or the message gutter when the line is full.
func replyEndButton(buffer *tui.Buffer, rows tui.Rect, label string) *tui.Rect {
	y := rows.Bottom() - 1
	width := uint16(clistyle.DisplayWidth(label))
	if rows.Width > width+bodyIndent {
		x := rows.Right() - width
		for ; x < rows.Right(); x++ {
			cell := buffer.At(x, y)
			if cell.Symbol != " " || cell.Skip || cell.Bg != tui.ResetColor {
				break
			}
		}
		if x == rows.Right() {
			return ptr(tui.NewRect(rows.Right()-width, y, width, 1))
		}
	}
	if rows.Width >= bodyIndent && buffer.At(rows.X, y).Symbol == " " && buffer.At(rows.X+1, y).Symbol == " " {
		return ptr(tui.NewRect(rows.X, y, bodyIndent, 1))
	}
	return nil
}

func (a *boardApp) keepHitsFor(buffer *tui.Buffer, keepable []keepableReply, hovered *string, body tui.Rect, from, to int) []keepHit {
	if !a.keepMessageCapable() || a.kept.picker != nil || body.IsEmpty() || a.modalOpen() {
		return nil
	}
	look := a.look
	mark := clistyle.MarkKeepReply.Glyph(a.glyphs())
	var hits []keepHit
	for _, reply := range keepable {
		start, end := max(reply.start, from), min(reply.end, to)
		if start >= end {
			continue
		}
		rows := tui.NewRect(body.X, body.Y+uint16(start-from), body.Width, uint16(end-start))
		label := " " + mark + " Keep "
		var button *tui.Rect
		if reply.kept {
			// A kept message always has a one-cell removal target in the gutter.
			button = ptr(tui.NewRect(rows.X, rows.Bottom()-1, 1, 1))
			buffer.SetString(button.X, button.Y, mark, look.keycap(true))
		} else if reply.end <= to {
			button = replyEndButton(buffer, rows, label)
			if button != nil && button.Width == bodyIndent {
				label = mark + " "
			}
		}
		if hovered != nil && *hovered == reply.key {
			// A quiet guide in the spare margin keeps text and code colours intact.
			for row := rows.Y; row < rows.Bottom(); row++ {
				if cell := buffer.At(rows.X, row); cell != nil && cell.Symbol == " " {
					cell.SetStyle(look.role(clistyle.RoleTrack))
				}
			}
			if button != nil {
				buffer.SetString(button.X, button.Y, label, look.role(clistyle.RoleText).Patch(look.role(clistyle.RoleTrack)).WithModifier(tui.ModifierBold))
			}
		}
		hits = append(hits, keepHit{rows: rows, button: button, key: reply.key, unkeep: reply.kept})
	}
	return hits
}

// A list read started before a completed mutation cannot undo it.
func (a *boardApp) cancelStaleKeptRead() {
	if a.selected.requested != nil {
		a.selected.revision++
		a.selected.requested = nil
	}
}

func (a *boardApp) finishedKeptAdd(member, key string, item *keptSummary, err *SquadError) {
	a.kept.picker = nil
	agent := a.conversationAgentName()
	if err != nil {
		if strings.HasPrefix(key, "msg_") && err.Code == "KEPT_REPLY_NOT_YOURS" {
			a.notice = &boardNotice{text: "Only your own sent messages can be kept.", failed: true}
			return
		}
		if err.Code == "API_INPUT_INVALID" && !strings.HasPrefix(key, "msg_") {
			a.kept.addSupport, a.kept.hover = ptr(false), nil
		}
		a.notice = &boardNotice{text: keepRefusal(err, agent), failed: true}
		return
	}
	if item == nil || item.member != member || !a.kept.addConfirmed(*item) {
		return
	}
	a.cancelStaleKeptRead()
	zone := a.localZone
	if zone == nil {
		zone = time.UTC
	}
	if item.source == keptFromSent {
		a.say("✓ Kept your message.")
		return
	}
	clock := timeIn(item.atMS, nowMS(), zone)
	a.notice = &boardNotice{text: "✓ Kept " + agent + "'s " + clock + " reply. It stays in Kept until you unpin it."}
}

func (a *boardApp) finishedKeptShow(member string, detail *keptDetail, failure string) {
	if current, ok := a.conversationMemberID(); !ok || current != member || a.kept.collapsed {
		return
	}
	if failure != "" {
		a.notice = &boardNotice{text: failure, failed: true}
		return
	}
	if detail == nil || detail.member != member || a.kept.selectedKey == nil || *a.kept.selectedKey != detail.key {
		return
	}
	key := detail.key
	a.kept.expandedKey, a.kept.reader = &key, detail
}

func (a *boardApp) finishedKeptRemove(member, key, failure string) {
	if failure != "" {
		a.notice = &boardNotice{text: failure, failed: true}
		return
	}
	excerpt := ""
	found := false
	for _, item := range a.kept.items {
		if item.key == key {
			excerpt, found = item.excerpt, true
		}
	}
	if a.kept.removeConfirmed(member, key) {
		a.cancelStaleKeptRead()
		text := "Unpinned message."
		if found {
			text = "Unpinned \"" + unpinExcerpt(excerpt) + "\"."
		}
		a.notice = &boardNotice{text: text}
	}
}

// keptRepliesKey is a key for the kept list while the reader has focus.
func (a *boardApp) keptRepliesKey(key tui.KeyEvent) bool {
	if a.modalOpen() || a.input != nil || a.menu != nil || a.searching {
		return false
	}
	if pane, ok := a.focusedPane(); !ok || pane != PaneReplies {
		return false
	}
	member, ok := a.conversationMemberID()
	if !ok || !a.kept.owns(member) || len(a.kept.items) == 0 {
		return false
	}
	plain := key.Modifiers == 0
	code := key.Code
	if !a.kept.focused {
		show := code.Kind == tui.KeyUp && a.scrollOffset(PaneReplies) == 0 || code.Kind == tui.KeyEnter && a.kept.collapsedHit != nil
		if show && plain && a.kept.show() {
			a.conversation.selection = nil
			return true
		}
		return false
	}
	switch {
	case code.Kind == tui.KeyUp && plain, code.Kind == tui.KeyDown && plain:
		delta := 1
		if code.Kind == tui.KeyUp {
			delta = -1
		}
		a.kept.moveSelection(delta)
		a.kept.jump, a.kept.unpinFocused = nil, false
	case code.Kind == tui.KeyRight && plain:
		if a.kept.selectedItem() != nil {
			a.kept.unpinFocused = true
		}
	case code.Kind == tui.KeyLeft && plain:
		a.kept.unpinFocused = false
	case code.Kind == tui.KeyEsc && plain:
		a.kept.unfocus()
		a.kept.jump = nil
	case (code.Kind == tui.KeyEnter || code == tui.CharKey('x')) && plain:
		item := a.kept.selectedItem()
		if item == nil {
			return false
		}
		if code == tui.CharKey('x') || a.kept.unpinFocused {
			a.keptRemove(member, item.key)
			return true
		}
		a.jumpToKept(*item)
	case code == tui.CharKey(' ') && plain && !a.kept.unpinFocused:
		item := a.kept.selectedItem()
		if item == nil {
			return false
		}
		a.toggleKeptInline(member, item.key)
	case code.Kind == tui.KeyChar && (plain || key.Modifiers == tui.KeyModShift):
	default:
		return false
	}
	return true
}

// keptRepliesMouse is a press on the kept list: a row jumps, its marker
// toggles, its unpin button unpins on release.
func (a *boardApp) keptRepliesMouse(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	inPane := a.conversation.pane != nil && a.conversation.pane.Contains(at)
	switch {
	case left(event, tui.MouseDown):
		a.kept.pressedUnpin = nil
		member, ok := a.conversationMemberID()
		if !ok || !inPane {
			return false
		}
		if a.kept.owns(member) && a.kept.collapsedHit != nil && a.kept.collapsedHit.Contains(at) && a.kept.show() {
			a.focus = 1
			return true
		}
		key, action, hit := a.kept.hitAt(member, at)
		if !hit {
			return false
		}
		a.focus = 1
		a.kept.focused, a.kept.selectedKey, a.kept.unpinFocused = true, &key, action == keptUnpin
		switch action {
		case keptUnpin:
			a.kept.pressedUnpin = &unpinPress{member: member, key: key, start: at}
		case keptToggle:
			a.toggleKeptInline(member, key)
		default:
			if item := a.kept.selectedItem(); item != nil {
				a.jumpToKept(*item)
			}
		}
		return true
	case event.Kind == tui.MouseDrag && event.Button == tui.MouseLeft || event.Kind == tui.MouseMoved:
		if press := a.kept.pressedUnpin; press != nil {
			press.dragged = press.dragged || at != press.start || event.Kind == tui.MouseDrag
		}
		return false
	case left(event, tui.MouseUp):
		press := a.kept.pressedUnpin
		a.kept.pressedUnpin = nil
		if press == nil || press.dragged || at != press.start {
			return false
		}
		member, ok := a.conversationMemberID()
		if !ok || member != press.member || !inPane {
			return false
		}
		if key, action, hit := a.kept.hitAt(member, at); hit && action == keptUnpin && key == press.key {
			a.keptRemove(member, key)
			return true
		}
	}
	return false
}

// Only the last painted button can mutate a pin. A refresh may already
// have changed its state before the next paint.
func (a *boardApp) keepClick(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) || !a.keepMessageCapable() || a.modalOpen() || a.kept.picker != nil || a.loading {
		return false
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	member, ok := a.conversationMemberID()
	if !ok {
		return false
	}
	if sel := a.conversation.selection; sel != nil && sel.control != nil && sel.control.bounds.Contains(at) {
		return false
	}
	for _, hit := range a.kept.keepHits {
		if hit.button != nil && hit.button.Contains(at) {
			if !hit.unkeep && (a.kept.hover == nil || *a.kept.hover != hit.key) {
				// The final-line button has geometry even while hidden.
				return false
			}
			if !a.kept.owns(member) || hit.unkeep != a.kept.holds(hit.key) {
				return true
			}
			if hit.unkeep {
				a.keptRemove(member, hit.key)
			} else {
				a.keptAdd(member, hit.key)
			}
			a.kept.hover = nil
			return true
		}
	}
	return false
}

// openKeepPicker is K: one of the conversation's recent replies to keep.
func (a *boardApp) openKeepPicker() {
	if !a.keepMessageCapable() {
		return
	}
	member, ok := a.conversationMemberID()
	if !ok {
		a.say("Open a one-to-one conversation to keep one of its replies.")
		return
	}
	zone := a.localZone
	if zone == nil {
		zone = time.UTC
	}
	var rows []keepPickerRow
	if a.conversation.active != nil {
		if session := a.conversation.sessions[*a.conversation.active]; session != nil && session.rendered != nil {
			keepable := session.rendered.keepable
			for index := len(keepable) - 1; index >= 0 && len(rows) < 8; index-- {
				reply := keepable[index]
				if reply.sent {
					continue
				}
				clock := ""
				if reply.atMS != nil {
					clock = timeIn(*reply.atMS, nowMS(), zone)
				}
				rows = append(rows, keepPickerRow{key: reply.key, time: clock, excerpt: reply.excerpt, kept: reply.kept})
			}
		}
	}
	selected := slices.IndexFunc(rows, func(row keepPickerRow) bool { return !row.kept })
	if selected < 0 {
		if len(rows) == 0 {
			a.say("No reply here to keep yet.")
		} else {
			a.say("The recent replies here are already kept.")
		}
		return
	}
	a.kept.picker = &keepPicker{member: member, agent: a.conversationAgentName(), rows: rows, selected: selected}
}

func (a *boardApp) keepPickerKey(key tui.KeyEvent) bool {
	picker := a.kept.picker
	if picker == nil {
		return false
	}
	plain := key.Modifiers == 0
	switch {
	case key.Code.Kind == tui.KeyUp && plain:
		picker.step(-1)
	case key.Code.Kind == tui.KeyDown && plain:
		picker.step(1)
	case key.Code.Kind == tui.KeyEsc:
		a.kept.picker = nil
	case key.Code.Kind == tui.KeyEnter && plain:
		a.keptAdd(picker.member, picker.rows[picker.selected].key)
	}
	return true
}

func paintKeepPicker(buffer *tui.Buffer, picker *keepPicker, body tui.Rect, look Look, glyphs clistyle.Glyphs) {
	if body.Width < 24 || body.Height < 5 {
		return
	}
	area := tui.NewRect(body.X, body.Y, body.Width, min(uint16(len(picker.rows)+4), body.Height))
	inner := int(area.Width) - 4
	border := look.role(clistyle.RoleAccent)
	title := " Keep a message · " + singleLine(picker.agent) + " "
	if clistyle.DisplayWidth(title) > inner {
		title = fit(title, inner)
	}
	lines := []tui.Line{tui.LineFromSpans(tui.StyledSpan("┌", border), tui.StyledSpan(title, border),
		tui.StyledSpan(strings.Repeat("─", int(area.Width)-2-clistyle.DisplayWidth(title)), border), tui.StyledSpan("┐", border))}
	boxed := func(content []tui.Span, style tui.Style) tui.Line {
		used := 0
		for _, span := range content {
			used += span.Width()
		}
		spans := append([]tui.Span{tui.StyledSpan("│ ", border)}, content...)
		spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(inner-used, 0)), style), tui.StyledSpan(" │", border))
		return tui.LineFromSpans(spans...)
	}
	keptMark := clistyle.MarkKeepReply.Glyph(glyphs) + " "
	for index, row := range picker.rows {
		selected := index == picker.selected
		style := look.role(clistyle.RoleText)
		mark := "  "
		switch {
		case row.kept:
			style, mark = look.role(clistyle.RoleMuted), keptMark
		case selected:
			style, mark = look.role(clistyle.RoleSelection), "› "
		}
		suffix := ""
		if row.kept {
			suffix = "  (kept)"
		}
		head := mark + row.time + "  " + picker.agent + "  "
		room := max(inner-(clistyle.DisplayWidth(head)+clistyle.DisplayWidth(suffix)), 0)
		text := head + fit(row.excerpt, room) + suffix
		lines = append(lines, boxed([]tui.Span{tui.StyledSpan(fit(text, inner), style)}, style))
	}
	if len(picker.rows)+4 <= int(area.Height) {
		lines = append(lines, boxed(nil, look.role(clistyle.RoleText)))
	}
	lines = append(lines,
		boxed([]tui.Span{tui.StyledSpan("↑↓ choose  ⏎ keep  Esc close", look.role(clistyle.RoleDim))}, look.role(clistyle.RoleText)),
		tui.LineFromSpans(tui.StyledSpan("└", border), tui.StyledSpan(strings.Repeat("─", int(area.Width)-2), border), tui.StyledSpan("┘", border)))
	shown := int(area.Height)
	if len(lines) > shown {
		kept := []tui.Line{lines[0]}
		rows := max(shown-2, 0)
		first := max(picker.selected+1-max(rows-1, 0), 1)
		for index := first; index < len(lines) && len(kept) < rows+1; index++ {
			kept = append(kept, lines[index])
		}
		lines = append(kept, lines[len(lines)-1])
	}
	for row := 0; row < shown && row < len(lines); row++ {
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(row), area.Width, 1), lines[row])
	}
}

func paintKeptRule(buffer *tui.Buffer, area tui.Rect, title, note string, look Look) {
	titleWidth, width := clistyle.DisplayWidth(title), int(area.Width)
	spans := []tui.Span{tui.StyledSpan(title, look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold))}
	switch {
	case titleWidth+clistyle.DisplayWidth(note)+4 <= width:
		fill := width - titleWidth - clistyle.DisplayWidth(note) - 2
		spans = append(spans, tui.StyledSpan(" "+strings.Repeat("─", fill)+" ", look.role(clistyle.RoleDim)), tui.StyledSpan(note, look.role(clistyle.RoleMuted)))
	case titleWidth+2 <= width:
		spans = append(spans, tui.StyledSpan(" "+strings.Repeat("─", width-titleWidth-1), look.role(clistyle.RoleDim)))
	}
	tui.PaintLeft(buffer, area, tui.LineFromSpans(spans...))
}

// keptExpandedLines is the expanded kept reply: its header and body under
// a five-cell indent, fences as their strips.
func (a *boardApp) keptExpandedLines(detail *keptDetail, memberName string, width uint16, now uint64) ([]tui.Line, [][]paintedLink) {
	const indent = 5
	if detail.source == keptFromSent {
		memberName = "You"
	}
	look := a.look
	bodyWidth := max(int(width)-indent, 1)
	lines := []tui.Line{tui.StyledLine(fit("     "+sanitize(memberName)+" · "+a.clock.age(now, detail.atMS), int(width)), look.role(clistyle.RoleMuted))}
	links := [][]paintedLink{nil}
	body := detail.text
	if detail.truncated {
		body += "\n\n[Truncated by Core retention]"
	}
	mapped := renderConversation(body, bodyWidth, look, &a.references, nil)
	fence := 0
	for index, line := range mapped.lines {
		if fence < len(mapped.fences) && mapped.fences[fence].row == index {
			if spans, fenceLinks, ok := buildFenceStrip(mapped.fences[fence].fence, bodyWidth, indent, look, false); ok {
				lines = append(lines, tui.LineFromSpans(append([]tui.Span{tui.RawSpan(strings.Repeat(" ", indent))}, spans...)...))
				links = append(links, fenceLinks)
			}
			fence++
		}
		lines = append(lines, tui.LineFromSpans(append([]tui.Span{tui.RawSpan(strings.Repeat(" ", indent))}, line.Spans...)...))
		links = append(links, nil)
	}
	return lines, links
}

// paintKeptReplies paints the kept list above the conversation and
// returns the area left for it.
func (a *boardApp) paintKeptReplies(buffer *tui.Buffer, body tui.Rect, member string, interactive bool) tui.Rect {
	look := a.look
	if !a.kept.owns(member) || len(a.kept.items) == 0 || body.Height <= 4 {
		return body
	}
	if a.kept.collapsed {
		area := tui.NewRect(body.X, body.Y, body.Width, 1)
		paintKeptRule(buffer, area, "▸ Kept · "+itoa(len(a.kept.items)), "⏎ show", look)
		if interactive {
			a.kept.collapsedHit = &area
		}
		return tui.NewRect(body.X, body.Y+1, body.Width, body.Height-1)
	}
	maxKept := satSub16(body.Height, 3)
	visible := min(len(a.kept.items), 4, int(satSub16(maxKept, 2)))
	if visible == 0 {
		return body
	}
	now := nowMS()
	memberName := "agent"
	if target := a.conversationTarget(); target != nil {
		if name, ok := Str(a.targetRow(*target).Get("name")); ok {
			memberName = name
		}
	}
	var expandedLines []tui.Line
	var expandedLinks [][]paintedLink
	if a.kept.expandedKey != nil && a.kept.reader != nil && a.kept.reader.key == *a.kept.expandedKey {
		expandedLines, expandedLinks = a.keptExpandedLines(a.kept.reader, memberName, satSub16(body.Width, 1), now)
	}
	maxExtra := int(satSub16(maxKept, 2+uint16(visible)))
	if len(expandedLines) > maxExtra {
		expandedLines, expandedLinks = expandedLines[:maxExtra], expandedLinks[:maxExtra]
	}
	total := 2 + uint16(visible) + uint16(len(expandedLines))
	keptArea := tui.NewRect(body.X+1, body.Y, satSub16(body.Width, 1), total)
	if keptArea.IsEmpty() {
		return body
	}
	note := "⏎ jump · Space expand · x unpin"
	switch {
	case !a.kept.focused:
		note = "↑ select"
	case a.kept.unpinFocused:
		note = "x unpin · ⏎ unpin · ← back"
	case a.kept.expandedKey != nil && a.kept.selectedKey != nil && *a.kept.expandedKey == *a.kept.selectedKey:
		note = "⏎ jump · Space collapse · x unpin"
	}
	keepMark := clistyle.MarkKeepReply.Glyph(a.glyphs())
	paintKeptRule(buffer, tui.NewRect(keptArea.X, keptArea.Y, keptArea.Width, 1), keepMark+" Kept", note, look)
	unpinLabel := " " + keepMark + " unpin "
	unpinWidth := clistyle.DisplayWidth(unpinLabel)
	y := keptArea.Y + 1
	var paintedLinks [][]paintedLink
	first := 0
	if key := a.kept.selectedKey; key != nil {
		at := slices.IndexFunc(a.kept.items, func(item keptSummary) bool { return item.key == *key })
		first = max(0, at-visible+1)
	}
	for _, item := range a.kept.items[first : first+visible] {
		row := tui.NewRect(keptArea.X, y, keptArea.Width, 1)
		selected := a.kept.selectedKey != nil && *a.kept.selectedKey == item.key
		expanded := a.kept.expandedKey != nil && *a.kept.expandedKey == item.key
		marker := "▸ "
		if expanded {
			marker = "▾ "
		}
		showUnpin := int(row.Width) >= unpinWidth+12
		budget := int(row.Width)
		if showUnpin {
			budget = max(int(row.Width)-(unpinWidth+2), 0)
		}
		sender := sanitize(memberName)
		if item.source == keptFromSent {
			sender = "You"
		}
		text := fit(marker+strings.TrimSpace(fit(sender, max(3, budget/3)))+" · "+a.clock.age(now, item.atMS)+"  "+singleLine(item.excerpt), budget)
		style := look.role(clistyle.RoleText)
		switch {
		case selected && a.kept.focused && !a.kept.unpinFocused:
			style = look.role(clistyle.RoleSelection)
		case selected:
			style = look.role(clistyle.RoleAccent)
		}
		spans := []tui.Span{tui.StyledSpan(text, style)}
		var unpin *tui.Rect
		if showUnpin {
			spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(budget-clistyle.DisplayWidth(text), 0)+1), style))
			keycap := clistyle.RoleKeycap
			if selected && a.kept.focused && a.kept.unpinFocused {
				keycap = clistyle.RoleKeycapSelected
			}
			spans = append(spans, tui.StyledSpan(unpinLabel, look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack)).Patch(look.role(keycap))))
			if trailing := int(row.Width) - (budget + 1 + unpinWidth); trailing > 0 {
				spans = append(spans, tui.StyledSpan(strings.Repeat(" ", trailing), style))
			}
			rect := tui.NewRect(row.X+uint16(budget+1), row.Y, uint16(unpinWidth), 1)
			unpin = &rect
		}
		tui.PaintLeft(buffer, row, tui.LineFromSpans(spans...))
		paintedLinks = append(paintedLinks, nil)
		if interactive {
			hit := keptRowHit{area: row.Intersect(keptArea), toggle: tui.NewRect(row.X, row.Y, min(row.Width, 2), 1), member: member, key: item.key}
			if unpin != nil {
				clipped := unpin.Intersect(keptArea)
				hit.unpin = &clipped
			}
			a.kept.hits = append(a.kept.hits, hit)
		}
		y++
		if expanded && expandedLines != nil {
			for index, line := range expandedLines {
				tui.PaintLeft(buffer, tui.NewRect(keptArea.X, y, keptArea.Width, 1), line)
				paintedLinks = append(paintedLinks, expandedLinks[index])
				y++
			}
			expandedLines = nil
		}
	}
	if interactive && slices.ContainsFunc(paintedLinks, func(links []paintedLink) bool { return len(links) > 0 }) {
		a.paintLinkHits(buffer, tui.NewRect(keptArea.X, keptArea.Y+1, keptArea.Width, uint16(len(paintedLinks))), 0, len(paintedLinks), paintedLinks,
			linkPaint{role: clistyle.RoleText})
	}
	rule := tui.NewRect(keptArea.X, y, keptArea.Width, 1)
	spans := []tui.Span{tui.StyledSpan("Conversation", look.role(clistyle.RoleText).WithModifier(tui.ModifierBold))}
	if len("Conversation")+2 <= int(rule.Width) {
		spans = append(spans, tui.StyledSpan(" "+strings.Repeat("─", int(rule.Width)-len("Conversation")-1), look.role(clistyle.RoleDim)))
	}
	tui.PaintLeft(buffer, rule, tui.LineFromSpans(spans...))
	return tui.NewRect(body.X, body.Y+total, body.Width, body.Height-total)
}

// keepHover tracks the visible message under the pointer.
func (a *boardApp) keepHover(event tui.MouseEvent) {
	a.kept.hover = nil
	if !a.keepMessageCapable() {
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	for i := range a.kept.keepHits {
		hit := &a.kept.keepHits[i]
		if hit.rows.Contains(at) {
			a.kept.hover = &hit.key
			return
		}
	}
}

func sameBool(a, b *bool) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
