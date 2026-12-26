package ops

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Agent and squad Edit (board/new_member/edit): the New member field owner,
// frozen changed-only operations and one reviewed runtime relaunch.

// editRow is a painted Edit row.
type editRow struct {
	kind string // member, context, alert, after, hidden, more
	slot memberSlot
}

func editMember(slot memberSlot) editRow { return editRow{kind: "member", slot: slot} }

func (f editRow) label() string {
	switch f.kind {
	case "member":
		return f.slot.label()
	case "place":
		return "Runs in"
	case "context":
		return "Context"
	case "alert":
		return "Idle alert"
	case "after":
		return "After"
	case "more":
		return "More"
	}
	return "Hidden"
}

func (f editRow) text() bool {
	return f.kind == "after" || f.kind == "member" && f.slot == slotName
}

// launchPreset is the recorded public launch settings, never the launch
// environment or provider files.
type launchPreset struct {
	executable, model, effort *string
	associated                bool
	// remembered are the tools this member has a conversation with.
	remembered []string
}

// editTarget is the member or squad Edit opened on.
type editTarget struct {
	squad       *roomTarget
	selection   OpsTarget
	id, name    string
	observation *Object
	source      *roomTarget
	memberships []string
}

func (t *editTarget) selected() OpsTarget {
	if t.squad != nil {
		return squadTarget(t.squad.id)
	}
	return t.selection
}

func (t *editTarget) targetName() string {
	if t.squad != nil {
		return t.squad.name
	}
	return t.name
}

type memberEdit struct {
	target      editTarget
	rename      bool
	actor       *string
	initial     [memberFieldCount]string
	preset      *launchPreset
	presetError string
	preferences OpsPreferences
	enabled     bool
	after       tui.Editor
	hidden      bool
	more        bool
	// fresh starts a new conversation from the handoff notes.
	fresh bool
	placeEdit
	// failed is the member's operation when Edit opened.
	failed any
	dialog tui.DialogState
	// heading is the title of a result without an edit.
	heading string
	// contested are the fields that the person edits and that were changed
	// elsewhere since; initial holds what is saved now.
	contested [memberFieldCount]bool
	// afterContested is the same for a squad's After.
	afterContested bool
	afterSaved     string
	// reading is set while the target is read again, and retried once a Save
	// went on by itself after such a read.
	reading, retried bool
	// hits are the form geometry the last paint drew.
	hits tui.DialogHits
}

// editPlan is the frozen changed-only work a Save runs.
type editPlan struct {
	target     editTarget
	rename     *string
	membership *workspaceOperation
	runtime    *restartRequest
	alert      *struct {
		enabled bool
		after   string
	}
	hiddenAfter *bool
	// held is what keeps the restart from the terminal until the person says yes.
	held *terminalCheck
}

func (p *editPlan) empty() bool {
	return p.rename == nil && p.membership == nil && p.runtime == nil && p.alert == nil && p.hiddenAfter == nil
}

func (p *editPlan) onlyRename() bool {
	return p.rename != nil && p.membership == nil && p.runtime == nil && p.alert == nil && p.hiddenAfter == nil
}

// lines are the commands that a squad's plan runs.
func (p *editPlan) lines(executable string) []string {
	var lines []string
	line := func(words ...string) string { return ShellLine(append([]string{executable}, words...)) }
	name := p.target.targetName()
	if p.rename != nil {
		lines = append(lines, line("ops", "sq", "rename", name, *p.rename))
	}
	current := name
	if p.rename != nil {
		current = *p.rename
	}
	if p.alert != nil {
		enabled := "false"
		if p.alert.enabled {
			enabled = "true"
		}
		lines = append(lines, line("ops", "sq", "config", "set", "idle_alert.after", p.alert.after, "--squad", current),
			line("ops", "sq", "config", "set", "idle_alert.enabled", enabled, "--squad", current))
	}
	if p.hiddenAfter != nil {
		verb := "Show"
		if *p.hiddenAfter {
			verb = "Hide"
		}
		lines = append(lines, verb+" squad · "+current)
	}
	if len(lines) == 0 {
		lines = append(lines, "nothing changed yet")
	}
	return lines
}

func validEditText(value, what string) string {
	if value == "" || strings.HasPrefix(value, "-") || strings.TrimSpace(value) != value || strings.IndexFunc(value, isControl) >= 0 {
		return what + " needs a value without outer spaces, controls or a leading '-'."
	}
	return ""
}

