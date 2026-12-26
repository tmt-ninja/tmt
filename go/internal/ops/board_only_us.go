package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// An agent's chat holds what the viewer and the agent say to each other and
// what other agents ask it. ctrl-o leaves the others out; `[` and `]` step
// through the viewer's own exchange either way.

type usHit struct {
	area tui.Rect
	act  func(*boardApp)
}

func (a *boardApp) usScope() *convSession {
	c := &a.conversation
	if a.tab != TabAgents || a.rightTab != RightTalk || a.flow.open || c.screenMode || c.active == nil || a.workspace.Selected == nil ||
		a.workspace.Selected.Kind != TargetMember || a.modalOpen() || a.searching || a.kept.picker != nil || a.kept.focused || a.loading {
		return nil
	}
	return c.sessions[*c.active]
}

func (a *boardApp) toggleOnlyUs() {
	a.onlyUs = !a.onlyUs
	a.conversation.selection = nil
	if a.onlyUs {
		a.say("Only you and the agent")
	} else {
		a.say("Every message, agents included")
	}
}

// usKey takes ctrl-o and alt-up/down wherever the chat is on screen, also
// while a message is being written; [ and ] step when nothing is typed.
func (a *boardApp) usKey(key tui.KeyEvent) bool {
	if key.Kind == tui.KeyRelease {
		return false
	}
	report := a.chosenReport()
	if key.Modifiers == 0 && key.Code.Kind == tui.KeyEnter && report != "" {
		a.toggleReport(report)
		return true
	}
	a.conversation.chosen = ""
	if a.glance.editing || a.usScope() == nil {
		return false
	}
	switch {
	case key.Modifiers == tui.KeyModControl && key.Code == tui.CharKey('o'):
		a.toggleOnlyUs()
	case key.Modifiers == tui.KeyModAlt && key.Code.Kind == tui.KeyUp:
		a.stepOurs(-1)
	case key.Modifiers == tui.KeyModAlt && key.Code.Kind == tui.KeyDown:
		a.stepOurs(1)
	case key.Modifiers != 0 || a.input != nil:
		return false
	case key.Code == tui.CharKey('[') && a.bindings()["["] == nil:
		a.stepOurs(-1)
	case key.Code == tui.CharKey(']') && a.bindings()["]"] == nil:
		a.stepOurs(1)
	default:
		return false
	}
	return true
}

func (a *boardApp) usMouse(event tui.MouseEvent) bool {
	if !left(event, tui.MouseDown) || a.modalOpen() {
		return false
	}
	a.conversation.chosen = ""
	for _, hit := range a.conversation.usHits {
		if hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			hit.act(a)
			return true
		}
	}
	return false
}

// stepOurs lands on the previous or next message between the viewer and the
// agent, lights it up and says where it is among them.
func (a *boardApp) stepOurs(step int) {
	session := a.usScope()
	if session == nil || session.rendered == nil {
		return
	}
	ours := session.rendered.ours
	if len(ours) == 0 {
		a.say("No messages between you and " + a.conversationAgentName() + " here yet.")
		return
	}
	at := slices.IndexFunc(ours, func(message ourMessage) bool { return message.key == session.ourAt })
	switch {
	case at >= 0:
		at += step
	case step < 0:
		// Back starts at the last message in sight.
		bottom := len(session.rendered.mapped.lines)
		if area := a.conversation.responseArea; area != nil && !session.follow {
			bottom = a.scrollOffset(PaneReplies) + int(area.Height)
		}
		at = len(ours) - 1
		for at > 0 && ours[at].start >= bottom {
			at--
		}
	case session.follow:
		at = len(ours)
	default:
		top := a.scrollOffset(PaneReplies)
		at = slices.IndexFunc(ours, func(message ourMessage) bool { return message.start > top })
		if at < 0 {
			at = len(ours)
		}
	}
	if at < 0 {
		session.olderDemand = session.paneOutput.kind == observationObserved && session.paneOutput.page.cursor() != nil
		if session.olderDemand {
			a.say("Reading older messages…")
		} else {
			a.say("This is the first message between you and " + a.conversationAgentName() + ".")
		}
		return
	}
	if at >= len(ours) {
		session.ourAt = ""
		a.scrollPane(PaneReplies, scrollStep{bottom: true})
		a.say("Latest")
		return
	}
	session.setFollow(false)
	session.ourAt = ours[at].key
	session.keptAnchor = &keptAnchor{key: ours[at].key, untilMS: nowMS() + keptHighlightMS}
	a.conversation.chosen = ours[at].key
	said := "You and " + a.conversationAgentName() + " · " + itoa(at+1) + " of " + itoa(len(ours))
	if report := a.chosenReport(); report != "" {
		said += map[bool]string{true: " · Enter opens it", false: " · Enter closes it"}[session.folded(report)]
	}
	a.say(said)
}

// memberControls are the chat header's buttons, widest wording first.
type memberControls struct {
	parts []usControl
}

type usControl struct {
	words []string
	style tui.Style
	hover tui.Style
	act   func(*boardApp)
	kind  int
	mark  *tui.Style // of the first cell, when it has its own
}

const (
	usPlain = iota
	usChecklist
	usKept
	usUnread
)

func (c *memberControls) width() int {
	width := 0
	for i, part := range c.parts {
		if i > 0 {
			width++
		}
		width += clistyle.DisplayWidth(part.words[0])
	}
	return width
}

