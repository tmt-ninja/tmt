package ops

import (
	"maps"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Unread answers (unread.rs): one actor-fenced page of Core answers and
// their acknowledgment revisions; finals and captured turns count alike.

const (
	unreadAnswersLimit = 50
	maxTimestamp       = 9_007_199_254_740_991
)

func (c unreadCount) label() string {
	if c.total == 0 {
		return ""
	}
	more := ""
	if c.more {
		more = "+"
	}
	return strconv.FormatUint(c.total, 10) + more + " unread"
}

func (c *unreadCount) add(other unreadCount) {
	c.total += other.total
	c.more = c.more || other.more
}

type answerKind int

const (
	answerUnknown answerKind = iota
	answerFinal
	answerTurn
)

// unreadAnswer is one answer and its acknowledgment revision.
type unreadAnswer struct {
	request, member string
	answeredAtMS    uint64
	kind            answerKind
	revision        uint64
	acknowledged    bool
}

// ackOutcome is Core's answer for one acknowledgment.
type ackOutcome struct {
	kind    ackKind
	current uint64
}

type ackKind int

const (
	ackAcknowledged ackKind = iota
	ackConflict
	ackNotFound
)

// ackCompleted is one acknowledgment write's outcomes.
type ackCompleted struct {
	actor string
	items []ackItem
}

type ackItem struct {
	answer  unreadAnswer
	outcome ackOutcome
}

// settle applies an outcome for sent; false only for notFound at its
// exact revision.
func (a *unreadAnswer) settle(sent unreadAnswer, outcome ackOutcome) bool {
	switch {
	case outcome.kind == ackAcknowledged && a.revision == sent.revision:
		a.acknowledged = true
	case outcome.kind == ackConflict && a.revision < outcome.current:
		a.revision, a.acknowledged, a.kind = outcome.current, false, answerUnknown
	case outcome.kind == ackNotFound && a.revision == sent.revision:
		return false
	}
	return true
}

// unreadPage is one page of the actor's answers by member.
type unreadPage struct {
	actor      string
	replies    map[string][]unreadAnswer
	nextBefore any
}

func unreadTimestamp(value any) (uint64, bool) {
	at, ok := U64(value)
	return at, ok && at >= 1 && at <= maxTimestamp
}

// readUnreadPage parses an answers page; malformed or missing pieces
// never replace a held page.
func readUnreadPage(actor string, document any) *unreadPage {
	items, ok := Arr(Path(document, "items"))
	if !ok || actor == "" || len(items) > unreadAnswersLimit {
		return nil
	}
	object, isObject := document.(*Object)
	if !isObject || !object.Has("nextBefore") {
		return nil
	}
	cursor := object.Get("nextBefore")
	var next any
	if cursor != nil {
		if _, ok := unreadTimestamp(Path(cursor, "answeredAtMs")); !ok {
			return nil
		}
		if request, _ := Str(Path(cursor, "requestId")); request == "" || len(items) == 0 {
			return nil
		}
		next = cursor
	}
	requests := map[string]unreadAnswer{}
	for _, item := range items {
		kind, _ := Str(Path(item, "kind"))
		sender, _ := Str(Path(item, "sender", "identityId"))
		if kind != "request" && kind != "announcement" || sender != actor {
			return nil
		}
		request, _ := Str(Path(item, "requestId"))
		member, _ := Str(Path(item, "recipientId"))
		at, okAt := unreadTimestamp(Path(item, "answeredAtMs"))
		revision, okRevision := unreadTimestamp(Path(item, "revision"))
		acknowledged, okAck := Path(item, "acknowledged").(bool)
		body, _ := Str(Path(item, "answer"))
		answer := unreadAnswer{request: request, member: member, answeredAtMS: at, revision: revision, acknowledged: acknowledged,
			kind: map[string]answerKind{"final": answerFinal, "turn": answerTurn}[body]}
		if request == "" || member == "" || !okAt || !okRevision || !okAck || answer.kind == answerUnknown {
			return nil
		}
		if previous, held := requests[request]; held && previous != answer {
			return nil
		}
		requests[request] = answer
	}
	page := &unreadPage{actor: actor, replies: map[string][]unreadAnswer{}, nextBefore: next}
	for _, request := range slices.Sorted(maps.Keys(requests)) {
		answer := requests[request]
		page.replies[answer.member] = append(page.replies[answer.member], answer)
	}
	return page
}

func (p *unreadPage) answers(member string) []unreadAnswer { return p.replies[member] }

func (p *unreadPage) answer(member, request string) *unreadAnswer {
	// Both page readers group by member in request order. Settling only
	// removes entries, so visible rows can look up revisions directly.
	answers := p.replies[member]
	index, ok := slices.BinarySearchFunc(answers, request, func(a unreadAnswer, key string) int { return compareStrings(a.request, key) })
	if ok {
		return &answers[index]
	}
	return nil
}

// acknowledged settles an acknowledgment that may land after a newer page:
// only the exact revision turns read.
func (p *unreadPage) acknowledged(completed ackCompleted) {
	if p.actor != completed.actor {
		return
	}
	for _, item := range completed.items {
		answers := p.replies[item.answer.member]
		kept := answers[:0]
		for _, answer := range answers {
			if answer.request != item.answer.request || answer.settle(item.answer, item.outcome) {
				kept = append(kept, answer)
			}
		}
		if answers != nil {
			p.replies[item.answer.member] = kept
		}
	}
}

// retainAcknowledged keeps a pre-acknowledgment read from turning the same
// revision unread again.
func (p *unreadPage) retainAcknowledged(held *unreadPage) {
	if held == nil || p.actor != held.actor {
		return
	}
	for member, answers := range p.replies {
		for index := range answers {
			answer := &p.replies[member][index]
			if old := held.answer(answer.member, answer.request); old != nil {
				switch {
				case old.revision > answer.revision:
					*answer = *old
				case old.revision == answer.revision && old.acknowledged:
					answer.acknowledged = true
				}
			}
		}
	}
}

func (p *unreadPage) count(member string) unreadCount {
	var count unreadCount
	var oldest *unreadAnswer
	for index, answer := range p.answers(member) {
		if !answer.acknowledged {
			count.total++
		}
		if oldest == nil || answer.answeredAtMS < oldest.answeredAtMS || answer.answeredAtMS == oldest.answeredAtMS && answer.request < oldest.request {
			oldest = &p.replies[member][index]
		}
	}
	count.more = p.nextBefore != nil && oldest != nil && !oldest.acknowledged
	return count
}

// unreadPage is the viewer's held answers page.
func (a *boardApp) unreadPage() *unreadPage {
	if a.view == nil || a.view.meID == nil {
		return nil
	}
	return a.leads.unreadFor(*a.view.meID)
}

// unreadCount is member's unread answers: the head page, older ones the
// open overlay holds, and local marks.
func (a *boardApp) unreadCount(member string) unreadCount {
	if a.view == nil || a.view.meID == nil {
		return unreadCount{}
	}
	actor := *a.view.meID
	page := a.unreadPage()
	var count unreadCount
	if page != nil {
		count = page.count(member)
		for _, answer := range page.answers(member) {
			if !answer.acknowledged && a.readsNow(actor, answer) {
				count.total--
			}
		}
		if a.unreadOverlay != nil {
			count.add(a.unreadOverlay.additionalCount(page, member))
		}
	}
	if !a.unread.local.hasMarks(actor) {
		return count
	}
	known := map[string]unreadAnswer{}
	var all []unreadAnswer
	all = append(all, a.unread.local.answers(actor, member)...)
	if a.unreadOverlay != nil {
		all = append(all, a.unreadOverlay.answers(actor, member)...)
	}
	if page != nil {
		all = append(all, page.answers(member)...)
	}
	for _, answer := range all {
		entry, ok := known[answer.request]
		if !ok || answer.revision > entry.revision || answer.revision == entry.revision && answer.acknowledged {
			known[answer.request] = answer
		}
	}
	count.total = 0
	for _, answer := range known {
		if a.answerUnread(actor, answer) && (a.unread.local.contains(actor, answer) || !a.readsNow(actor, answer)) {
			count.total++
		}
	}
	return count
}

// arrivesWithin is how long an answer to the person in front of its chat may
// take from Core's list of answers to the chat itself.
const arrivesWithin = 3_000

// readsNow: Core calls the answer unread, but the person has it on the screen
// or gets it there in a moment. It never counts in between (#9562).
func (a *boardApp) readsNow(actor string, answer unreadAnswer) bool {
	if held, ok := a.unread.writer.updates[ackKey{actor, answer.request}]; ok && held.revision >= answer.revision && a.unread.writer.failures == 0 {
		return true // seen, and on its way to Core
	}
	open := a.conversation.active // of the last frame: the rows themselves ask here
	if open == nil || *open != keyOf(&actor, answer.member) || !a.readsChat() {
		return false
	}
	if slices.ContainsFunc(a.unread.displayed, func(body answerBody) bool {
		return body.actor == actor && body.member == answer.member && body.request == answer.request &&
			(body.revision != nil && *body.revision >= answer.revision || body.revision == nil && body.atMS != nil && *body.atMS == answer.answeredAtMS)
	}) {
		return true
	}
	session := a.conversation.sessions[*open]
	since := a.unread.readsSinceMS
	if session == nil || !session.follow || since == 0 || answer.answeredAtMS < since || a.nowMS >= answer.answeredAtMS+arrivesWithin {
		return false
	}
	a.clock.changesAt(answer.answeredAtMS + arrivesWithin)
	return true
}

// unreadPending: something is unread for the viewer.
func (a *boardApp) unreadPending() bool {
	if a.view == nil || a.view.meID == nil {
		return false
	}
	if a.unread.local.hasMarks(*a.view.meID) {
		return true
	}
	if page := a.unreadPage(); page != nil {
		for _, answers := range page.replies {
			for _, answer := range answers {
				if !answer.acknowledged {
					return true
				}
			}
		}
	}
	return false
}

// unreadTarget is a row's unread answers: a member's, or a squad's or the
// pool's members' together.
func (a *boardApp) unreadTarget(target OpsTarget) unreadCount {
	if a.unreadPage() == nil && (a.view == nil || a.view.meID == nil || !a.unread.local.hasMarks(*a.view.meID)) {
		return unreadCount{}
	}
	snapshot := a.snapshot()
	members := func(ids []string) unreadCount {
		var count unreadCount
		seen := map[string]bool{}
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				count.add(a.unreadCount(id))
			}
		}
		return count
	}
	switch target.Kind {
	case TargetMember:
		return a.unreadCount(target.Identity)
	case TargetSquad:
		if snapshot != nil {
			for _, squad := range snapshot.Roster.Squads {
				if squad.RoomID == target.Room {
					return members(squad.Members)
				}
			}
		}
	case TargetPool:
		if snapshot != nil {
			var ids []string
			for _, member := range snapshot.Roster.pool() {
				ids = append(ids, member.ID)
			}
			return members(ids)
		}
	}
	return unreadCount{}
}

