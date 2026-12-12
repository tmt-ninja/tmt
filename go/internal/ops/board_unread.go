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
	for index := range p.replies[member] {
		if p.replies[member][index].request == request {
			return &p.replies[member][index]
		}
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

// unreadCount is member's unread answers. Local marks and the overlay's
// older pages join with their features.
func (a *boardApp) unreadCount(member string) unreadCount {
	page := a.unreadPage()
	if page == nil {
		return unreadCount{}
	}
	return page.count(member)
}

// unreadTarget is a row's unread answers: a member's, or a squad's or the
// pool's members' together.
func (a *boardApp) unreadTarget(target OpsTarget) unreadCount {
	if a.unreadPage() == nil {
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

// unreadIdentities are the members with unread answers on the head page.
func (a *boardApp) unreadIdentities() map[string]bool {
	page := a.unreadPage()
	identities := map[string]bool{}
	if page == nil {
		return identities
	}
	for member := range page.replies {
		if page.count(member).total > 0 {
			identities[member] = true
		}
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

// finishedUnread applies an acknowledgment write's outcome; a failure says
// how to retry (controller.rs finished_unread).
func (a *boardApp) finishedUnread(completed *ackCompleted, failure string) {
	if completed != nil {
		a.leads.acknowledged(*completed)
	}
	if page := a.unreadPage(); page != nil {
		a.unread.writer.observed(page)
	}
	if held := a.unread.writer.failure(); held != "" {
		failure = held
	}
	if failure != "" {
		a.notice = &boardNotice{text: "Unread update failed: " + failure + " " + a.unread.writer.recovery(), failed: true}
	}
}
