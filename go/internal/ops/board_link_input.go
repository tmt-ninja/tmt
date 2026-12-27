package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Link input (member_links.rs): ←→ move through the reader's links, or a
// selected row's names; Enter opens the focused link's popover or menu,
// Esc lets go; a press opens the link under it. Talk-run and
// terminal-send controls join with their features.

// linkPress is a press held until its release on the same link.
type linkPress struct {
	hit     linkHit
	at      tui.Position
	dragged bool
}

// memberLinkKey takes a key for links; false passes it on.
func (a *boardApp) memberLinkKey(key tui.KeyEvent) bool {
	code := key.Code
	if a.focus == 0 {
		switch code.Kind {
		case tui.KeyUp, tui.KeyDown, tui.KeyPageUp, tui.KeyPageDown, tui.KeyHome, tui.KeyEnd:
			a.links.focused = nil
			return false
		}
	}
	if a.focus == 1 && a.input == nil && a.terminalSendKey(key) {
		return true
	}
	if a.talkRunKey(key) {
		return true
	}
	if code == tui.CharKey('@') && a.focus == 0 && a.input == nil && (key.Modifiers == 0 || key.Modifiers == tui.KeyModShift) && a.bindings()["@"] == nil {
		hits := a.rowNameHits()
		if len(hits) == 0 {
			return false
		}
		if len(hits) == 1 {
			a.links.focused = nil
			a.openMemberLink(hits[0])
			return true
		}
		first := hits[0]
		a.links.focused = &first
		return true
	}
	name, ok := eventName(key)
	if key.Modifiers != 0 || !ok || !a.readerLinkDefaultKey(name) {
		return false
	}
	var candidates []linkHit
	if a.focus == 0 {
		candidates = a.rowNameHits()
	} else {
		for _, hit := range a.links.hits {
			if hit.reader && hit.target.kind != linkReport {
				candidates = append(candidates, hit)
			}
		}
	}
	type seenKey struct {
		kind              linkKind
		value             string
		fence             *fenceKey
		actionID          uint64
		occurrence        int
		surface           tui.Rect
		command, sentText string
	}
	seen := map[seenKey]bool{}
	var hits []linkHit
	for _, hit := range candidates {
		key := seenKey{hit.target.kind, hit.target.value, hit.target.fence, hit.target.actionID, hit.occurrence, hit.surface, "", ""}
		if hit.target.command != nil {
			key.command, key.sentText = hit.target.command.shown, hit.target.command.text
		}
		if !seen[key] {
			seen[key] = true
			hits = append(hits, hit)
		}
	}
	// The rows of answered messages are under nearly every message: the keys
	// come to them after the links in the text.
	last := func(hit linkHit) bool { return hit.target.kind == linkAnswer }
	hits = append(slices.DeleteFunc(slices.Clone(hits), last), slices.DeleteFunc(hits, func(hit linkHit) bool { return !last(hit) })...)
	index := -1
	if focused := a.links.focused; focused != nil {
		for at, hit := range hits {
			if hit.equal(*focused) {
				index = at
			}
		}
	}
	if a.focus == 0 && index < 0 {
		return false
	}
	if len(hits) == 0 {
		a.links.focused = nil
		return false
	}
	switch {
	case code.Kind == tui.KeyLeft || code.Kind == tui.KeyRight:
		next := 0
		if index >= 0 {
			step := 1
			if code.Kind == tui.KeyLeft {
				step = len(hits) - 1
			}
			next = (index + step) % len(hits)
		}
		focused := hits[next]
		a.links.focused = &focused
		return true
	case code.Kind == tui.KeyEnter && index >= 0:
		a.openMemberLink(hits[index])
		return true
	case code.Kind == tui.KeyEsc && index >= 0:
		a.links.focused = nil
		return true
	}
	return false
}