// markRead freezes the member's known keys read; a walk takes older
// Core-unread ones.
func (a *boardApp) markRead(member string) bool {
	if a.view == nil || a.view.meID == nil {
		return false
	}
	actor := *a.view.meID
	answers := map[string]unreadAnswer{}
	for _, answer := range a.unread.local.answers(actor, member) {
		answers[answer.request] = answer
	}
	var before any
	if page := a.unreadPage(); page != nil {
		before = page.nextBefore
		for _, answer := range page.answers(member) {
			held, ok := answers[answer.request]
			if (!answer.acknowledged || ok) && (!ok || answer.revision >= held.revision) {
				answers[answer.request] = answer
			}
		}
	}
	active := len(answers) > 0 || before != nil
	var list []unreadAnswer
	for _, request := range slices.Sorted(maps.Keys(answers)) {
		list = append(list, answers[request])
	}
	a.explicitAnswersRead(actor, list)
	if before != nil {
		a.unread.writer.markMember(actor, member, before)
	}
	return active
}

func (a *boardApp) markReadSelected() {
	if member := a.selectedMember(); member == nil || !a.markRead(member.Identity) {
		a.say("Nothing unread here.")
	}
}

// unreadIdentities are the members with unread answers on the head page.
func (a *boardApp) unreadIdentities() map[string]bool {
	if a.view == nil || a.view.meID == nil {
		return nil
	}
	page := a.unreadPage()
	if page == nil {
		page = &unreadPage{}
	}
	local := a.unread.local.members(*a.view.meID)
	if len(page.replies) == 0 && len(local) == 0 {
		return nil
	}
	identities := map[string]bool{}
	for member := range page.replies {
		if slices.ContainsFunc(page.answers(member), func(answer unreadAnswer) bool { return !answer.acknowledged && !a.readsNow(page.actor, answer) }) {
			identities[member] = true
		}
	}
	// Local marks add their members beside Core's head page.
	for _, member := range local {
		identities[member] = true
	}
	return identities
}