func (e *memberEdit) plan(draft *memberDraft, loaded *launchLoaded) (*editPlan, string) {
	name := draft.text(slotName)
	if problem := validEditText(name, "Name"); problem != "" {
		return nil, problem
	}
	if utf8.RuneCountInString(name) > 64 {
		return nil, "Name is limited to 64 characters."
	}
	plan := &editPlan{target: e.target}
	if name != e.target.targetName() {
		plan.rename = &name
	}
	if room := e.target.squad; room != nil {
		if !validSquadName(name) {
			return nil, squadNameRule(name)
		}
		original, err := loaded.config.IdleAlert(room.name)
		if err != nil {
			return nil, err.Message
		}
		after := e.after.String()
		validated, err := loaded.config.PreviewSetting(&room.name, "idle_alert.after", after)
		if err != nil {
			return nil, "After must be 5m–24h in whole s/m/h units, such as 30m."
		}
		setting, err := validated.IdleAlert(room.name)
		if err != nil {
			return nil, err.Message
		}
		if e.enabled != original.Enabled || setting.After != original.After {
			plan.alert = &struct {
				enabled bool
				after   string
			}{e.enabled, after}
		}
		if e.hidden != e.preferences.Hidden[room.id] {
			if e.hidden && len(e.preferences.Hidden) >= 1024 {
				return nil, "Hidden squad limit reached (1024); show a squad first."
			}
			hidden := e.hidden
			plan.hiddenAfter = &hidden
		}
		return plan, ""
	}
	t := &e.target
	destination, initial := draft.text(slotSquad), ""
	if t.source != nil {
		initial = t.source.name
	}
	if destination != initial {
		if destination == "" {
			if len(t.memberships) != 1 {
				return nil, "Common pool is offered only for a single membership."
			}
			if t.source == nil {
				return nil, "The selected membership is unavailable."
			}
			plan.membership = &workspaceOperation{kind: "remove", room: t.source, member: &t.id}
		} else {
			var room *roomTarget
			for index := range draft.rooms {
				if draft.rooms[index].name == destination {
					room = &draft.rooms[index]
				}
			}
			if room == nil {
				return nil, "Choose an observed squad; Edit does not create squads."
			}
			if t.source != nil || !contains(t.memberships, room.id) {
				plan.membership = &workspaceOperation{kind: "assign", source: t.source, room: room, member: &t.id, moveMember: t.source != nil}
			}
		}
	}
	if request, problem := e.move(draft); request != nil || problem != "" {
		plan.runtime = request
		return plan, problem
	}
	tool, model, effort := draft.text(slotTool), draft.text(slotModel), draft.text(slotEffort)
	toolChanged := tool != e.initial[slotTool]
	modelChanged := model != e.initial[slotModel] && model != ""
	effortChanged := effort != e.initial[slotEffort] && effort != ""
	if !toolChanged && !modelChanged && !effortChanged && !e.fresh {
		return plan, ""
	}
	if problem := validEditText(tool, "AI tool"); problem != "" {
		return nil, problem
	}
	if _, offered := loaded.choices[tool]; toolChanged && !offered && !contains(draft.tools, tool) {
		return nil, "Choose an AI tool from the public or observed choices."
	}
	if modelChanged {
		if problem := validEditText(model, "Model"); problem != "" {
			return nil, problem
		}
	}
	if effortChanged && !contains(draft.efforts(loaded), effort) {
		return nil, "Choose an effort offered by this AI tool."
	}
	if conflict := readMemberConflict(e.target.observation); conflict != nil {
		return nil, conflict.refusal()
	}
	request := e.restart(tool)
	if toolChanged || modelChanged {
		request.model = model
	}
	if toolChanged || effortChanged {
		request.effort = effort
	}
	plan.runtime = request
	return plan, ""
}

// restart is the member's restart with nothing else changed.
func (e *memberEdit) restart(tool string) *restartRequest {
	return &restartRequest{identity: e.target.id, driver: tool, fresh: e.fresh, whenIdle: true}
}

// restartable: a known agent can restart as it is.
func (e *memberEdit) restartable(c *newMemberForm) bool {
	tool := e.initial[slotTool]
	return e.target.squad == nil && readMemberConflict(e.target.observation) == nil && c.loaded != nil && tool != "" && tool != plainTool && len(c.loaded.choices[tool].efforts)+len(c.loaded.choices[tool].models) > 0
}

// settle: the member's own tool has its recorded model and effort again, and
// a tool without a conversation has nothing to choose.
func (e *memberEdit) settle(draft *memberDraft) {
	if len(e.contexts(draft.text(slotTool))) == 1 {
		e.fresh = false
	}
	if e.target.squad != nil || draft.text(slotTool) != e.initial[slotTool] {
		return
	}
	for _, slot := range []memberSlot{slotModel, slotEffort} {
		if draft.text(slot) == "" {
			draft.set(slot, e.initial[slot])
		}
	}
}

// contexts are what the conversation can do with the chosen tool: continue,
// or start new from notes. A tool without a conversation can only start new.
func (e *memberEdit) contexts(tool string) []string {
	const fresh = "new conversation, from handoff notes"
	switch {
	case tool == e.initial[slotTool]:
		return []string{"continue this conversation", fresh}
	case e.preset != nil && contains(e.preset.remembered, tool):
		return []string{"continue its last " + tool + " conversation", fresh}
	}
	return []string{fresh}
}

// unset is what a tool runs with when neither model nor effort is chosen.
func (e *memberEdit) unset(tool string) string {
	if len(e.contexts(tool)) > 1 && !e.fresh {
		return "as in that conversation"
	}
	return tool + " default"
}

func (e *memberEdit) context(tool string) string {
	contexts := e.contexts(tool)
	if e.fresh {
		return contexts[len(contexts)-1]
	}
	return contexts[0]
}

func (e *memberEdit) cycleContext(draft *memberDraft) {
	e.fresh = !e.fresh && len(e.contexts(draft.text(slotTool))) > 1
}

// unchanged reports a form whose values are still the ones it opened with.
func (e *memberEdit) unchanged(c *newMemberForm) bool {
	if c.loaded == nil {
		return true
	}
	plan, problem := e.plan(&c.draft, c.loaded)
	return problem == "" && plan.empty()
}

