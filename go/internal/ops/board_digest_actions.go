package ops

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

type digestAsk struct {
	room, squad, id, member string
	choose                  *labelChoose
}

func (ask digestAsk) grant(core *Core) (ManagementActor, string) {
	actor, err := managementActor(core, nil, digestRules)
	if err != nil && err.Message == noCallerIdentity {
		// Core names a person only where no agent started the board.
		return actor, "Digest is unchanged: an agent started this board, or TMT could not check who did. Open the board from your own terminal, or try again."
	}
	if err != nil {
		return actor, digestAdmission(err).Message
	}
	squad, err := ResolveSquad(core, &ask.squad)
	if err != nil {
		return actor, err.Message
	}
	if squad.RoomID != ask.room {
		return actor, "The squad changed. Choose a member again."
	}
	roster, err := managementAdmit(core, squad, actor, digestRules)
	if err != nil {
		return actor, digestAdmission(err).Message
	}
	for _, member := range roster {
		if member.ID == ask.id {
			return actor, ""
		}
	}
	return actor, "This member is no longer in the squad."
}

// Revalidate membership and the current actor on the worker lane. Only
// an argv from the displayed supplier action may reach Core.
func (ask digestAsk) apply(core *Core, actor ManagementActor, offer labelOffer) (string, bool) {
	current, problem := ask.grant(core)
	if problem != "" {
		return problem, false
	}
	if current.ID != actor.ID {
		return "The caller changed. Open Digest again.", false
	}
	argv, ok := ask.choose.argvFor(offer.value)
	if !ok {
		return "Invalid Digest value.", false
	}
	return changeDigest(core, argv, "Digest for "+ask.member+": "+offer.label+".")
}

func changeDigest(core *Core, argv []string, success string) (string, bool) {
	ok, err := core.Succeeds(argv)
	if err != nil {
		return err.Message + " Digest may have changed. Check before retrying.", false
	}
	if !ok {
		return "Digest did not accept the change.", false
	}
	return success, true
}

func (a *boardApp) writeDigest(run func(*Core) (string, bool)) {
	if a.digest.writing {
		return
	}
	a.digest.writing = true
	a.submit("Updating Digest…", func(core *Core) func(*boardApp) {
		result, ok := run(core)
		return func(a *boardApp) {
			a.digest.writing, a.digest.due = false, true
			a.notice = &boardNotice{text: result, failed: !ok}
		}
	})
}

func (a *boardApp) digestChoice(id string) *labelChoose {
	for _, source := range a.labels.sources {
		if source.name != "digest" || source.snapshot.stale {
			continue
		}
		for _, label := range source.snapshot.rows[id] {
			// A member change cannot target another identity or the global switch.
			if label.action != nil && slices.Equal(label.action.argv, []string{"digest", id, labelValueMarker}) {
				return label.action
			}
		}
	}
	return nil
}

func (a *boardApp) openDigest(target *OpsTarget) {
	if a.digest.writing || a.digest.opening {
		return
	}
	if target == nil || target.Kind != TargetMember || a.snapshot() == nil {
		a.say("Choose a member to manage Digest.")
		return
	}
	squad, ok := a.targetSquad(*target)
	member := a.snapshot().Roster.Members[target.Identity]
	if !ok || squad == "" || member == nil {
		a.say("Choose a squad membership before managing Digest.")
		return
	}
	ask := digestAsk{room: target.Room, squad: squad, id: target.Identity, member: member.Name}
	ask.choose = a.digestChoice(ask.id)
	if ask.choose == nil {
		a.say(member.Name + " has no current Digest choices.")
		return
	}
	selected := *target
	tab := a.tab
	a.digest.opening = true
	a.submit("Checking Digest access…", func(core *Core) func(*boardApp) {
		actor, problem := ask.grant(core)
		return func(a *boardApp) {
			a.digest.opening = false
			if problem != "" {
				a.notice = &boardNotice{text: problem, failed: true}
				return
			}
			current := a.workspace.Selected
			if a.tab != tab || a.modalOpen() || a.input != nil || a.searching || current == nil || *current != selected {
				return
			}
			a.notice = nil
			a.showDigestMenu(ask, actor)
		}
	})
}

type digestMenu struct {
	ask     digestAsk
	actor   ManagementActor
	choices boardMenu
	custom  *tui.Editor
	dialog  tui.Dialog
	state   tui.DialogState
	hits    tui.DialogHits
}