// memberLinkMouse: a press opens the link under it; an inline button acts
// on a release inside the same button.
func (a *boardApp) memberLinkMouse(event tui.MouseEvent) bool {
	at := tui.Position{X: event.Column, Y: event.Row}
	switch {
	case left(event, tui.MouseDown):
		a.links.pressed = nil
		for _, hit := range a.links.hits {
			if !hit.area.Contains(at) {
				continue
			}
			if hit.target.inlineButton() {
				a.links.pressed = &linkPress{hit: hit, at: at}
				return true
			}
			if surface := a.conversation.surface; hit.reader && !a.modalOpen() && surface != nil && surface.area.Contains(at) {
				// A conversation link stays clickable, but a drag selects its text.
				a.links.pressed = &linkPress{hit: hit, at: at}
				return false
			}
			a.openMemberLink(hit)
			return true
		}
	case event.Kind == tui.MouseDrag && event.Button == tui.MouseLeft:
		if pressed := a.links.pressed; pressed != nil {
			if pressed.hit.target.inlineButton() && pressed.hit.area.Contains(at) {
				return true
			}
			pressed.dragged = true
		}
	case left(event, tui.MouseUp):
		pressed := a.links.pressed
		a.links.pressed = nil
		if pressed == nil || pressed.dragged || !pressed.hit.area.Contains(at) || !pressed.hit.target.inlineButton() && pressed.at != at {
			return false
		}
		for _, current := range a.links.hits {
			// New transcript lines can grow the surface below an unchanged link.
			held := pressed.hit
			held.surface.Height = current.surface.Height
			if current.equal(held) {
				a.conversation.selection = nil
				a.openMemberLink(current)
				return true
			}
		}
	}
	return false
}

// openMemberLink opens what a link offers: a destination popover, a fence
// copy, a Work menu or a member's menu.
func (a *boardApp) openMemberLink(hit linkHit) {
	target := hit.target
	switch target.kind {
	case linkFenceRun:
		if target.talk {
			a.runTranscriptCommand(hit.transcript, target.value, hit.clipped)
		} else if owner := a.terminalsOwner(); owner != nil {
			a.commandForm(*owner, target.value)
		}
	case linkFenceCopy:
		a.copyFenceJob(target)
	case linkCommand:
		if target.command != nil {
			a.showCommandMenu(*target.command, hit.area, hit.transcript)
		}
	case linkFile:
		a.filePopover(target.value, hit.area)
	case linkURL:
		a.openURLLink(hit)
	case linkWork:
		a.openWorkLink(target.value, hit.area)
	case linkAnswer:
		a.openAnswer(target.value)
	case linkReport:
		a.toggleReport(target.value)
	case linkTerminalSend:
		a.terminalSendAction(target.value, terminalSendAction(target.actionID))
	case linkTalkRun:
		a.talkRunAction(target.actionID, target.talkRunAction())
	case linkMember:
		a.openMemberMenu(target.value, hit.area)
	case linkChecklist:
		a.openChecklistLink(hit)
	default:
		a.say("This control is not available in this build yet.")
	}
}

// copyFenceJob copies a fence strip's source and marks the strip copied.
func (a *boardApp) copyFenceJob(target linkTarget) {
	text, key, program := target.value, target.fence, a.clipboard
	a.submit("Copying…", func(*Core) func(a *boardApp) {
		_, err := copyText(text, program, tmuxSocket())
		return func(a *boardApp) {
			if err != nil {
				a.notice = &boardNotice{text: err.Error(), failed: true}
				return
			}
			a.fenceCopied(key, strings.Count(strings.TrimSuffix(text, "\n"), "\n")+1)
		}
	})
}

// openWorkLink is a Work reference's menu: open it or copy its number.
func (a *boardApp) openWorkLink(number string, anchor tui.Rect) {
	references := a.work.references()
	reference := references.get(number)
	if reference == nil {
		a.say("This Work reference is unavailable.")
		return
	}
	title := reference.title
	if number == reference.number && !strings.HasPrefix(number, "colab://") {
		title = "#" + number
	}
	copyLabel := "Copy number"
	if strings.HasPrefix(number, "colab://") || strings.HasPrefix(number, pageTokenPrefix) || strings.HasPrefix(number, legacyPageTokenPrefix) {
		copyLabel = "Copy reference"
	}
	a.menu = &boardMenu{title: title, entries: []boardMenuEntry{{label: "Open in Pages", work: reference},
		{label: copyLabel, kind: choiceLinkCopy, id: "link-copy:" + number}}, anchor: &anchor}
}

// memberLinkBinding is the member-scope action of verb a mention offers.
func (a *boardApp) memberLinkBinding(target OpsTarget, verb string) *Action {
	row := a.targetRow(target)
	if row == nil {
		return nil
	}
	host, _ := Str(Path(row, "pane", "location", "host"))
	keys := a.contextKeys(&target, ScopeMember, host).Bindings
	preferred := map[string]string{"talk": "enter", "copy": "y", "annotate": "a"}[verb]
	if preferred == "" {
		return nil
	}
	action := keys[preferred]
	if action == nil || action.Verb != verb {
		action = nil
		for _, event := range sortedEvents(keys) {
			if keys[event].Verb == verb {
				action = keys[event]
				break
			}
		}
	}
	if action == nil || admitWorkspaceAction(action, "member link") != nil {
		return nil
	}
	switch verb {
	case "annotate":
		if literal, ok := firstLiteral(action); ok && literal == "member" {
			return nil
		}
	case "copy":
		if len(action.Args) == 0 {
			return nil
		}
		if _, problem := action.Args[0].Fill(TemplateParameters{Row: row}); problem != "" {
			return nil
		}
	}
	return action
}