// next says in order what Save does; nothing runs before it.
func (e *memberEdit) next(plan *editPlan) []string {
	var steps []string
	if plan.rename != nil {
		steps = append(steps, "the name becomes "+*plan.rename)
	}
	if op := plan.membership; op != nil {
		if op.kind == "assign" {
			steps = append(steps, "it joins "+op.room.name)
			if op.moveMember && op.source != nil {
				steps = append(steps, "its timers in "+op.source.name+" pause and stay there")
			}
		} else {
			steps = append(steps, "it leaves "+op.room.name+"; its conversation and other squads stay")
		}
	}
	if plan.runtime == nil {
		return append(numbered(steps), "Nothing restarts.")
	}
	if plan.runtime.host != "" {
		return e.nextMove(steps, plan.runtime.host)
	}
	row := e.target.observation
	old, tool := e.initial[slotTool], plan.runtime.driver
	running := Path(row, "runningDriver") != nil
	other := tool != old
	fresh := e.fresh || other && len(e.contexts(tool)) == 1
	if running && inTurn(row) {
		steps = append(steps, "waits until this turn ends")
	}
	if running && (other || e.fresh) {
		steps = append(steps, old+" writes a handoff into its notes")
	}
	place := "in the same pane"
	switch {
	case Path(row, "location", "host") == builtInHost:
		place = "in the same terminal"
	case !running:
		place = "in a new window"
	}
	ending := " and continues this conversation"
	switch {
	case fresh && running:
		ending = " and reads it"
	case fresh:
		ending = " from its notes"
	case other:
		ending = " and continues its last conversation"
	}
	steps = append(steps, tool+" starts "+place+ending)
	return append(numbered(steps), "Name, squad, notes and open requests stay.")
}

// inTurn: the listed member is in a turn, so its restart waits for the end.
func inTurn(listed *Object) bool {
	state := Path(listed, "session", "activity", "state")
	return state == "working" || state == "waiting"
}

func numbered(steps []string) []string {
	lines := []string{"Next"}
	for index, step := range steps {
		lines = append(lines, strconv.Itoa(index+1)+" "+step)
	}
	return lines
}

// changedFrom is the value a changed field had when Edit opened.
func (e *memberEdit) changedFrom(draft *memberDraft, field editRow) string {
	if field.kind != "member" || !field.slot.listed() || draft.text(field.slot) == e.initial[field.slot] {
		return ""
	}
	return e.initial[field.slot]
}

func (e *memberEdit) fields(draft *memberDraft, loaded *launchLoaded) []editRow {
	if e.target.squad != nil {
		if loaded == nil {
			return []editRow{editMember(slotName)}
		}
		return []editRow{editMember(slotName), {kind: "alert"}, {kind: "after"}, {kind: "hidden"}}
	}
	fields := []editRow{editMember(slotName), editMember(slotTool), editMember(slotModel)}
	if loaded != nil && len(draft.efforts(loaded)) > 0 {
		fields = append(fields, editMember(slotEffort))
	}
	if loaded != nil && draft.text(slotTool) != "" {
		fields = append(fields, editRow{kind: "context"})
	}
	if e.offersPlace(loaded) {
		fields = append(fields, editRow{kind: "place"})
	}
	return append(fields, editMember(slotSquad), editRow{kind: "more"})
}

func (e *memberEdit) title() string {
	if e.heading != "" {
		return e.heading
	}
	if e.target.squad != nil {
		return "Edit squad · " + e.target.targetName()
	}
	return "Edit agent · " + e.target.targetName()
}

// choices: Edit keeps an agent an agent, and offers only the squads a
// selected membership may move to.
func (e *memberEdit) choices(c *newMemberForm, slot memberSlot) []memberChoice {
	if c.loaded == nil {
		return nil
	}
	var choices []memberChoice
	for _, choice := range c.draft.choices(slot, c.loaded) {
		if choice.value != nil && *choice.value == plainTool {
			continue
		}
		choices = append(choices, choice)
	}
	if slot == slotSquad {
		common := e.target.squad == nil && len(e.target.memberships) <= 1
		var kept []memberChoice
		for _, choice := range choices {
			if choice.value == nil || *choice.value == "" && !common {
				continue
			}
			if e.target.squad == nil && e.target.source == nil {
				member := false
				for _, room := range c.draft.rooms {
					if room.name == *choice.value && contains(e.target.memberships, room.id) {
						member = true
					}
				}
				if member {
					continue
				}
			}
			kept = append(kept, choice)
		}
		choices = kept
	}
	if slot == slotModel || slot == slotEffort {
		same := c.draft.text(slotTool) == e.initial[slotTool]
		for index := range choices {
			if choices[index].value == nil || *choices[index].value != "" {
				continue
			}
			if same {
				choices[index] = choiceNamed("keep current", e.initial[slot])
			} else {
				choices[index].label = e.unset(c.draft.text(slotTool))
			}
		}
		seen := map[string]bool{}
		var kept []memberChoice
		for _, choice := range choices {
			if choice.value != nil {
				if seen[*choice.value] {
					continue
				}
				seen[*choice.value] = true
			}
			kept = append(kept, choice)
		}
		choices = kept
	}
	return choices
}

func (e *memberEdit) renameOnEnter(c *newMemberForm, current bool) bool {
	if !current || c.stage != memberStageForm || !e.rename || e.dialog.Focus != (tui.Focus{Kind: tui.FocusField}) || c.loaded == nil {
		return false
	}
	plan, problem := e.plan(&c.draft, c.loaded)
	return problem == "" && plan.onlyRename()
}