// shorten takes the next shorter wording of the longest control.
func (c *memberControls) shorten() bool {
	at := -1
	for i, part := range c.parts {
		if len(part.words) > 1 && (at < 0 || clistyle.DisplayWidth(part.words[0]) > clistyle.DisplayWidth(c.parts[at].words[0])) {
			at = i
		}
	}
	if at < 0 {
		return false
	}
	c.parts[at].words = c.parts[at].words[1:]
	return true
}

func (a *boardApp) memberControls(target OpsTarget) *memberControls {
	c := &memberControls{}
	if !a.listShown {
		c.parts = a.memberStatus(target)
	}
	idle, hot := a.look.keycap(false), a.look.keycap(true).WithModifier(tui.ModifierUnderlined)
	if a.kept.owns(target.Identity) && len(a.kept.items) > 0 && !a.conversation.screenMode && a.rightTab == RightTalk {
		mark := clistyle.MarkKeepReply.Glyph(a.glyphs()) + " " + itoa(len(a.kept.items))
		style := a.look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
		c.parts = append(c.parts, usControl{words: []string{mark + " kept", mark}, style: style, hover: style, kind: usKept})
	}
	if a.rightTab == RightTalk && !a.conversation.screenMode {
		words := []string{" ^O  Everyone ", " ^O All "}
		style := idle
		if a.onlyUs {
			words = []string{" ^O  You + agent ", " ^O You "}
			if session := a.conversation.sessions[keyOf(a.viewerID(), target.Identity)]; session != nil && session.rendered != nil && session.rendered.hidden > 0 {
				hidden := itoa(session.rendered.hidden) + " hidden "
				words = []string{" ^O  You + agent · " + hidden, " ^O You · " + hidden, " ^O " + hidden}
			}
			style = a.look.focusStyle()
		}
		c.parts = append(c.parts, usControl{words: words, style: style, hover: hot, act: (*boardApp).toggleOnlyUs},
			usControl{words: []string{" [ "}, style: idle, hover: hot, act: func(a *boardApp) { a.stepOurs(-1) }},
			usControl{words: []string{" ] "}, style: idle, hover: hot, act: func(a *boardApp) { a.stepOurs(1) }})
	}
	if target.HasRoom {
		label := "Checklist"
		if summary, ok := a.notes.summary(checklistKey{target.Room, target.Identity}); ok {
			label = checklistChip(&summary)
		}
		words := []string{" " + label + " "}
		if key := a.uiKey("MemberNotes", "ctrl-l"); key != "" {
			words = []string{" " + key + "  " + label + " ", " " + key + " "}
		}
		c.parts = append(c.parts, usControl{words: words, style: idle, hover: hot, kind: usChecklist})
	}
	return c
}

// memberStatus is the agent's state and unread count. The list shows both, so
// the header has them only on a screen without the list.
func (a *boardApp) memberStatus(target OpsTarget) []usControl {
	look, muted := a.look, a.look.role(clistyle.RoleMuted)
	state := usControl{words: []string{stateGlyph(nil, a.glyphs()) + " unknown"}, style: muted, hover: muted}
	if row := a.snapshot().Roster.memberTargetRow(target); row != nil && row.Activity != nil {
		label := agentSummary(row.State, row.Activity.Waiting, row.Activity.label(a.activityStale(), a.nowMS))
		mark := stateMark(&label.state, look, a.glyphs())
		if label.state == "working" {
			mark = tui.StyledSpan(stateGlyph(&label.state, a.glyphs()), look.role(clistyle.RoleWorking))
		}
		state.words, state.mark = []string{mark.Content + " " + label.state}, &mark.Style
	}
	parts := []usControl{state}
	if count := a.unreadTarget(target); count.total > 0 {
		mark := unreadMark(count, look, a.glyphs())
		words := mark.Content + " " + count.label()
		parts = append(parts, usControl{words: []string{words, strings.TrimSuffix(words, " unread")}, style: muted, hover: muted, kind: usUnread, mark: &mark.Style})
	}
	return parts
}

func (a *boardApp) paintMemberControls(b *tui.Buffer, area tui.Rect, c *memberControls, target OpsTarget) {
	x := area.X
	for _, part := range c.parts {
		width := uint16(clistyle.DisplayWidth(part.words[0]))
		if x+width > area.Right() {
			return
		}
		hit := tui.NewRect(x, area.Y, width, 1)
		style := part.style
		if !a.modalOpen() && (a.composerHover == hit || a.pointerCue == hit) {
			style = part.hover
		}
		b.SetString(x, area.Y, part.words[0], style)
		if part.mark != nil {
			b.SetStyle(tui.NewRect(x, area.Y, 1, 1), *part.mark)
		}
		switch {
		case part.kind == usUnread:
			a.pushUnreadRowHit(hit, target)
		case part.kind == usKept:
			a.kept.badge = ptr(hit)
		case part.kind == usChecklist:
			if a.selectionVisible() {
				a.workspaceActions = append(a.workspaceActions, workspaceActionHit{area: hit, owner: target, kind: hitMemberNotes})
			}
		case part.act != nil:
			a.conversation.usHits = append(a.conversation.usHits, usHit{hit, part.act})
		}
		x += width + 1
	}
}