// unreadMark is the glyph an unread count carries; ● stays for working.
func unreadMark(count unreadCount, look Look, glyphs clistyle.Glyphs) *tui.Span {
	if count.total == 0 {
		return nil
	}
	span := tui.StyledSpan(clistyle.MarkDecision.Glyph(glyphs), look.role(clistyle.RoleUnread))
	return &span
}

// unreadLine is the shared unread override: the mark, then the muted count.
func unreadLine(count unreadCount, look Look, glyphs clistyle.Glyphs) *tui.Line {
	mark := unreadMark(count, look, glyphs)
	if mark == nil {
		return nil
	}
	line := tui.LineFromSpans(*mark, tui.StyledSpan(" "+count.label(), look.role(clistyle.RoleMuted)))
	return &line
}

// acknowledged settles a completed acknowledgment in the held page.
func (s *leadsState) acknowledged(completed ackCompleted) {
	if s.unread != nil {
		s.unread.acknowledged(completed)
	}
}

// finishedUnread applies an acknowledgment write's outcome. refused is why
// Core will never take it; another failure is written again without a word.
func (a *boardApp) finishedUnread(completed *ackCompleted, refused *SquadError) {
	if completed != nil {
		a.leads.acknowledged(*completed)
		if o := a.unreadOverlay; o != nil && a.view != nil && a.view.meID != nil && *a.view.meID == completed.actor {
			o.acknowledged(*completed)
		}
		if err := a.unread.local.completed(*completed); err != nil {
			a.say(err.Error())
		}
	}
	a.unreadObserved()
	if ackRefused(refused) {
		a.notice = &boardNotice{text: "Some messages were not marked as read. They stay unread.", failed: true}
	}
}

// unreadObserved settles local marks against the held page.
func (a *boardApp) unreadObserved() {
	if page := a.unreadPage(); page != nil {
		a.unread.local.observe(page)
	}
}