func (e *memberEdit) hints(c *newMemberForm, current bool) string {
	if e.renameOnEnter(c, current) {
		return "⏎ rename · Tab move · ←→ change · Esc cancel"
	}
	return "Tab / ↑↓ move · ←→ change · Esc cancel"
}

func (e *memberEdit) buttons(c *newMemberForm, current bool) []tui.Button {
	if c.stage == memberStageResult {
		return []tui.Button{tui.PrimaryButton("Close")}
	}
	var plan *editPlan
	if c.loaded != nil {
		plan, _ = e.plan(&c.draft, c.loaded)
	}
	var buttons []tui.Button
	if current {
		label, ready := "Save", plan != nil && !plan.empty()
		switch {
		case plan != nil && plan.runtime != nil:
			label = "Save and restart"
		case plan != nil && plan.empty() && e.restartable(c):
			label, ready = "Restart", true
		}
		buttons = append(buttons, tui.PrimaryButton(label).WithEnabled(ready && c.stage == memberStageForm))
	}
	if (c.reopened || !current) && c.stage == memberStageForm {
		buttons = append(buttons, tui.SecondaryButton("Discard"))
	}
	return append(buttons, tui.SecondaryButton("Cancel"))
}

// currentError: why nothing can be saved now. What only changed is no reason:
// followEdit takes it.
func (e *memberEdit) currentError(a *boardApp) string {
	name := e.target.targetName()
	unread := name + " cannot be read now. Draft kept; Save comes back when it can."
	snapshot := a.snapshot()
	if snapshot == nil || a.references.err != nil {
		return unread
	}
	gone := name + " no longer exists, so nothing can be saved."
	if room := e.target.squad; room != nil {
		squad := a.rosterSquad(room.id)
		switch {
		case squad != nil && squad.Observation == ObservationComplete:
			return ""
		case squad != nil || snapshot.Roster.Observation != ObservationComplete:
			return unread
		}
		return gone
	}
	if _, listed := a.references.agents[e.target.id]; !listed {
		return gone
	}
	return ""
}

// editsSelected: the selected row is target, or the row target moved to.
func (a *boardApp) editsSelected(target *editTarget) bool {
	selected := a.workspace.Selected
	if selected == nil || a.snapshot() == nil {
		return false
	}
	if *selected == target.selected() {
		return true
	}
	_, listed := a.snapshot().Rows[target.selected()]
	return !listed && target.squad == nil && selected.Kind == TargetMember && selected.Identity == target.id
}

// dropGoneEdits drops the kept Edits whose agent or squad no longer exists:
// no row could open them again.
func (a *boardApp) dropGoneEdits() {
	snapshot := a.snapshot()
	if snapshot == nil || snapshot.Roster.Observation != ObservationComplete || !snapshot.Roster.MembershipComplete || a.references.err != nil {
		return
	}
	gone := func(c *newMemberForm) bool {
		if c == nil || c.edit == nil || c.shown || c.stage != memberStageForm {
			return false
		}
		if room := c.edit.target.squad; room != nil {
			return a.rosterSquad(room.id) == nil
		}
		_, listed := snapshot.Roster.Members[c.edit.target.id]
		_, known := a.references.agents[c.edit.target.id]
		return !listed && !known
	}
	drop := func(c *newMemberForm) {
		a.say("Dropped the kept Edit of " + singleLine(c.edit.target.targetName()) + ": it no longer exists.")
	}
	if gone(a.newMember) {
		drop(a.newMember)
		a.newMember = nil
	}
	a.keptMembers = slices.DeleteFunc(a.keptMembers, func(c *newMemberForm) bool {
		if !gone(c) {
			return false
		}
		drop(c)
		return true
	})
}

// editRetryFor is how long an Edit waits for the read that it asked for.
const editRetryFor = 15_000

// readForEdit reads the board again when what Edit needs is not known, and then
// opens it by itself. Only when that read does not bring it either is there
// something to say.
func (a *boardApp) readForEdit(what string) {
	if a.editAgain.trying {
		a.say(what + " could not be read twice in a row. Edit did not open; try again in a moment.")
		return
	}
	wanted := *a.workspace.Selected
	a.editAgain.target, a.editAgain.untilMS = &wanted, a.nowMS+editRetryFor
	a.refreshWanted = true
	a.say(what + " is read again; Edit opens then.")
}

// reopenEdit opens the Edit that waited for a read, unless the person went on.
func (a *boardApp) reopenEdit() {
	wanted := a.editAgain.target
	a.editAgain.target = nil
	if wanted == nil || a.nowMS > a.editAgain.untilMS || a.workspace.Selected == nil || *a.workspace.Selected != *wanted || a.modalOpen() || a.searching {
		return
	}
	a.notice, a.editAgain.trying = nil, true
	a.openMemberEdit()
	a.editAgain.trying = false
}