func (a *boardApp) showDigestMenu(ask digestAsk, actor ManagementActor) {
	m := &digestMenu{ask: ask, actor: actor}
	menu := &m.choices
	menu.title = ask.member + " digest"
	for i, offer := range ask.choose.options {
		label := sanitize(offer.label)
		if offer.value == ask.choose.current {
			menu.selected = i
			label += "  (current)"
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: label})
	}
	menu.entries = append(menu.entries, boardMenuEntry{label: "Custom…"})
	menu.surface = newMenuSurface(menu.title, menu.entries, false)
	menu.surface.state.list.Select(menuRowID(menu.selected))
	a.digest.menu, a.modal = m, true
}

func (a *boardApp) closeDigestMenu() { a.digest.menu = nil; a.modal = false }

func (a *boardApp) setDigestOffer(offer labelOffer) {
	m := a.digest.menu
	a.closeDigestMenu()
	a.writeDigest(func(core *Core) (string, bool) { return m.ask.apply(core, m.actor, offer) })
}

func (a *boardApp) digestMenuEvent(ev tui.Event) {
	m := a.digest.menu
	if m.custom != nil {
		a.digestCustomEvent(ev)
		return
	}
	menu := &m.choices
	state := menu.surface.state
	in := state.input(ev)
	if id, ok := state.list.Selected(); ok {
		for i := range menu.entries {
			if menuRowID(i) == id {
				menu.selected = i
				break
			}
		}
	}
	if in == nil || in.Kind != tui.PickerInputEvent {
		return
	}
	switch in.Event.Kind {
	case tui.PickerCancel:
		a.closeDigestMenu()
	case tui.PickerConfirm:
		for i, option := range m.ask.choose.options {
			if menuRowID(i) == in.Event.Value {
				a.setDigestOffer(option)
				return
			}
		}
		if in.Event.Value != menuRowID(len(menu.entries)-1) {
			return
		}
		editor := tui.NewEditor("")
		m.custom = &editor
		m.dialog = tui.Dialog{Kind: tui.DialogForm, Placement: tui.PlacementCenter, Title: menu.title, Buttons: []tui.Button{tui.PrimaryButton("Set"), tui.SecondaryButton("Cancel")}, Hints: "Esc cancel"}
		m.state = tui.NewDialogState([]tui.FieldKind{tui.FieldText}, m.dialog.Buttons)
	}
}

const digestCustomLimit = 128

// Empty means restore the default. After a rejected edit, neither that reset
// nor an old duration should run until the user edits the field again.
func (m *digestMenu) insertDuration(text string) {
	if text != "" {
		m.dialog.Buttons[0] = m.dialog.Buttons[0].WithEnabled(m.custom.Insert(text, digestCustomLimit))
	}
}

func (a *boardApp) digestCustomEvent(ev tui.Event) {
	m := a.digest.menu
	var in tui.DialogInput
	switch ev.Kind {
	case tui.EventKey:
		if m.state.Focus.Kind == tui.FocusField && ev.Key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) {
			in = tui.DialogInput{Kind: tui.DialogInputField, Key: ev.Key}
		} else {
			in = agentDialogKey(&m.state, m.dialog.Kind, ev.Key, []tui.FieldKind{tui.FieldText}, m.dialog.Buttons, -1)
		}
	case tui.EventMouse:
		in = m.state.Mouse(ev.Mouse, m.hits, m.dialog.Buttons)
		placePromptCursor(ev.Mouse, m.hits, m.custom)
	case tui.EventPaste:
		if m.state.Focus.Kind == tui.FocusField {
			m.insertDuration(pastedLine(ev.Paste))
		}
		return
	}
	switch in.Kind {
	case tui.DialogInputField:
		key := in.Key
		if key.Code.Kind == tui.KeyChar && key.Modifiers&^tui.KeyModShift == 0 && !isControl(key.Code.Char) {
			m.insertDuration(string(key.Code.Char))
			return
		}
		before := m.custom.String()
		m.custom.Key(key, ^uint16(0), digestCustomLimit)
		if m.custom.String() != before {
			m.dialog.Buttons[0] = m.dialog.Buttons[0].WithEnabled(true)
		}
	case tui.DialogInputChoose:
		if in.Index != 0 {
			a.closeDigestMenu()
			return
		}
		value := strings.TrimSpace(m.custom.String())
		if value == "" {
			value = "default"
		}
		a.setDigestOffer(labelOffer{value, value})
	case tui.DialogInputCancel:
		a.closeDigestMenu()
	}
}
