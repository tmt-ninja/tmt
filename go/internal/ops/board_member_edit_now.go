package ops

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Edit's target can change while the form is open: a turn begins a new session,
// somebody renames the member, another board saves. The form takes what is saved
// now and keeps what the person changed. Only a field that both changed is shown
// with both values; Save then writes the person's.

// editNow is the target of an Edit as the lane read it again.
type editNow struct {
	loaded  *launchLoaded
	agent   *inventoryAgent
	squad   string
	preset  *launchPreset
	problem string
	gone    bool
	err     *SquadError
}

// editChanged: a Save was refused before it wrote anything, because the target
// or the settings are not the ones that Edit read.
func editChanged(err *SquadError) bool {
	switch err.Code {
	case "SQUAD_EDIT_CONFLICT", "SQUAD_CONFIG_CHANGED", "ROOM_REVISION_CONFLICT":
		return true
	}
	return false
}

// renameRefused: Core or the squad store did not take the new name.
func renameRefused(err *SquadError) bool {
	switch err.Code {
	case "NAME_ALREADY_ACTIVE", "INVALID_NAME", "SQUAD_ALREADY_EXISTS", "ROOM_NAME_TAKEN":
		return true
	}
	return editChanged(err)
}

func readEditNow(core *Core, target editTarget) *editNow {
	now := &editNow{}
	if now.loaded, now.err = readLaunch(core); now.err != nil {
		return now
	}
	if target.squad != nil {
		squad, err := target.squad.current(core)
		switch {
		case err != nil && (err.Code == "ROOM_REVISION_CONFLICT" || err.Code == "ROOM_NOT_FOUND"):
			now.gone = true
		case err != nil:
			now.err = err
		default:
			now.squad = squad.Name
		}
		return now
	}
	listed, err := core.JSON("ls")
	if err != nil {
		now.err = err
		return now
	}
	document, _ := listed.(*Object)
	inventory := inventoryFromListed(document)
	if inventory.err != nil {
		now.err = editConflict(*inventory.err)
		return now
	}
	agent, known := inventory.agents[target.id]
	if !known {
		now.gone = true
		return now
	}
	now.agent = &agent
	now.preset, now.problem = readLaunchPreset(core, target.id)
	return now
}

// followEdit reads the target of the shown Edit again when the board shows that
// it is no longer the one the form holds.
func (a *boardApp) followEdit() {
	c := a.newMember
	if c == nil || c.edit == nil || !c.shown || c.stage != memberStageForm || c.loaded == nil || c.edit.reading ||
		c.edit.currentError(a) != "" || !a.editMoved(c.edit) {
		return
	}
	e := c.edit
	e.reading = true
	target := e.target
	a.submit("", func(core *Core) func(a *boardApp) {
		now := readEditNow(core, target)
		return func(a *boardApp) {
			a.finishMemberForm(c, func() {
				e.reading = false
				if c.stage == memberStageForm && now.err == nil && !now.gone {
					a.takeEditNow(now)
				}
			})
		}
	})
}

// editMoved compares the form's target with the board's last read.
func (a *boardApp) editMoved(e *memberEdit) bool {
	if room := e.target.squad; room != nil {
		return a.rosterSquad(room.id).Name != room.name
	}
	agent := a.references.agents[e.target.id]
	return agent.name != e.target.name || !reviewed(e.target.observation).sameRuntimeObservation(agent.parameters) ||
		!slices.Equal(a.memberSquads(e.target.id), e.target.memberships)
}

// memberSquads are the ids of the squads that the board shows the member in.
func (a *boardApp) memberSquads(id string) []string {
	var squads []string
	for _, squad := range a.snapshot().Roster.Squads {
		if contains(squad.Members, id) {
			squads = append(squads, squad.RoomID)
		}
	}
	return squads
}

// take makes now the saved value of a field. The person's own value stays; it is
// contested when the field, or what it depends on, was changed elsewhere too.
func (e *memberEdit) take(draft *memberDraft, slot memberSlot, now string, depends bool) {
	before, yours := e.initial[slot], draft.text(slot)
	e.initial[slot] = now
	switch {
	case yours == now:
		e.contested[slot] = false
	case yours == before:
		draft.fields[slot] = tui.NewEditor(now)
		e.contested[slot] = false
	case now != before || depends:
		e.contested[slot] = true
	}
}