// openMemberEdit opens Edit on the selected member or squad.
func (a *boardApp) openMemberEdit() {
	if a.tab != TabAgents || !a.selectionVisible() {
		a.say("Select a visible agent or squad to edit.")
		return
	}
	if a.readRestartRefusal() {
		return
	}
	if a.takeMemberForm(func(c *newMemberForm) bool { return c.edit != nil && a.editsSelected(&c.edit.target) }) {
		c := a.newMember
		c.edit.rename = false
		c.shown, c.reopened = true, c.stage == memberStageForm
		a.followEdit()
		return
	}
	draft := a.newMemberDraft(a.loginShell())
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	var target editTarget
	selected := a.workspace.Selected
	switch {
	case selected != nil && selected.Kind == TargetMember:
		agent, ok := a.references.agents[selected.Identity]
		if !ok || a.references.err != nil {
			a.readForEdit("This agent")
			return
		}
		memberships := a.memberSquads(selected.Identity)
		var sourceID *string
		switch {
		case selected.HasRoom:
			sourceID = &selected.Room
		case len(memberships) == 1:
			sourceID = &memberships[0]
		}
		var source *roomTarget
		if sourceID != nil {
			for index := range draft.rooms {
				if draft.rooms[index].id == *sourceID {
					room := draft.rooms[index]
					source = &room
				}
			}
			if source == nil {
				a.readForEdit("Its squad")
				return
			}
		}
		text := func(path ...string) string { value, _ := Str(Path(agent.parameters, path...)); return value }
		draft.set(slotName, agent.name)
		draft.set(slotTool, agent.lastTool())
		draft.set(slotModel, text("resume", "model"))
		draft.set(slotHost, text("location", "host"))
		draft.set(slotSession, text("location", "session"))
		squadName := ""
		if source != nil {
			squadName = source.name
		}
		draft.set(slotSquad, squadName)
		target = editTarget{selection: *selected, id: selected.Identity, name: agent.name, observation: agent.parameters, source: source, memberships: memberships}
	case selected != nil && selected.Kind == TargetSquad:
		var room *roomTarget
		for index := range draft.rooms {
			if draft.rooms[index].id == selected.Room {
				found := draft.rooms[index]
				room = &found
			}
		}
		if room == nil {
			a.readForEdit("This squad")
			return
		}
		draft.set(slotName, room.name)
		target = editTarget{squad: room}
	default:
		a.say("Common pool is not an editable squad. Select an agent or squad.")
		return
	}
	edit := &memberEdit{target: target, actor: a.view.meID, presetError: "Loading recorded launch settings…",
		preferences: snapshot.Preferences, after: tui.NewEditor("30m"),
		dialog: tui.NewDialogState([]tui.FieldKind{tui.FieldText}, []tui.Button{tui.PrimaryButton("Cancel")})}
	if target.squad == nil {
		edit.failed = Path(a.references.agents[target.id].parameters, "operation")
		edit.asks = len(a.openForms(snapshot, target.id)) > 0 || a.menuOf(target.id) != nil
	}
	edit.hidden = target.squad != nil && snapshot.Preferences.Hidden[target.squad.id]
	for index := range edit.initial {
		edit.initial[index] = draft.fields[index].String()
	}
	if a.startMemberForm(destinationMember) {
		a.newMember.draft, a.newMember.edit = draft, edit
		a.loadMemberForm()
	}
}

// loadEditPreset takes the recorded launch settings read with the templates.
func (c *newMemberForm) loadEditPreset(preset *launchPreset, problem string) {
	e := c.edit
	if e == nil {
		return
	}
	switch {
	case preset != nil && preset.associated:
		model, effort := recordedLaunch(e.target.observation, preset)
		c.draft.set(slotModel, model)
		e.initial[slotModel] = c.draft.text(slotModel)
		c.draft.set(slotEffort, effort)
		e.initial[slotEffort] = c.draft.text(slotEffort)
	case preset == nil:
		text := "Recorded runtime settings unavailable: " + problem + ". Name and Squad remain editable."
		c.notice = &text
	}
	e.preset, e.presetError = preset, problem
	e.repeat(&c.draft)
}

// recordedLaunch is the model and effort that the member runs with.
func recordedLaunch(observation *Object, preset *launchPreset) (model, effort string) {
	model, known := Str(Path(observation, "resume", "model"))
	if preset != nil && preset.associated {
		if !known && preset.model != nil {
			model = *preset.model
		}
		if preset.effort != nil {
			effort = *preset.effort
		}
	}
	return model, effort
}

// repeat asks again for what a failed restart was to change.
func (e *memberEdit) repeat(draft *memberDraft) {
	o := readMemberOperation(Obj("operation", e.failed))
	if o == nil || o.state != "failed" || o.kind != "restart" {
		return
	}
	if o.fromHost != "" {
		e.goal = o.host
		return
	}
	draft.set(slotTool, o.driver)
	if o.model != "" {
		draft.set(slotModel, o.model)
	}
	if o.effort != "" {
		draft.set(slotEffort, o.effort)
	}
	e.fresh = o.fresh
	e.settle(draft)
}

func (c *newMemberForm) loadEditDefaults() {
	e := c.edit
	if e == nil || e.target.squad == nil || c.loaded == nil {
		return
	}
	room := e.target.squad
	alert, err := c.loaded.config.IdleAlert(room.name)
	if err != nil {
		return
	}
	if preferences, err := c.loaded.config.WorkspacePreferences(); err == nil {
		e.hidden, e.preferences = preferences.Hidden[room.id], preferences
	}
	e.enabled, e.after = alert.Enabled, tui.NewEditor(idleThreshold(alert.After))
}

// finishedMemberEditLoad is Outcome::EditLoaded, then Loaded.
func (a *boardApp) finishedMemberEditLoad(loaded *launchLoaded, preset *launchPreset, problem string) {
	if c := a.newMember; c != nil && c.edit != nil {
		c.loadEditPreset(preset, problem)
	}
	a.finishedNewMemberLoad(loaded, nil)
}

var afterPresets = []string{"15m", "30m", "1h", "2h"}