// memberLinkJump is the host action a mention's Jump runs, when the member
// is live and z is a host action.
func (a *boardApp) memberLinkJump(target OpsTarget) *Action {
	row := a.targetRow(target)
	host, hasHost := Str(Path(row, "pane", "location", "host"))
	if row == nil || Path(row, "presence") != "active" || !hasHost {
		return nil
	}
	if _, pane := Path(row, "pane").(*Object); !pane {
		return nil
	}
	action := a.contextKeys(&target, ScopeMember, host).Bindings[hostActionKey]
	if action == nil || admitWorkspaceAction(action, "member mention "+hostActionKey) != nil || (action.Verb != "jump" && action.Verb != "run") {
		return nil
	}
	if action.Verb == "run" {
		if _, problem := action.Argv(row); problem != "" {
			return nil
		}
	}
	return action
}

// openMemberMenu is a mention's menu: Message, Jump to host, Copy, Note to
// lead and Show in Agents.
func (a *boardApp) openMemberMenu(identity string, anchor tui.Rect) {
	target := a.memberLinkTarget(identity)
	if target == nil {
		a.say("This member is unavailable; refresh the board.")
		return
	}
	var entries []boardMenuEntry
	if a.memberLinkBinding(*target, "talk") != nil {
		entries = append(entries, boardMenuEntry{key: "t", label: "Message", id: "member-link:talk"})
	}
	if a.memberLinkJump(*target) != nil {
		entries = append(entries, boardMenuEntry{key: hostActionKey, label: "Jump to host", id: "member-link:jump"})
	}
	for _, each := range [][3]string{{"y", "Copy", "copy"}, {"a", "Note to lead", "annotate"}} {
		if a.memberLinkBinding(*target, each[2]) != nil {
			entries = append(entries, boardMenuEntry{key: each[0], label: each[1], id: "member-link:" + each[2]})
		}
	}
	entries = append(entries, boardMenuEntry{label: "Show in Agents", id: "member-link:show"})
	a.links.menuTarget = target
	a.menu = &boardMenu{title: a.references.agents[identity].name, entries: entries, anchor: &anchor}
}

// showInAgents selects target on the Agents tab, revealing it; the
// navigation is session-only.
func (a *boardApp) showInAgents(target OpsTarget) {
	a.rememberDraft()
	a.input, a.searching = nil, false
	a.workspace.Query = ""
	a.workspace.Visibility.Scope, a.workspace.Visibility.RevealHidden = nil, true
	a.tab, a.focus = TabAgents, 0
	a.revealWorkspaceTarget(target)
}

func (a *boardApp) revealWorkspaceTarget(target OpsTarget) {
	snapshot := a.snapshot()
	if snapshot == nil || !snapshot.Roster.contains(target) {
		return
	}
	if target.Kind == TargetMember && target.HasRoom {
		if a.workspace.Expanded == nil {
			a.workspace.Expanded = map[string]bool{}
		}
		a.workspace.Expanded[target.Room] = true
	} else if target.Kind == TargetMember {
		a.workspace.PoolExpanded = true
	}
	a.workspace.Selected = &target
	a.follow = true
}

// memberLinkChoice runs a mention menu entry on the target it was opened for.
func (a *boardApp) memberLinkChoice(id string) bool {
	verb, ok := strings.CutPrefix(id, "member-link:")
	if !ok {
		return false
	}
	target := a.links.menuTarget
	if target == nil || a.memberLinkTarget(target.Identity) == nil {
		a.say("This member action changed or became unavailable; reopen its menu.")
		return true
	}
	var action *Action
	switch verb {
	case "show":
		a.showInAgents(*target)
		return true
	case "jump":
		action = a.memberLinkJump(*target)
	default:
		action = a.memberLinkBinding(*target, verb)
	}
	if action == nil {
		a.say("This member action changed or became unavailable; reopen its menu.")
		return true
	}
	a.showInAgents(*target)
	a.perform(action)
	return true
}