// takeEditNow puts what is saved now under the draft of the front form.
func (a *boardApp) takeEditNow(now *editNow) {
	c := a.newMember
	e := c.edit
	draft := &c.draft
	if snapshot := a.snapshot(); snapshot != nil {
		draft.rooms = snapshotRooms(snapshot)
	}
	e.actor = a.view.meID
	if room := e.target.squad; room != nil {
		held := *room
		held.name = now.squad
		before, beforeErr := c.loaded.config.IdleAlert(room.name)
		after, afterErr := now.loaded.config.IdleAlert(held.name)
		if beforeErr == nil && afterErr == nil {
			if e.enabled == before.Enabled {
				e.enabled = after.Enabled
			}
			saved := idleThreshold(after.After)
			e.afterSaved = saved
			switch yours := e.after.String(); {
			case yours == saved:
				e.afterContested = false
			case yours == idleThreshold(before.After):
				e.after, e.afterContested = tui.NewEditor(saved), false
			case before.After != after.After:
				e.afterContested = true
			}
		}
		if preferences, err := now.loaded.config.WorkspacePreferences(); err == nil {
			if e.hidden == e.preferences.Hidden[room.id] {
				e.hidden = preferences.Hidden[room.id]
			}
			e.preferences = preferences
		}
		e.target.squad = &held
		e.take(draft, slotName, held.name, false)
		c.loaded = now.loaded
		return
	}
	e.target.name, e.target.observation = now.agent.name, now.agent.parameters
	e.preset, e.presetError = now.preset, now.problem
	e.take(draft, slotName, now.agent.name, false)
	tool := now.agent.lastTool()
	other := tool != e.initial[slotTool]
	e.take(draft, slotTool, tool, false)
	if e.goal == e.place() {
		e.goal = "" // It is there now.
	}
	model, effort := recordedLaunch(now.agent.parameters, now.preset)
	e.take(draft, slotModel, model, other)
	e.take(draft, slotEffort, effort, other)
	a.takeEditSquad(e, draft)
	c.loaded = now.loaded
}

// takeEditSquad follows the member into the squad that somebody moved it to.
func (a *boardApp) takeEditSquad(e *memberEdit, draft *memberDraft) {
	if a.snapshot() == nil {
		return
	}
	squads := a.memberSquads(e.target.id)
	if slices.Equal(squads, e.target.memberships) {
		return
	}
	var source *roomTarget
	if held := e.target.source; held != nil && contains(squads, held.id) {
		source = held
	} else if len(squads) == 1 {
		index := slices.IndexFunc(draft.rooms, func(room roomTarget) bool { return room.id == squads[0] })
		if index < 0 {
			return // Not read yet: a later refresh brings it.
		}
		room := draft.rooms[index]
		source = &room
	}
	name := ""
	if source != nil {
		name = source.name
	}
	e.target.memberships, e.target.source = squads, source
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && selected.Identity == e.target.id {
		e.target.selection = *selected
	}
	e.take(draft, slotSquad, name, false)
}

// saveKeeps says what Save does with a contested value, where the line has room.
const saveKeeps = " · Save keeps yours."

// contestedLines name each value that somebody else saved beside the person's.
func (e *memberEdit) contestedLines(draft *memberDraft) []string {
	var lines []string
	add := func(label, saved, yours string) {
		if saved == "" {
			saved = "none"
		}
		if yours == "" {
			yours = "none"
		}
		lines = append(lines, label+" · saved "+saved+" · yours "+yours)
	}
	for slot := range e.contested {
		if slot := memberSlot(slot); e.contested[slot] && draft.text(slot) != e.initial[slot] {
			add(slot.label(), e.initial[slot], draft.text(slot))
		}
	}
	if e.afterContested {
		add("After", e.afterSaved, e.after.String())
	}
	if last := len(lines) - 1; last >= 0 && clistyle.DisplayWidth(lines[last]+saveKeeps) <= 60 {
		lines[last] += saveKeeps
	}
	return lines
}

// saveOnNow answers a Save that found another state than the form's. With no
// field changed on both sides it goes on once by itself, unless it would restart
// the agent: what a restart does depends on the state, so the person sees it first.
func (a *boardApp) saveOnNow(refused *editPlan, now *editNow, err *SquadError) {
	c := a.newMember
	e := c.edit
	name := refused.target.targetName()
	say := func(text string) { c.notice = &text }
	a.refreshWanted = true
	if now.gone {
		say("Not saved: " + name + " no longer exists.")
		return
	}
	a.takeEditNow(now)
	plan, problem := e.plan(&c.draft, c.loaded)
	contested := len(e.contestedLines(&c.draft)) != 0
	switch {
	case problem != "":
		c.notice = nil // The form shows the problem itself.
	case plan.empty() && refused.runtime == nil:
		say("Nothing to save: " + name + " already has these values.")
	case !contested && e.retried:
		say("Not saved: " + err.Message)
	case !contested && refused.runtime == nil && plan.runtime == nil:
		e.retried, c.stage = true, memberStageLaunching
		a.applyMemberEdit(plan)
	default:
		say("Not saved: " + name + " changed meanwhile. Check the values, then save.")
	}
}
