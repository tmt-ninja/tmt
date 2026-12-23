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
	key, time, excerpt, preview string
	kept                        bool
}

type keepPicker struct {
	member, agent                 string
	rows                          []keepPickerRow
	selected                      int
	area, choices, confirm, close tui.Rect
	offset                        int
	pressed                       string
	busy                          bool
}

func (p *keepPicker) step(delta int) {
	for at := p.selected + delta; at >= 0 && at < len(p.rows); at += delta {
		if !p.rows[at].kept {
			p.selected = at
			return
		}
	}
}

// Keep a single layout for the open detail. Scrolling and pointer moves
// only need a slice of the wrapped lines, even for a very long message.
type keptPreview struct {
	detail              *keptDetail
	width               uint16
	look                Look
	generation          uint64
	lines               []tui.Line
	links               [][]paintedLink
	offset, limit, page int
	area                tui.Rect
}

func (p *keptPreview) scroll(n int) {
	p.offset = max(0, min(p.limit, p.offset+n))
}

// keptState is the selected agent's kept replies and the kept-reply marks
// a send history reports.
type keptState struct {
	filter                *keptFilter
	full                  bool
	copies                []keptCopy
	findHit, readHit      tui.Rect
	member                *string
	items                 []keptSummary
	sortedKeys            []string // immutable between list changes, shared with prepared transcripts
	supported, addSupport *bool
	focused, unpinFocused bool
	selectedKey           *string
	expandedKey           *string
	reader                *keptDetail
	readerSummary         keptSummary
	preview               keptPreview
	jump                  *keptJumpState
	collapsed             bool
	collapsedHit, heading *tui.Rect
	badge                 *tui.Rect
	opening               *string
	pressedUnpin          *unpinPress
	hits                  []keptRowHit
	hover                 *string
	keepHits              []keepHit
	picker                *keepPicker
	writes                map[string]bool // Message and request IDs are globally unique.
	pendingKeepRequests   map[string]bool
	notifiedUnkept        map[string]bool
}

func (s *keptState) invalidateHits() {
	s.findHit, s.readHit = tui.Rect{}, tui.Rect{}
	s.hits, s.collapsedHit, s.heading, s.badge = nil, nil, nil, nil
	s.preview.area = tui.Rect{}
}

func (s *keptState) clearForSwitch(member *string) {
	if sameOptional(s.member, member) {
		return
	}
	s.filter, s.full, s.copies = nil, false, nil
	s.preview = keptPreview{}
	s.member, s.items, s.opening = member, nil, nil
	s.sortedKeys = nil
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
	s.sortedKeys = nil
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
	s.sortedKeys = nil
	if s.reader != nil && !s.holds(s.reader.key) {
		s.reader, s.preview = nil, keptPreview{}
	}
	if s.opening != nil && !s.holds(*s.opening) {
		s.opening = nil
	}
	if s.jump != nil && !s.holds(s.jump.item.key) {
		s.jump = nil
	}
	if s.expandedKey != nil && !s.holds(*s.expandedKey) {
		s.expandedKey, s.reader = nil, nil
	}
	s.reconcileSelection()
}