func afterChoices() []memberChoice {
	var choices []memberChoice
	for _, value := range afterPresets {
		choices = append(choices, choiceOf(value))
	}
	return append(choices, choiceFree("Type a duration…"))
}

func (c *newMemberForm) openAfterList() {
	if c.loaded == nil || c.edit == nil {
		return
	}
	row := 0
	for index, value := range afterPresets {
		if value == c.edit.after.String() {
			row = index
		}
	}
	c.list = &memberList{after: true, row: row}
}

func (a *boardApp) renderMemberEdit(buffer *tui.Buffer, body tui.Rect) {
	c := a.newMember
	e := c.edit
	look := a.look
	c.readable = false
	minimum := tui.Dialog{Title: e.title(), Kind: tui.DialogForm, Placement: tui.PlacementCenter, Buttons: []tui.Button{tui.PrimaryButton("Cancel")}}.Areas(body, [2]uint16{100, 30}, false)
	if body.Width < 34 || minimum.Content.Height < 3 {
		dialog := tui.Dialog{Title: e.title(), Kind: tui.DialogReadOnly, Placement: tui.PlacementCenter}
		areas := dialog.Areas(body, [2]uint16{100, 4}, false)
		e.hits = dialog.Paint(areas, &e.dialog, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
		a.frameDialogCard(buffer, areas, false)
		if f := e.dialog.Focus; f.Kind == tui.FocusButtons && f.Index < len(dialog.Buttons) && dialog.Buttons[f.Index].IsEnabled() {
			a.focusButton(buffer, e.hits, f.Index, clistyle.RoleAccent)
		}
		a.inputBand = &areas.Outer
		note := areas.Content
		if note.IsEmpty() {
			note = areas.Position
		}
		tui.PaintLeft(buffer, note, tui.StyledLine("Enlarge to edit · Esc keep", look.role(clistyle.RoleMuted)))
		return
	}
	if c.list != nil {
		a.renderEditList(buffer, body)
		return
	}
	fields := e.fields(&c.draft, c.loaded)
	targetError := ""
	if c.stage == memberStageForm {
		targetError = e.currentError(a)
	}
	current := targetError == ""
	hints := ""
	if c.stage == memberStageForm {
		hints = e.hints(c, current)
	}
	dialog := tui.Dialog{Title: e.title(), Kind: tui.DialogForm, Placement: tui.PlacementCenter, Hints: hints, Buttons: e.buttons(c, current)}
	var plan *editPlan
	problem := ""
	if c.loaded != nil {
		plan, problem = e.plan(&c.draft, c.loaded)
	}
	hasRuns := current && c.stage == memberStageForm && plan != nil && !plan.empty() && plan.target.squad != nil
	var preview []string
	switch {
	case !current:
	case c.stage == memberStageResult:
		preview = strings.Split(c.result, "\n")
	case c.stage == memberStageLaunching:
		preview = []string{"⠋ Saving the reviewed changes…", "Closing this form keeps the operation running."}
	case c.loaded == nil:
		preview = []string{"⠋ Loading edit settings…"}
	case problem != "":
		preview = []string{"✕ " + problem}
	case e.placeRefusal(fields) != nil:
		preview = e.placeRefusal(fields)
	case !plan.empty() && plan.target.squad == nil:
		preview = e.next(plan)
	case !plan.empty():
		preview = plan.lines(c.loaded.displayExecutable)
	}
	notice := targetError
	if notice == "" && c.notice != nil {
		notice = *c.notice
	}
	values := 0
	for _, field := range fields {
		switch field.kind {
		case "member":
			values = max(values, 10+max(clistyle.DisplayWidth(c.draft.text(field.slot)), 22)+2)
			if old := e.changedFrom(&c.draft, field); old != "" {
				values = max(values, 10+clistyle.DisplayWidth(old)+3+max(clistyle.DisplayWidth(c.draft.text(field.slot)), 20)+2)
			}
		case "context", "more", "place":
			values = max(values, 52)
		default:
			values = max(values, 34)
		}
	}
	notes := max(60, int(dialog.FooterWidth()))
	for _, line := range preview {
		notes = max(notes, clistyle.DisplayWidth(line))
	}
	contested := e.contestedLines(&c.draft)
	if !current || c.stage != memberStageForm {
		contested = nil
	}
	for _, line := range append(contested, notice) {
		notes = max(notes, clistyle.DisplayWidth(line))
	}
	wide := formDialogWidth(max(values, notes))
	probe := dialog.Areas(body, [2]uint16{wide, 30}, false)
	width := int(probe.Content.Width)
	var lines []string
	var fieldRows []int
	if c.stage == memberStageForm {
		for range fields {
			fieldRows = append(fieldRows, len(lines))
			lines = append(lines, "")
		}
		if t := &e.target; t.squad == nil {
			if len(t.memberships) > 1 {
				var names []string
				for _, id := range t.memberships {
					if t.source != nil && t.source.id == id {
						continue
					}
					name := "unavailable squad (" + id + ")"
					for _, room := range c.draft.rooms {
						if room.id == id {
							name = room.name
						}
					}
					names = append(names, name)
				}
				lead := "Existing"
				if t.source != nil {
					lead = "Other"
				}
				lines = append(lines, noteWrap(lead+" squads stay · "+strings.Join(names, ", "), width)...)
			}
		}
		if e.more && e.target.squad == nil {
			last, ok := Str(Path(e.target.observation, "resume", "observedModel", "model"))
			if !ok {
				last = "unknown"
			}
			lines = append(lines, noteWrap("Last observed model: "+last, width)...)
		}
		if hasRuns || len(preview) > 0 || notice != "" || len(contested) > 0 || c.reopened {
			lines = append(lines, "")
		}
		if hasRuns {
			lines = append(lines, "Runs")
		}
	}
	if notice != "" {
		lines = append(lines, noteWrap(sanitize(notice), width)...)
	}
	for _, line := range contested {
		lines = append(lines, noteWrap(sanitize(line), width)...)
	}
	for _, line := range preview {
		lines = append(lines, noteWrap(sanitize(line), width)...)
	}
	if c.reopened && c.stage == memberStageForm {
		lines = append(lines, noteWrap("Kept draft · Discard starts a fresh review", width)...)
	}
	areas := dialog.Areas(body, [2]uint16{wide, uint16(min(len(lines)+4, 0xffff))}, false)
	e.hits = dialog.Paint(areas, &e.dialog, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	a.inputBand = &areas.Outer
	var selected *tui.LineRange
	if c.stage == memberStageForm {
		if e.dialog.Focus.Kind == tui.FocusField {
			if index := e.dialog.Focus.Index; index < len(fieldRows) {
				selected = &tui.LineRange{Start: fieldRows[index], End: fieldRows[index] + 1}
			}
		} else if len(lines) > 0 {
			selected = &tui.LineRange{Start: len(lines) - 1, End: len(lines)}
		}
	}
	content := areas.Content
	c.scroll.Update(content, len(lines), selected)
	offset := c.scroll.Offset()
	for i := offset; i < len(lines) && i < offset+int(content.Height); i++ {
		tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(i-offset), content.Width, 1), tui.StyledLine(sanitize(lines[i]), look.role(clistyle.RoleMuted)))
	}
	labelWidth := uint16(10)
	for _, field := range fields {
		labelWidth = max(labelWidth, uint16(utf8.RuneCountInString(field.label())+2))
	}
	selection := func(focused bool, role clistyle.Role) tui.Style {
		if focused {
			return look.focusStyle()
		}
		return look.role(role)
	}
	for i, field := range fields {
		if c.stage != memberStageForm || fieldRows[i] < offset || fieldRows[i] >= offset+int(content.Height) {
			e.hits.Fields = append(e.hits.Fields, tui.Rect{})
			continue
		}
		area := tui.NewRect(content.X, content.Y+uint16(fieldRows[i]-offset), content.Width, 1)
		value := tui.NewRect(area.X+labelWidth, area.Y, satSub16(area.Width, labelWidth), 1)
		e.hits.Fields = append(e.hits.Fields, value)
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y, min(labelWidth, area.Width), 1), tui.StyledLine(field.label(), look.role(clistyle.RoleMuted)))
		focused := e.dialog.Focus == tui.Focus{Kind: tui.FocusField, Index: i}
		if focused {
			a.formFocus(buffer, area, value)
		}
		text := ""
		switch field.kind {
		case "member":
			shown, ok := c.draft.shown(field.slot)
			switch {
			case field.slot == slotSquad && c.draft.text(slotSquad) == "" && e.target.squad == nil && e.target.source == nil && len(e.target.memberships) > 0:
				text = "add to a squad"
			case ok:
				text = shown
			case field.slot == slotName:
				text = "agent name"
			case (field.slot == slotModel || field.slot == slotEffort) && c.draft.text(slotTool) != e.initial[slotTool]:
				text = e.unset(c.draft.text(slotTool))
			default:
				text = "keep current / unknown"
			}
		case "alert":
			text = map[bool]string{true: "On", false: "Off"}[e.enabled]
		case "after":
			text = e.after.String()
		case "hidden":
			text = map[bool]string{true: "On", false: "Off"}[e.hidden]
		case "context":
			text = e.context(c.draft.text(slotTool))
		case "place":
			text = e.placeText()
			if e.goal != "" {
				tui.PaintLeft(buffer, value, tui.Line{Spans: []tui.Span{tui.StyledSpan(placeWord(e.place())+" → ", look.role(clistyle.RoleDim)),
					tui.StyledSpan(text, look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))}})
				tui.PaintRight(buffer, value, tui.StyledLine("▾", selection(focused, clistyle.RoleMuted)))
				continue
			}
		}
		if field.kind == "more" {
			place := "no window"
			if host := c.draft.text(slotHost); host != "" {
				place = hostLabel(host)
				if session := c.draft.text(slotSession); session != "" {
					place += " · " + session + " session"
				}
			}
			mark := "▸"
			if e.more {
				mark = "▾"
			}
			tui.PaintLeft(buffer, value, tui.StyledLine(fit(place, int(satSub16(value.Width, 2))), selection(focused, clistyle.RoleText)))
			tui.PaintRight(buffer, value, tui.StyledLine(mark, selection(focused, clistyle.RoleMuted)))
			continue
		}
		if field.text() {
			editor := &e.after
			if field.kind == "member" {
				editor = &c.draft.fields[field.slot]
			}
			textArea := value
			if field.kind == "after" {
				textArea.Width = satSub16(value.Width, 2)
			}
			role := clistyle.RoleText
			if focused {
				role = clistyle.RoleAccent
			}
			layout := editor.Layout(textArea.Width)
			offset := 0
			if focused {
				offset = layout.Cursor[0]
			}
			fieldStyle := look.role(role)
			if focused {
				fieldStyle = look.focusStyle()
			}
			pos := layout.Paint(buffer, textArea, offset, editor.Selection(), fieldStyle, fieldStyle.WithModifier(tui.ModifierReversed))
			if focused {
				a.inputCaret = pos
			}
			if field.kind == "after" && value.Width >= 2 {
				x := min(value.X+uint16(clistyle.DisplayWidth(text))+1, value.Right()-1)
				tui.PaintLeft(buffer, tui.NewRect(x, value.Y, 1, 1), tui.StyledLine("▾", look.role(clistyle.RoleMuted)))
				e.hits.Fields[len(e.hits.Fields)-1] = tui.NewRect(value.X, value.Y, x-value.X+1, 1)
			}
			continue
		}
		room := int(satSub16(value.Width, 2))
		if old := e.changedFrom(&c.draft, field); old != "" && clistyle.DisplayWidth(old)+3+clistyle.DisplayWidth(text) <= room {
			tui.PaintLeft(buffer, value, tui.Line{Spans: []tui.Span{tui.StyledSpan(old+" → ", look.role(clistyle.RoleDim)),
				tui.StyledSpan(text, look.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold))}})
		} else {
			fitted := strings.TrimRight(clistyle.Fit(text, room, clistyle.AlignLeft, clistyle.TruncateEnd), " ")
			tui.PaintLeft(buffer, value, tui.StyledLine(fitted, selection(focused, clistyle.RoleText)))
		}
		if value.Width >= 2 && (field.kind != "place" || e.canMove()) && (field.kind != "context" || len(e.contexts(c.draft.text(slotTool))) > 1) {
			tui.PaintRight(buffer, value, tui.StyledLine("▾", selection(focused, clistyle.RoleMuted)))
		}
	}
	c.readable = content.Width >= 34 && offset+int(content.Height) >= len(lines)
	if position, ok := c.scroll.OverflowPosition(); ok {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+position, look.role(clistyle.RoleMuted)))
	}
}

func (a *boardApp) renderEditList(buffer *tui.Buffer, body tui.Rect) {
	c := a.newMember
	list := c.list
	look := a.look
	rows := c.rows()
	label := "After"
	if !list.after {
		label = list.slot.label()
	}
	buttons := []tui.Button{tui.PrimaryButton("Back")}
	dialog := tui.Dialog{Title: label + " · choose", Kind: tui.DialogList, Placement: tui.PlacementCenter, Buttons: buttons}
	state := tui.NewDialogState(nil, buttons)
	areas := dialog.Areas(body, [2]uint16{100, uint16(min(len(rows)+6, 0xffff))}, false)
	hits := dialog.Paint(areas, &state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	defer func() { c.edit.hits = hits }()
	a.inputBand = &areas.Outer
	c.hits = memberHits{}
	content := areas.Content
	c.scroll.Update(content, len(rows)+2, &tui.LineRange{Start: list.row + 2, End: list.row + 3})
	offset := c.scroll.Offset()
	if offset == 0 && content.Height > 0 {
		area := tui.NewRect(content.X, content.Y, content.Width, 1)
		layout := list.filter.Layout(area.Width)
		a.inputCaret = layout.Paint(buffer, area, layout.Cursor[0], list.filter.Selection(), look.role(clistyle.RoleAccent), look.selection())
		c.editorWidth = area.Width
		hits.Fields = append(hits.Fields, area)
		if list.filter.IsEmpty() {
			tui.PaintLeft(buffer, area, tui.StyledLine("type to filter", look.role(clistyle.RoleMuted)))
		}
	}
	for i, choice := range rows {
		row := i + 2
		if row < offset || row >= offset+int(content.Height) {
			continue
		}
		area := tui.NewRect(content.X, content.Y+uint16(row-offset), content.Width, 1)
		cursor, style := " ", look.role(clistyle.RoleText)
		if i == list.row {
			cursor, style = "›", look.selection()
		}
		tui.PaintLeft(buffer, area, tui.StyledLine(clistyle.Fit(cursor+" "+choice.label, int(area.Width), clistyle.AlignLeft, clistyle.TruncateEnd), style))
		c.hits.fields = append(c.hits.fields, memberHit{kind: "choice", row: i, area: area})
	}
}

// editID is the member Edit reads the recorded launch of, if any.
func (c *newMemberForm) editID() string {
	if c.edit != nil && c.edit.target.squad == nil {
		return c.edit.target.id
	}
	return ""
}

// readLaunchPreset is edit/model.rs Preset::read: the recorded launch.
func readLaunchPreset(core *Core, id string) (*launchPreset, string) {
	value, err := core.ResumeShow(id)
	if err != nil {
		return nil, err.Message
	}
	launch := Path(value, "launch")
	executable, hasExecutable := Str(Path(launch, "executable"))
	if _, ok := Str(Path(value, "identity")); !ok || launch != nil && (!hasExecutable || executable == "") {
		return nil, "Recorded launch settings unavailable."
	}
	text := func(key string) *string {
		if value, ok := Str(Path(launch, key)); ok {
			return &value
		}
		return nil
	}
	associated, _ := Path(launch, "associated").(bool)
	var remembered []string
	tools, _ := Arr(Path(value, "remembered"))
	for _, tool := range tools {
		if name, ok := Str(tool); ok {
			remembered = append(remembered, name)
		}
	}
	return &launchPreset{remembered: remembered, executable: text("executable"), model: text("model"), effort: text("effort"), associated: associated}, ""
}