func (s *keptState) reconcileSelection() {
	defer s.refreshBrowser()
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
	if s.selectedKey == nil && len(s.visibleItems()) > 0 {
		s.selectedKey = ptr(s.visibleItems()[0].key)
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

func (s *keptState) unfocus() {
	s.focused, s.unpinFocused = false, false
	s.filter = nil
	s.full = false
}

func (s *keptState) moveSelection(delta int) {
	items := s.visibleItems()
	if len(items) == 0 {
		s.selectedKey = nil
		return
	}
	current := 0
	if s.selectedKey != nil {
		current = max(slices.IndexFunc(items, func(item keptSummary) bool { return item.key == *s.selectedKey }), 0)
	}
	next := min(max(current+delta, 0), len(items)-1)
	s.selectedKey = ptr(items[next].key)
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
	s.sortedKeys = nil
	if s.jump != nil && s.jump.item.key == key || s.opening != nil && *s.opening == key {
		s.cancelReading()
	}
	s.unpinFocused = false
	if s.selectedKey != nil && *s.selectedKey == key {
		s.selectedKey = next
	}
	if s.expandedKey != nil && *s.expandedKey == key {
		s.expandedKey = nil
	}
	if s.reader != nil && s.reader.key == key {
		s.reader, s.preview = nil, keptPreview{}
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
	if a.kept.sortedKeys == nil && len(a.kept.items) > 0 {
		keys := make([]string, len(a.kept.items))
		for i, item := range a.kept.items {
			keys[i] = item.key
		}
		slices.Sort(keys)
		a.kept.sortedKeys = keys
	}
	return a.kept.sortedKeys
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
			return
		}
		a.keepLatest()
		return
	}
	if a.input == nil || a.ownsKeepReplyKey() && a.input.text.IsEmpty() && !a.input.keepReply {
		a.keepLatest()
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
		if a.input.keepReply {
			a.say("✓ The answer to this message will be kept.")
		} else {
			a.say("The answer to this message will not be kept.")
		}
	}
}

// keepLatest keeps the newest answer on screen, or gives it back, without
// asking for a selection first. The answer lights up, so it is clear which.
func (a *boardApp) keepLatest() {
	member, ok := a.conversationMemberID()
	active := a.conversation.active
	switch {
	case !ok || a.tab != TabAgents || a.conversation.screenMode || active == nil || active.agent != member:
		a.say("Open an agent's chat to keep one of its answers.")
		return
	case a.kept.supported != nil && !a.keepMessageCapable():
		a.say("Kept replies require a newer Core (keptReplies API unavailable).")
		return
	case a.kept.supported == nil:
		a.say("Still reading this chat · try again in a moment.")
		return
	}
	session := a.conversation.sessions[*active]
	if session == nil || session.rendered == nil {
		return
	}
	bottom := len(session.rendered.mapped.lines)
	if area := a.conversation.responseArea; area != nil {
		bottom = min(bottom, a.scrollOffset(PaneReplies)+int(area.Height))
	}
	var hit *keepableReply
	for index := range session.rendered.keepable {
		if reply := &session.rendered.keepable[index]; !reply.sent && (hit == nil || reply.start < bottom) {
			hit = reply
		}
	}
	if hit == nil {
		a.say("No answer from " + a.conversationAgentName() + " to you here yet, so there is nothing to keep.")
		return
	}
	session.keptAnchor = &keptAnchor{key: hit.key, untilMS: nowMS() + keptHighlightMS}
	session.setFollow(false)
	if a.kept.holds(hit.key) {
		a.keptRemove(member, hit.key)
	} else {
		a.keptAdd(member, hit.key)
	}
}

func (a *boardApp) keptShow(member, key string) {
	if a.kept.opening != nil && *a.kept.opening == key {
		return
	}
	a.kept.preview.offset = 0
	if d := a.kept.reader; d != nil && d.member == member && d.key == key {
		a.kept.opening = nil
		a.kept.expandedKey = ptr(key)
		return
	}
	for _, c := range a.kept.copies {
		if c.summary.member == member && c.summary.key == key {
			a.kept.opening = nil
			a.kept.expandedKey, a.kept.reader, a.kept.readerSummary = ptr(key), c.body, c.summary
			return
		}
	}
	var summary keptSummary
	if item := a.kept.selectedItem(); item != nil {
		summary = *item
	}
	a.kept.opening = &key
	a.submit("", func(core *Core) func(*boardApp) {
		detail, failure := showKept(core, key)
		return func(a *boardApp) {
			if a.kept.opening != &key {
				return
			}
			a.kept.opening = nil
			if item := a.kept.selectedItem(); item == nil || *item != summary || item.key != key {
				a.kept.cancelReading()
				return
			}
			a.finishedKeptShow(member, detail, failure)
		}
	})
}

// Hold a single write per message until Core responds. Key repeat and
// pointer double-clicks must not enqueue the same mutation twice.
func (s *keptState) beginWrite(key string) bool {
	if s.writes[key] {
		return false
	}
	if s.writes == nil {
		s.writes = make(map[string]bool)
	}
	s.writes[key] = true
	return true
}

func (a *boardApp) keptRemove(member, key string) {
	if !a.kept.beginWrite(key) {
		return
	}
	a.submit("Removing kept message…", func(core *Core) func(*boardApp) {
		failure := removeKept(core, key)
		return func(a *boardApp) { a.finishedKeptRemove(member, key, failure) }
	})
}

func (a *boardApp) keptAdd(member, key string) {
	if !a.kept.beginWrite(key) {
		return
	}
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
	if j := a.kept.jump; j != nil && j.item.key == item.key {
		return
	}
	a.kept.opening = nil
	a.kept.expandedKey = nil
	if s := a.conversation.sessions[*a.conversation.active]; s != nil {
		s.keptAnchor = nil
	}
	a.kept.jump = &keptJumpState{identity: *a.conversation.active, item: item}
	a.advanceKeptJump()
	// Fetch a readable copy alongside the older-page search, never ahead
	// of a local hit. Only the exact outstanding request may open it.
	if a.kept.jump != nil {
		a.keptShow(item.member, item.key)
	}
}

func (a *boardApp) toggleKeptInline(member, key string) {
	a.kept.jump = nil
	if a.kept.opening != nil && *a.kept.opening == key {
		a.kept.opening = nil
		return
	}
	if a.kept.expandedKey != nil && *a.kept.expandedKey == key {
		a.kept.expandedKey = nil
		return
	}
	a.keptShow(member, key)
}

// keptHighlightMS is how long a jumped-to reply stays highlighted.
const keptHighlightMS = 2_400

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
	if a.landKept(session, *identity) {
		return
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
	a.notice = &boardNotice{text: "Outside loaded history · Kept copy"}
	if a.kept.expandedKey == nil || *a.kept.expandedKey != key {
		a.keptShow(jump.item.member, key)
	}
}

// Resolve on the frame that first contains the original. The older page
// may have arrived since input, before the next idle clock tick.
func (a *boardApp) landKept(s *convSession, id sessionKey) bool {
	j := a.kept.jump
	if j == nil || j.identity != id || j.item.member != id.agent || s.rendered == nil || s.stale {
		return false
	}
	span, ok := s.rendered.originals[j.item.key]
	if !ok || span[0] < 0 || span[1] <= span[0] || span[1] > len(s.rendered.mapped.lines) {
		return false
	}
	// A retained send can outlive the reply. Show its context, but do
	// not pass off the question as the saved answer.
	promptOnly := false
	if hit := s.rendered.keepTarget(span[0]); hit != nil {
		promptOnly = hit.sent && j.item.source != keptFromSent
	}
	s.setFollow(false)
	s.keptAnchor = &keptAnchor{key: j.item.key, untilMS: nowMS() + keptHighlightMS}
	a.kept.full = false
	a.kept.jump, a.kept.opening, a.kept.expandedKey = nil, nil, nil
	a.kept.unpinFocused = false
	a.conversation.selection = nil
	if promptOnly {
		a.keptShow(j.item.member, j.item.key)
		a.notice = &boardNotice{text: "Original question · saved reply above"}
	}
	return true
}

// A jump stays anchored through reflow until the user scrolls. Only
// the temporary emphasis expires, independently of the reading position.
type keptAnchor struct {
	key     string
	untilMS uint64
}

func (s *convSession) keptHighlight(a *boardApp, area tui.Rect) *[2]int {
	if s.keptAnchor == nil || s.rendered == nil {
		return nil
	}
	span, ok := s.rendered.originals[s.keptAnchor.key]
	if !ok {
		s.keptAnchor = nil
		return nil
	}
	// Keep context around a short answer. Clamp at both ends so the
	// final message cannot push an otherwise full screen into blank rows.
	n := len(s.rendered.mapped.lines)
	visible := scrollViewport(area, n)
	before := max(0, min(visible/3, visible-(span[1]-span[0])))
	a.scrolls[PaneReplies] = min(max(0, span[0]-before), max(0, n-visible))
	if nowMS() >= s.keptAnchor.untilMS {
		return nil
	}
	a.clock.changesAt(s.keptAnchor.untilMS)
	return &span
}

// Only a jump from Kept replies highlights the message. Hover reveals its button.
func (s *convSession) keptLine(source int, line tui.Line, highlight *[2]int, width uint16, look Look) tui.Line {
	if highlight == nil || source < highlight[0] || source >= highlight[1] {
		return line
	}
	selection := look.wash(clistyle.RoleWaiting, 19)
	if !selection.HasBg {
		selection = look.role(clistyle.RoleSelection)
	}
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
	if index, ok := r.keepIndex[*a.kept.hover]; ok {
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
			// Use the flag already painted in the header. When the header
			// scrolls away use an empty gutter cell, never the message body.
			label = mark
			x := rows.X
			if reply.start == start && rows.Width > 1 && buffer.At(x+1, rows.Y).Symbol == mark {
				x++
			}
			if cell := buffer.At(x, rows.Y); cell != nil && !cell.Skip && (cell.Symbol == " " || cell.Symbol == mark) {
				button = ptr(tui.NewRect(x, rows.Y, 1, 1))
				cell.SetSymbol(mark)
				cell.SetStyle(look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold))
			}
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
			if button != nil && reply.kept {
				buffer.SetStyle(*button, roleChip("", clistyle.RoleWaiting, look).Style)
			} else if button != nil {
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
	delete(a.kept.writes, key)
	if p := a.kept.picker; p != nil && p.member == member && p.rows[p.selected].key == key && p.busy {
		if err == nil {
			a.kept.picker = nil
		} else {
			p.busy = false
		}
	}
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
		a.kept.full = false
		a.notice = &boardNotice{text: failure, failed: true}
		return
	}
	if detail == nil || detail.member != member || a.kept.selectedKey == nil || *a.kept.selectedKey != detail.key {
		a.kept.full = false
		return
	}
	key := detail.key
	a.kept.rememberCopy(detail)
	a.kept.expandedKey, a.kept.reader = &key, detail
}

func (a *boardApp) finishedKeptRemove(member, key, failure string) {
	delete(a.kept.writes, key)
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
	shortcut := key.Modifiers&^tui.KeyModShift == 0 && key.Code == tui.CharKey('B') && a.bindings()["B"] == nil
	if pane, ok := a.focusedPane(); !ok || pane != PaneReplies && !shortcut {
		return false
	}
	member, ok := a.conversationMemberID()
	if !ok || !a.kept.owns(member) || len(a.kept.items) == 0 {
		return false
	}
	if a.conversation.screenMode || a.rightTab != RightTalk || a.tab != TabAgents || !a.kept.focused && len(a.kept.hits) == 0 && a.kept.collapsedHit == nil {
		return false
	}
	plain := key.Modifiers == 0
	code := key.Code
	if shortcut {
		if a.kept.focused && a.focused() == PaneReplies {
			a.kept.fold()
		} else if a.kept.show() {
			a.focus = 1
			a.conversation.selection = nil
		}
		return true
	}
	if !a.kept.focused {
		show := code.Kind == tui.KeyUp && a.scrollOffset(PaneReplies) == 0 || code.Kind == tui.KeyEnter && a.kept.collapsedHit != nil
		if show && plain && a.kept.show() {
			a.conversation.selection = nil
			return true
		}
		return false
	}
	switch {
	case plain && code == tui.CharKey('/'):
		a.kept.startFilter()
	case plain && code == tui.CharKey('r'):
		a.readKeptItem()
	case plain && code.Kind == tui.KeyEsc && a.kept.filter != nil:
		a.kept.filter = nil
		a.kept.reconcileSelection()
	case plain && (code.Kind == tui.KeyUp || code.Kind == tui.KeyDown || code == tui.CharKey('k') || code == tui.CharKey('j') || code.Kind == tui.KeyHome || code.Kind == tui.KeyEnd):
		delta := 1
		if code.Kind == tui.KeyUp || code == tui.CharKey('k') {
			delta = -1
		}
		if code.Kind == tui.KeyHome {
			delta = -len(a.kept.items)
		}
		if code.Kind == tui.KeyEnd {
			delta = len(a.kept.items)
		}
		previous := a.kept.selectedItem()
		a.kept.moveSelection(delta)
		if previous != a.kept.selectedItem() {
			a.kept.cancelReading()
		}
		a.kept.unpinFocused = false
	case plain && (code.Kind == tui.KeyPageDown || code.Kind == tui.KeyPageUp) && !a.kept.preview.area.IsEmpty():
		by := a.kept.preview.page
		if code.Kind == tui.KeyPageUp {
			by = -by
		}
		a.kept.preview.scroll(by)
	case code.Kind == tui.KeyRight && plain:
		if a.kept.selectedItem() != nil {
			a.kept.unpinFocused = true
		}
	case code.Kind == tui.KeyLeft && plain:
		if a.kept.unpinFocused {
			a.kept.unpinFocused = false
		} else {
			a.kept.fold()
		}
	case code.Kind == tui.KeyEsc && plain:
		a.kept.unfocus()
		a.kept.cancelReading()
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

func (s *keptState) cancelReading() {
	s.full = false
	s.jump, s.opening, s.expandedKey = nil, nil, nil
	s.preview.area = tui.Rect{}
}
func (s *keptState) fold() {
	s.cancelReading()
	s.collapsed = true
	s.unfocus()
	s.invalidateHits()
}

// keptRepliesMouse is a press on the kept list: a row jumps, its marker
// toggles, its unpin button unpins on release.
func (a *boardApp) keptRepliesMouse(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	inPane := a.conversation.pane != nil && a.conversation.pane.Contains(at)
	switch {
	case event.Kind == tui.MouseScrollUp || event.Kind == tui.MouseScrollDown:
		if !inPane {
			return false
		}
		if a.kept.preview.area.Contains(at) && a.kept.focus() {
			a.focus = 1
			by := 2
			if event.Kind == tui.MouseScrollUp {
				by = -by
			}
			a.kept.preview.scroll(by)
			return true
		}
		for _, hit := range a.kept.hits {
			if hit.area.Contains(at) && !a.kept.full && a.kept.focus() {
				a.focus = 1
				kind := tui.KeyDown
				if event.Kind == tui.MouseScrollUp {
					kind = tui.KeyUp
				}
				return a.keptRepliesKey(plainKey(tui.KeyCode{Kind: kind}))
			}
		}
	case left(event, tui.MouseDown):
		a.kept.pressedUnpin = nil
		member, ok := a.conversationMemberID()
		if !ok || !inPane {
			return false
		}
		if a.kept.owns(member) && ((a.kept.collapsedHit != nil && a.kept.collapsedHit.Contains(at)) || (a.kept.badge != nil && a.kept.badge.Contains(at))) && a.kept.show() {
			a.focus = 1
			a.conversation.selection = nil
			return true
		}
		if a.kept.owns(member) && a.kept.focused {
			switch {
			case a.kept.findHit.Contains(at):
				a.kept.startFilter()
				return true
			case a.kept.readHit.Contains(at):
				a.readKeptItem()
				return true
			case a.kept.full && a.kept.heading != nil && a.kept.heading.Contains(at):
				a.kept.cancelReading()
				return true
			}
		}
		if a.kept.owns(member) && a.kept.heading != nil && a.kept.heading.Contains(at) {
			a.kept.fold()
			return true
		}
		key, action, hit := a.kept.hitAt(member, at)
		if !hit || !slices.ContainsFunc(a.kept.visibleItems(), func(i keptSummary) bool { return i.key == key }) {
			return false
		}
		if a.kept.selectedKey == nil || *a.kept.selectedKey != key {
			a.kept.cancelReading()
		}
		if f := a.kept.filter; f != nil {
			f.editing = false
		}
		a.kept.full = false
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
		if event.Kind == tui.MouseMoved && inPane && !a.modalOpen() {
			for _, h := range a.kept.hits {
				if h.area.Contains(at) {
					a.pointerCue = h.area
					if h.unpin != nil && h.unpin.Contains(at) {
						a.pointerCue = *h.unpin
					}
					if h.toggle.Contains(at) {
						a.pointerCue = h.toggle
					}
					break
				}
			}
		}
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
// The picker is a snapshot of the recent replies. Reuse the same
// sanitized message as Copy, without another history or Core read.
func (r *renderedTranscript) keepPreview(reply keepableReply) string {
	for row := max(0, reply.start); row < min(reply.end, len(r.copy.rows)); row++ {
		at := r.copy.rows[row].at
		if at == nil || at.message < 0 || at.message >= len(r.copy.messages) {
			continue
		}
		text := r.copy.messages[at.message]
		// Bound wrapping work when a reply includes a large file.
		for i := range text {
			if i >= 768 {
				return strings.TrimSpace(text[:i]) + "…"
			}
		}
		return text
	}
	return reply.excerpt
}

func (a *boardApp) openKeepPicker() {
	if !a.keepMessageCapable() {
		a.say("Kept replies are not ready yet: the chat is still loading, or Core is older.")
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
				rows = append(rows, keepPickerRow{key: reply.key, time: clock, excerpt: reply.excerpt, preview: session.rendered.keepPreview(reply), kept: reply.kept || a.kept.holds(reply.key)})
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
	case picker.busy && key.Code.Kind != tui.KeyEsc:
		return true
	case key.Code.Kind == tui.KeyHome && plain:
		picker.selected = -1
		picker.step(1)
	case key.Code.Kind == tui.KeyEnd && plain:
		picker.selected = len(picker.rows)
		picker.step(-1)
	case (key.Code.Kind == tui.KeyUp || key.Code == tui.CharKey('k')) && plain:
		picker.step(-1)
	case (key.Code.Kind == tui.KeyDown || key.Code == tui.CharKey('j')) && plain:
		picker.step(1)
	case key.Code.Kind == tui.KeyEsc:
		a.kept.picker = nil
	case key.Code.Kind == tui.KeyEnter && plain:
		if id, ok := a.conversationMemberID(); ok && id == picker.member && !picker.rows[picker.selected].kept && !a.kept.holds(picker.rows[picker.selected].key) {
			picker.busy = true
			a.keptAdd(picker.member, picker.rows[picker.selected].key)
		}
	}
	return true
}

func (p *keepPicker) hit(at tui.Position) tui.Rect {
	if p.confirm.Contains(at) {
		return p.confirm
	}
	if p.close.Contains(at) {
		return p.close
	}
	if p.choices.Contains(at) && !p.rows[p.offset+int(at.Y-p.choices.Y)].kept {
		return tui.NewRect(p.choices.X, at.Y, p.choices.Width, 1)
	}
	return tui.Rect{}
}

func (a *boardApp) keepPickerMouse(e tui.MouseEvent) {
	p := a.kept.picker
	at := tui.Position{X: e.Column, Y: e.Row}
	if p.busy {
		return
	}
	if p.pressed != "" {
		if left(e, tui.MouseUp) {
			key := p.pressed
			p.pressed = ""
			if p.confirm.Contains(at) && p.rows[p.selected].key == key {
				a.keepPickerKey(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			}
			return
		}
		if e.Kind == tui.MouseDown || !p.confirm.Contains(at) {
			p.pressed = ""
		}
	}
	switch e.Kind {
	case tui.MouseScrollUp:
		p.step(-1)
	case tui.MouseScrollDown:
		p.step(1)
	case tui.MouseMoved:
		a.pointerCue = p.hit(at)
	case tui.MouseDown:
		if !left(e, tui.MouseDown) {
			return
		}
		switch {
		case p.area.IsEmpty() || !p.area.Contains(at) || p.close.Contains(at):
			a.kept.picker = nil
		case p.confirm.Contains(at):
			p.pressed = p.rows[p.selected].key
		case p.choices.Contains(at) && !p.hit(at).IsEmpty():
			p.selected = p.offset + int(at.Y-p.choices.Y)
		}
	}
}

func paintKeepPicker(b *tui.Buffer, p *keepPicker, body tui.Rect, l Look, glyphs clistyle.Glyphs) {
	p.choices, p.confirm, p.close = tui.Rect{}, tui.Rect{}, tui.Rect{}
	w, h := min(body.Width, 84), min(body.Height, uint16(len(p.rows)+10))
	p.area = tui.NewRect(body.X+(body.Width-w)/2, body.Y+(body.Height-h)/2, w, h)
	if w < 12 || h < 4 {
		return
	}
	b.Clear(p.area)
	warm := l.role(clistyle.RoleWaiting)
	outline := tui.Outline{Title: tui.StyledLine(" Keep a message · "+singleLine(p.agent)+" ", warm.WithModifier(tui.ModifierBold)), Border: warm}
	outline.PaintRounded(p.area, b)
	inner := outline.Inner(p.area)
	if w >= 36 {
		inner = inner.Inner(1, 0)
	}
	muted := l.role(clistyle.RoleMuted)
	space := int(inner.Height) - 1
	preview := 0
	if space >= 7 && inner.Width >= 36 {
		preview = min(5, space-min(len(p.rows), 4))
	}
	n := min(len(p.rows), space-preview)
	p.offset = min(len(p.rows)-n, max(min(p.offset, p.selected), p.selected+1-n))
	p.choices = tui.NewRect(inner.X, inner.Y, inner.Width, uint16(n))
	for i, r := range p.rows[p.offset : p.offset+n] {
		area := tui.NewRect(inner.X, inner.Y+uint16(i), inner.Width, 1)
		style := l.role(clistyle.RoleText)
		prefix := "  "
		switch {
		case r.kept:
			prefix = clistyle.MarkKeepReply.Glyph(glyphs) + " "
			style = l.role(clistyle.RoleMuted)
		case p.offset+i == p.selected:
			prefix = "› "
			style = l.focusStyle()
		}
		if inner.Width < 34 {
			tui.PaintLeft(b, area, tui.StyledLine(fit(prefix+singleLine(r.excerpt), int(inner.Width)), style))
			continue
		}
		stamp := muted
		if p.offset+i == p.selected {
			stamp = style
		}
		tui.PaintLeft(b, area, tui.LineFromSpans(tui.StyledSpan(fit(prefix+r.time, 20), stamp), tui.StyledSpan(fit(singleLine(r.excerpt), int(inner.Width)-20), style)))
	}
	footer := tui.NewRect(inner.X, inner.Bottom()-1, inner.Width, 1)
	if preview > 0 {
		row := p.rows[p.selected]
		top := footer.Y - uint16(preview)
		header := tui.NewRect(inner.X, top, inner.Width, 1)
		paintKeptRule(b, header, "Preview", itoa(p.selected+1)+" / "+itoa(len(p.rows)), l)
		lines := noteWrap(strings.TrimSpace(row.preview), int(inner.Width)-2)
		count := min(preview-1, len(lines))
		for i, text := range lines[:count] {
			if i == count-1 && count < len(lines) {
				text = strings.TrimSpace(fit(text, int(inner.Width)-3)) + "…"
			}
			area := tui.NewRect(inner.X, top+uint16(i)+1, inner.Width, 1)
			tui.PaintLeft(b, area, tui.StyledLine(" "+text, l.role(clistyle.RoleText)))
		}
		b.SetStyle(tui.NewRect(inner.X, top+1, inner.Width, uint16(preview-1)), l.wash(clistyle.RoleWaiting, 9))
	}
	label := "⏎ Keep"
	if p.busy {
		label = "Saving…"
	}
	buttons := tui.PaintChips(b, footer, []tui.ChipSpec{{Label: label, Style: roleChip("", clistyle.RoleWaiting, l).Style}, {Label: "Esc close", Style: l.keycap(false)}}, clistyle.AlignLeft)
	if buttons[0] != nil {
		p.confirm = *buttons[0]
	}
	if buttons[1] != nil {
		p.close = *buttons[1]
	}
	if footer.Width >= 35 {
		hint := "↑↓ choose "
		if footer.Width >= 57 {
			hint = "↑↓ choose  ·  Home / End "
		}
		tui.PaintRight(b, footer, tui.StyledLine(hint, muted))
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

// The row itself owns the sender and time. Only wrap the saved body.
func (a *boardApp) keptExpandedLines(detail *keptDetail, width uint16) ([]tui.Line, [][]paintedLink) {
	const indent = 3
	look := a.look
	bodyWidth := max(int(width)-indent, 1)
	var lines []tui.Line
	var links [][]paintedLink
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
	if interactive && (body.Height < 3 || body.Width < 8) {
		a.kept.unfocus()
	}
	if !a.kept.owns(member) || len(a.kept.items) == 0 || body.Height < 2 || body.Width < 8 {
		return body
	}
	if a.kept.collapsed || body.Height == 2 {
		area := tui.NewRect(body.X, body.Y, body.Width, 1)
		hint := "⏎ show"
		if body.Height == 2 {
			hint = "More space needed"
		}
		paintKeptRule(buffer, area, "▸ Kept · "+itoa(len(a.kept.items)), hint, look)
		if interactive && body.Height > 2 {
			a.kept.collapsedHit = &area
		}
		return tui.NewRect(body.X, body.Y+1, body.Width, body.Height-1)
	}
	items := a.kept.visibleItems()
	// A short Talk pane keeps a navigable single bookmark instead of
	// hiding the still-focused list. Reserve room for the original too.
	headingRows, dividerRows := uint16(1), uint16(1)
	if body.Height < 9 {
		dividerRows = 0
	}
	if body.Height < 6 {
		headingRows = 0
	}
	maxKept := body.Height - min(uint16(3), body.Height-1)
	visible := min(len(items), min(6, max(1, int(body.Height)/5)))
	if a.kept.full {
		visible = min(1, len(items))
		maxKept, headingRows, dividerRows = body.Height, 1, 0
	}
	if a.kept.filter != nil {
		headingRows = 1
	}
	chrome := headingRows + dividerRows
	now := nowMS()
	memberName := "agent"
	if target := a.conversationTarget(); target != nil {
		if name, ok := Str(a.targetRow(*target).Get("name")); ok {
			memberName = name
		}
	}
	var expandedLines []tui.Line
	var expandedLinks [][]paintedLink
	preview := &a.kept.preview
	preview.area = tui.Rect{}
	if detail := a.kept.reader; a.kept.expandedKey != nil && detail != nil && detail.key == *a.kept.expandedKey {
		width := satSub16(body.Width, 1)
		if preview.detail != detail || preview.width != width || preview.look != look || preview.generation != a.references.generation {
			lines, links := a.keptExpandedLines(detail, width)
			*preview = keptPreview{detail: detail, width: width, look: look, generation: a.references.generation, lines: lines, links: links, offset: preview.offset}
		}
		page := int(body.Height) / 3
		if a.kept.full {
			page = int(maxKept)
		}
		preview.page = min(len(preview.lines), page, int(satSub16(maxKept, chrome+uint16(visible))))
		preview.limit = len(preview.lines) - preview.page
		preview.scroll(0)
		end := preview.offset + preview.page
		expandedLines, expandedLinks = preview.lines[preview.offset:end], preview.links[preview.offset:end]
	}
	total := chrome + uint16(visible) + uint16(len(expandedLines))
	keptArea := tui.NewRect(body.X+1, body.Y, satSub16(body.Width, 1), total)
	if keptArea.IsEmpty() {
		return body
	}
	note := "⏎ jump · Space expand · x unpin · ← fold"
	switch {
	case !a.kept.focused:
		note = "↑ select"
		if a.bindings()["B"] == nil {
			note = "B browse  ·  click to jump"
		}
	case a.kept.unpinFocused:
		note = "x unpin · ⏎ unpin · ← back"
	case a.kept.expandedKey != nil && a.kept.selectedKey != nil && *a.kept.expandedKey == *a.kept.selectedKey:
		note = "⏎ jump · Space collapse · x unpin"
	}
	keepMark := clistyle.MarkKeepReply.Glyph(a.glyphs())
	heading := tui.NewRect(keptArea.X, keptArea.Y, keptArea.Width, headingRows)
	if interactive && headingRows > 0 {
		a.kept.heading = &heading
	}
	title := keepMark + " Kept · " + itoa(len(items))
	if a.kept.focused && a.kept.selectedKey != nil {
		if index := slices.IndexFunc(items, func(i keptSummary) bool { return i.key == *a.kept.selectedKey }); index >= 0 {
			title = keepMark + " Kept  " + itoa(index+1) + "/" + itoa(len(items))
		}
	}
	if len(expandedLines) > 0 && preview.limit > 0 {
		note = itoa(preview.offset+1) + "–" + itoa(preview.offset+preview.page) + "/" + itoa(len(preview.lines)) + "  PgUp/Dn · Space close"
	} else if j := a.kept.jump; j != nil {
		note = "Finding original · Esc cancel"
		if j.pages > 0 {
			note = "Finding original  " + itoa(int(j.pages)) + "/8 · Esc cancel"
		}
	} else if a.kept.opening != nil {
		note = "Reading saved text…"
	} else if a.kept.focused && !a.kept.unpinFocused && int(heading.Width) < clistyle.DisplayWidth(title+note)+4 {
		note = "⏎ jump · x unpin"
	}
	if headingRows > 0 {
		if a.kept.full {
			note = "↑↓ read · y copy · ⏎ jump · Esc back"
			if preview.limit > 0 {
				title = "Reading  " + itoa(preview.offset+1) + "–" + itoa(preview.offset+preview.page) + "/" + itoa(len(preview.lines))
			}
			if a.kept.opening != nil {
				note = "Loading text… · Esc back"
			}
			if int(heading.Width) < clistyle.DisplayWidth(title+note)+4 {
				note = "↑↓ · y copy · Esc"
			}
			paintKeptRule(buffer, heading, title, note, look)
		} else if f := a.kept.filter; f != nil && f.editing {
			field := heading
			tag := itoa(len(items)) + "/" + itoa(len(a.kept.items))
			if len(items) == 0 {
				tag = "No match"
			}
			if field.Width > 46 {
				tag += "  ·  ⏎ jump  Esc clear"
			}
			if field.Width > uint16(clistyle.DisplayWidth(tag)+16) {
				field.Width -= uint16(clistyle.DisplayWidth(tag))
				buffer.SetString(field.Right(), field.Y, tag, a.role(clistyle.RoleWaiting))
			}
			paintSearchField(buffer, field, f.editor.String(), &f.editor, "Excerpts", look, nil)
			if interactive {
				a.kept.findHit = heading
			}
		} else {
			space := heading
			if a.kept.focused && a.kept.opening == nil && a.kept.jump == nil && !a.kept.unpinFocused && space.Width >= 38 {
				if f := a.kept.filter; f != nil {
					title = deckCell(title+" / "+f.editor.String(), min(24, int(heading.Width)-22))
				}
				for i, action := range []string{"r Read", "/ Find"} {
					slot := tui.NewRect(space.Right()-8, space.Y, 8, 1)
					space.Width -= 9
					tui.PaintLeft(buffer, slot, tui.LineFromSpans(keycapSpan(action, a.pointerCue == slot, look)))
					if interactive {
						if i == 0 {
							a.kept.readHit = slot
						} else {
							a.kept.findHit = slot
						}
					}
				}
				if clistyle.DisplayWidth(title+note)+4 > int(space.Width) {
					note = "⏎ jump · x unpin"
				}
			}
			paintKeptRule(buffer, space, title, note, look)
		}
	}
	unpinLabel := " " + keepMark + " unpin "
	unpinWidth := clistyle.DisplayWidth(unpinLabel)
	y := keptArea.Y + headingRows
	var paintedLinks [][]paintedLink
	first := 0
	if key := a.kept.selectedKey; key != nil {
		at := slices.IndexFunc(items, func(item keptSummary) bool { return item.key == *key })
		first = max(0, at-visible+1)
	}
	for _, item := range items[first : first+visible] {
		row := tui.NewRect(keptArea.X, y, keptArea.Width, 1)
		selected := a.kept.selectedKey != nil && *a.kept.selectedKey == item.key
		expanded := a.kept.expandedKey != nil && *a.kept.expandedKey == item.key
		marker := "▸ "
		if expanded {
			marker = "▾ "
		}
		showUnpin := !a.kept.full && (a.kept.filter == nil || !a.kept.filter.editing) && int(row.Width) >= unpinWidth+12
		budget := int(row.Width)
		if showUnpin {
			budget = max(int(row.Width)-(unpinWidth+2), 0)
		}
		sender := sanitize(memberName)
		if item.source == keptFromSent {
			sender = "You"
		}
		meta := strings.TrimSpace(fit(sender, max(3, budget/3))) + " · " + a.clock.age(now, item.atMS)
		headW := min(budget, min(26, max(budget/3, clistyle.DisplayWidth(meta)+4)))
		if headingRows == 0 {
			meta = keepMark + " " + itoa(first+1) + "/" + itoa(len(items))
			if a.kept.opening != nil {
				meta += " …"
			} else if preview.page > 0 && expanded {
				meta += " " + itoa(preview.offset+1) + "/" + itoa(len(preview.lines))
			} else if a.kept.focused {
				meta += " ⏎ jump"
			} else if a.bindings()["B"] == nil {
				meta += " B"
			}
			headW = min(budget, clistyle.DisplayWidth(meta)+4)
		}
		head := fit(marker+meta, headW)
		text := fit(singleLine(item.excerpt), budget-headW)
		style := look.role(clistyle.RoleText)
		headStyle := look.role(clistyle.RoleMuted)
		if item.source == keptFromSent {
			headStyle = look.role(clistyle.RoleAccent)
		}
		if selected {
			headStyle = look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
			if a.kept.focused && !a.kept.unpinFocused {
				style = style.Patch(look.wash(clistyle.RoleWaiting, 16))
				headStyle = headStyle.Patch(look.wash(clistyle.RoleWaiting, 16))
				if !style.HasBg {
					style = look.selection()
					headStyle = style
				}
			}
		}
		spans := []tui.Span{tui.StyledSpan(head, headStyle), tui.StyledSpan(text, style)}
		var unpin *tui.Rect
		if showUnpin {
			spans = append(spans, tui.StyledSpan(" ", style))
			button := look.role(clistyle.RoleDim)
			if selected && a.kept.focused {
				button = look.role(clistyle.RoleWaiting)
				if a.kept.unpinFocused {
					button = roleChip("", clistyle.RoleWaiting, look).Style
				}
			}
			label := unpinLabel
			if a.kept.writes[item.key] {
				label = fit(" Pending", unpinWidth)
				button = look.role(clistyle.RoleMuted)
			}
			spans = append(spans, tui.StyledSpan(label, button))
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
			if unpin != nil && !a.kept.writes[item.key] {
				clipped := unpin.Intersect(keptArea)
				hit.unpin = &clipped
			}
			a.kept.hits = append(a.kept.hits, hit)
		}
		y++
		if expanded && expandedLines != nil {
			if interactive {
				preview.area = tui.NewRect(keptArea.X, y, keptArea.Width, uint16(len(expandedLines)))
			}
			for index, line := range expandedLines {
				area := tui.NewRect(keptArea.X, y, keptArea.Width, 1)
				tui.PaintLeft(buffer, area, line)
				buffer.SetString(area.X, area.Y, "│", look.role(clistyle.RoleWaiting))
				paintedLinks = append(paintedLinks, expandedLinks[index])
				y++
			}
			expandedLines = nil
		}
	}
	if interactive && slices.ContainsFunc(paintedLinks, func(links []paintedLink) bool { return len(links) > 0 }) {
		a.paintLinkHits(buffer, tui.NewRect(keptArea.X, keptArea.Y+headingRows, keptArea.Width, uint16(len(paintedLinks))), 0, len(paintedLinks), paintedLinks,
			linkPaint{role: clistyle.RoleText})
	}
	if dividerRows == 0 {
		return tui.NewRect(body.X, body.Y+total, body.Width, body.Height-total)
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
