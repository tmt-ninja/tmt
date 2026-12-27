package ops

import (
	"slices"
	"sort"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The New member form and its launch templates (board/new_member). The
// template read, the confirmed launch and the template save join with the
// input port's action lane, which hands their outcomes here.

type memberStage int

const (
	memberStageForm memberStage = iota
	memberStageHosts
	memberStageTemplate
	memberStageLaunching
	memberStageSaving
	memberStageResult
	memberStageJoining
)

type memberDestination int

const (
	destinationMember memberDestination = iota
	destinationSettings
)

// memberFocus is where the form's keys go: a field, the More line or a button.
type memberFocus struct {
	kind string // slot, more, cancel, discard, create
	slot memberSlot
}

func focusSlot(slot memberSlot) memberFocus { return memberFocus{kind: "slot", slot: slot} }

var (
	focusMore    = memberFocus{kind: "more"}
	focusCancel  = memberFocus{kind: "cancel"}
	focusDiscard = memberFocus{kind: "discard"}
	focusCreate  = memberFocus{kind: "create"}
)

type memberControl int

const (
	controlFirst memberControl = iota
	controlDiscard
	controlApply
)

// memberList is a field's open list: typing filters it, and its free-form
// row takes the filter text.
type memberList struct {
	slot   memberSlot
	after  bool // Edit's After presets
	filter tui.Editor
	row    int
}

// formDialogWidth: as wide as the widest row or button row plus the frame,
// between 40 and 100 columns.
func formDialogWidth(content int) uint16 { return uint16(min(max(content+4, 40), 100)) }

type newMemberForm struct {
	edit        *memberEdit
	destination memberDestination
	draft       memberDraft
	loaded      *launchLoaded
	stage       memberStage
	result      string
	join        *memberJoin // only the unconfirmed squad step
	shown       bool
	reopened    bool
	review      *memberReview
	focus       int
	at          memberFocus
	list        *memberList
	more        bool
	template    tui.Editor
	notice      *string
	readable    bool
	scroll      tui.ScrollState
	// editorWidth is the painted width the focused editor scrolls within.
	editorWidth uint16
	// hits are the fields and buttons the last paint drew.
	hits memberHits
}

// memberHit is one painted field: a slot, the More line, a Keep choice or
// an open list's row.
type memberHit struct {
	kind  string // slot, more, keep, choice, host, template
	slot  memberSlot
	saved bool
	row   int
	area  tui.Rect
}

type memberHits struct {
	fields []memberHit
	// first and apply are the painted footer buttons; apply only while complete.
	first, apply, discard *tui.Rect
}

// discards: Discard shows on a reopened draft beside the first button.
func (c *newMemberForm) discards() bool {
	return c.reopened && (c.stage == memberStageTemplate || c.stage == memberStageForm && c.list == nil)
}

func (c *newMemberForm) templateControls() []memberControl {
	controls := []memberControl{controlApply, controlFirst}
	if c.discards() {
		controls = append(controls, controlDiscard)
	}
	return controls
}

// rowsShown: the shown fields, the rarely changed ones folded into one More
// row until it is expanded.
func (c *newMemberForm) rowsShown() []memberFocus {
	var rows []memberFocus
	folded := false
	for _, slot := range c.draft.visible(c.loaded) {
		if slot.folded() && !c.more {
			folded = true
			continue
		}
		rows = append(rows, focusSlot(slot))
	}
	if folded {
		rows = append(rows, focusMore)
	}
	return rows
}

func (c *newMemberForm) listChoices(list *memberList) []memberChoice {
	switch {
	case c.loaded == nil:
		return nil
	case list.after:
		return afterChoices()
	case c.edit != nil:
		return c.edit.choices(c, list.slot)
	}
	return c.draft.choices(list.slot, c.loaded)
}

// rows are the open list's choices under its filter.
func (c *newMemberForm) rows() []memberChoice {
	if c.list == nil {
		return nil
	}
	filter := strings.ToLower(c.list.filter.String())
	var rows []memberChoice
	for _, choice := range c.listChoices(c.list) {
		if choice.value != nil && !strings.Contains(strings.ToLower(choice.label), filter) {
			continue
		}
		if choice.value == nil && filter != "" {
			choice.label = "Use “" + c.list.filter.String() + "”"
		}
		rows = append(rows, choice)
	}
	return rows
}

func (c *newMemberForm) openList(slot memberSlot) {
	if c.loaded == nil {
		return
	}
	current := c.draft.text(slot)
	row := 0
	for index, choice := range c.listChoices(&memberList{slot: slot}) {
		if choice.value != nil && *choice.value == current {
			row = index
			break
		}
	}
	c.list = &memberList{slot: slot, row: row}
}

// Use the same held observation for the host list and the draft. A copy-only
// host may already have a working Ops override.
func (c *newMemberForm) launchTemplate(host LaunchHost) ([]string, string) {
	argv, err := c.loaded.config.LaunchOverride(host.Name)
	switch {
	case err != nil:
		return host.Argv, "Invalid override"
	case argv != nil:
		return argv, "Ops override"
	case host.Argv != nil:
		return host.Argv, "Core default"
	default:
		return nil, "Copy only"
	}
}

func (c *newMemberForm) selectedTemplate() ([]string, string) {
	for _, host := range c.loaded.hosts {
		if host.Name == c.draft.text(slotHost) {
			return c.launchTemplate(host)
		}
	}
	return nil, "No host"
}

func (c *newMemberForm) beginTemplate() {
	if c.loaded == nil {
		return
	}
	if c.draft.text(slotHost) == "" {
		return
	}
	argv, _ := c.selectedTemplate()
	// A terminal editor needs literal shell operators, not HTML escapes.
	c.template, c.stage, c.focus, c.notice = tui.NewEditor(Encode(argv)), memberStageTemplate, 0, nil
}

// openNewMember opens the form, or shows the kept one again.
func (a *boardApp) openNewMember() {
	if a.openMemberForm(destinationMember) {
		a.loadMemberForm()
	}
}

// openMemberForm reopens the kept form, or opens a new one and reports it:
// the caller then loads it.
func (a *boardApp) openMemberForm(destination memberDestination) bool {
	if a.takeMemberForm(func(c *newMemberForm) bool { return c.edit == nil && c.destination == destination }) {
		c := a.newMember
		c.shown = true
		var control *memberControl
		if c.stage == memberStageTemplate && c.focus > 0 && c.focus-1 < len(c.templateControls()) {
			control = &c.templateControls()[c.focus-1]
		}
		c.reopened = c.stage == memberStageForm || c.stage == memberStageTemplate
		if control != nil {
			for index, each := range c.templateControls() {
				if each == *control {
					c.focus = index + 1
				}
			}
		}
		return false
	}
	return a.startMemberForm(destination)
}

// takeMemberForm makes the kept form that matches the current one. Any other
// kept form is set aside with its draft, so each key finds its own again.
func (a *boardApp) takeMemberForm(match func(*newMemberForm) bool) bool {
	if a.newMember != nil {
		if match(a.newMember) {
			return true
		}
		a.keptMembers = append(a.keptMembers, a.newMember)
		a.newMember = nil
	}
	index := slices.IndexFunc(a.keptMembers, match)
	if index < 0 {
		return false
	}
	a.newMember = a.keptMembers[index]
	a.keptMembers = slices.Delete(a.keptMembers, index, index+1)
	return true
}

// finishMemberForm ends a job of owner, which may be set aside by now; a
// discarded one takes no result.
func (a *boardApp) finishMemberForm(owner *newMemberForm, finish func()) {
	if a.newMember == owner {
		finish()
		return
	}
	index := slices.Index(a.keptMembers, owner)
	if index < 0 {
		return
	}
	front := a.newMember
	a.newMember = owner
	finish()
	if a.newMember == nil {
		a.keptMembers = slices.Delete(a.keptMembers, index, index+1)
	}
	a.newMember = front
}

// startMemberForm opens a new form and reports it.
func (a *boardApp) startMemberForm(destination memberDestination) bool {
	if destination == destinationMember && a.tab != TabAgents || a.searching || !a.setAsideTalk() {
		a.say("Close the current input or overlay before opening this form.")
		return false
	}
	stage := memberStageForm
	if destination == destinationSettings {
		stage = memberStageHosts
	}
	a.newMember = &newMemberForm{destination: destination, draft: a.newMemberDraft(a.loginShell()), stage: stage, shown: true, at: focusSlot(slotName), editorWidth: 40}
	return true
}

// loadMemberForm reads the host templates for the open form, with Edit's
// recorded launch when it edits a member; an answer for a closed or
// replaced form is dropped.
func (a *boardApp) loadMemberForm() {
	owner := a.newMember
	id := owner.editID()
	a.submit("Loading host templates…", func(core *Core) func(a *boardApp) {
		loaded, err := readLaunch(core)
		if err != nil && err.Code == "SQUAD_CORE_UNAVAILABLE" {
			loaded, err = readLaunch(core)
		}
		var preset *launchPreset
		problem := ""
		if id != "" {
			preset, problem = readLaunchPreset(core, id)
		}
		return func(a *boardApp) {
			if a.newMember != owner {
				return
			}
			if id != "" {
				owner.loadEditPreset(preset, problem)
			}
			a.finishedNewMemberLoad(loaded, err)
			if err == nil && owner.edit == nil && owner.destination == destinationMember {
				a.loadMemberHosts(owner, loaded)
			}
			a.checkPlace(owner)
		}
	})
}

// Host probes can outlast the template read. Offer the form immediately
// and apply suggestions only to the draft that requested them.
func (a *boardApp) loadMemberHosts(owner *newMemberForm, loaded *launchLoaded) {
	a.jobs = append(a.jobs, AsideJob(func(core *Core) BoardEvent {
		rows := readHostStatuses(core)
		return BoardEvent{apply: func(a *boardApp) {
			if a.newMember != owner || owner.loaded != loaded {
				return
			}
			list := owner.list
			if list == nil || list.slot != slotSession && list.slot != slotHost {
				loaded.status = rows
				return
			}
			// Keep the highlighted choice when new suggestions arrive, including
			// a typed session at the end of the filtered list.
			before := owner.rows()
			loaded.status = rows
			if list.row >= len(before) {
				list.row = 0
				return
			}
			value := before[list.row].value
			list.row = 0
			for i, choice := range owner.rows() {
				if value == nil && choice.value == nil || value != nil && choice.value != nil && *value == *choice.value {
					list.row = i
					break
				}
			}
		}}
	}))
}

// finishedNewMemberLoad takes the host templates read for the open form.
func (a *boardApp) finishedNewMemberLoad(loaded *launchLoaded, err *SquadError) {
	c := a.newMember
	if c == nil {
		return
	}
	if err != nil {
		c.notice = &err.Message
		return
	}
	if c.edit == nil && c.draft.text(slotHost) == "" {
		if host := defaultHost(loaded); host != nil {
			c.draft.set(slotHost, host.Name)
		}
	}
	c.loaded = loaded
	c.loadEditDefaults()
	c.stage = memberStageForm
	if c.destination == destinationSettings {
		c.stage = memberStageHosts
	}
}

// newMemberClose: a loaded form or template hides and keeps its draft; a
// running launch or save hides and keeps going; anything else closes.
func (a *boardApp) newMemberClose() {
	c := a.newMember
	if c == nil {
		return
	}
	if c.edit != nil && c.stage == memberStageForm && c.edit.unchanged(c) {
		// Nothing to keep: the next Edit reads its own target afresh.
		a.newMember = nil
		return
	}
	running := ""
	switch {
	case c.stage == memberStageLaunching:
		running = "Launching"
	case c.stage == memberStageJoining:
		running = "Checking squad membership"
	case c.stage == memberStageSaving:
		running = "Saving the launch template"
	case (c.stage == memberStageForm || c.stage == memberStageTemplate) && c.loaded != nil:
		c.shown, c.list = false, nil
		return
	default:
		a.newMember = nil
		return
	}
	c.shown = false
	text := "⠋ " + running + ". " + a.newMemberReopenHint()
	if name := c.draft.text(slotName); name != "" {
		text = "⠋ " + running + " · " + name + ". " + a.newMemberReopenHint()
	}
	a.say(text)
}

func (a *boardApp) newMemberReopenHint() string {
	if c := a.newMember; c != nil && c.destination == destinationSettings {
		return "Reopen Launch templates in Settings."
	} else if c != nil && c.edit != nil {
		return a.reopenHint("Rename", "e", "Edit on "+c.edit.target.targetName(), "Edit on the same row")
	}
	return a.reopenHint("NewMember", "n", "this new member", "New member on the Agents tab")
}

func (a *boardApp) loginShell() string { return a.shell }

const memberLabel = 10

func (c *newMemberForm) bodyLines() []string {
	switch c.stage {
	case memberStageJoining:
		return []string{"Checking squad membership…"}
	case memberStageSaving:
		if c.destination == destinationSettings {
			return []string{"Updating launch template…"}
		}
		return []string{"Saving launch template…", "Member draft kept."}
	case memberStageLaunching:
		if r := c.review; r != nil {
			if r.host == builtInHost {
				return []string{"Starting " + r.name + " in the built-in terminal…"}
			}
			return []string{"Starting " + r.name + " in " + c.loaded.label(r.host) + " / " + r.session + "…"}
		}
		return nil
	case memberStageResult:
		return strings.Split(c.result, "\n")
	}
	return nil
}

// runsLine is the command the form runs: `Runs  <command>  e edit`.
func (c *newMemberForm) runsLine() (string, string, bool) {
	if c.loaded == nil {
		return "", "", false
	}
	review, problem := c.draft.review(c.loaded)
	if problem != "" {
		return "", "", false
	}
	suffix := "copy only"
	if review.outer != nil {
		suffix = "e edit"
		if c.review != nil && !slices.Equal(c.review.outer, review.outer) {
			return safe(ShellLine(review.displayOuter)), suffix, true
		}
	}
	return safe(ShellLine(review.displayCommand)), suffix, true
}

func (c *newMemberForm) moreSummary() string {
	visible := c.draft.visible(c.loaded)
	var parts []string
	for _, slot := range []memberSlot{slotHost, slotSession, slotKeep, slotEffort} {
		if !containsSlot(visible, slot) {
			continue
		}
		switch slot {
		case slotHost:
			shown, ok := c.draft.shown(slot, c.loaded)
			if !ok {
				shown = "choose host"
			}
			parts = append(parts, shown)
		case slotSession:
			text := c.draft.text(slot)
			if text == "" {
				text = "default"
			}
			parts = append(parts, text+" session")
		case slotKeep:
			if c.draft.saved {
				parts = append(parts, "saved")
			} else {
				parts = append(parts, "temporary")
			}
		case slotEffort:
			if effort, ok := c.draft.shown(slot, c.loaded); ok {
				parts = append(parts, effort+" effort")
			} else {
				parts = append(parts, "default effort")
			}
		}
	}
	return safe(strings.Join(parts, " · "))
}

func containsSlot(slots []memberSlot, slot memberSlot) bool {
	for _, each := range slots {
		if each == slot {
			return true
		}
	}
	return false
}

func (c *newMemberForm) formHeight() int {
	rows := len(c.rowsShown())
	if c.list != nil {
		rows += len(c.rows())
	}
	if _, _, ok := c.runsLine(); ok && c.list == nil {
		rows += 2
	}
	return rows
}

func (c *newMemberForm) formWidth() int {
	widest := 0
	for _, row := range c.rowsShown() {
		switch {
		case row == focusMore:
			widest = max(widest, clistyle.DisplayWidth(c.moreSummary())+2)
		case row.kind == "slot" && row.slot == slotKeep:
			widest = max(widest, 21)
		case row.kind == "slot":
			widest = max(widest, max(clistyle.DisplayWidth(c.draft.text(row.slot)), 18)+2)
		}
	}
	for _, choice := range c.rows() {
		widest = max(widest, clistyle.DisplayWidth(choice.label)+2)
	}
	if command, suffix, ok := c.runsLine(); ok {
		widest = max(widest, clistyle.DisplayWidth(command)+2+clistyle.DisplayWidth(suffix))
	}
	return memberLabel + widest
}

func (c *newMemberForm) contentHeight(width uint16) int {
	switch {
	case c.stage == memberStageForm && c.loaded != nil:
		return c.formHeight()
	case (c.stage == memberStageForm || c.stage == memberStageHosts) && c.loaded == nil:
		return 1
	case c.stage == memberStageHosts:
		return 2 + len(c.loaded.hosts)
	case c.stage == memberStageTemplate:
		return 2 + len(*c.template.Layout(width).Lines)
	}
	total := 0
	for _, line := range c.bodyLines() {
		total += len(noteWrap(safe(line), int(width)))
	}
	return max(total, 1)
}

func (c *newMemberForm) hint(unavailable bool) string {
	switch {
	case (c.stage == memberStageForm || c.stage == memberStageHosts) && unavailable:
		if c.notice != nil {
			return "Enter retry · Esc close"
		}
		return "Esc close"
	case c.stage == memberStageForm && c.list != nil:
		return "↑↓ choose · ⏎ pick · Esc back"
	case c.stage == memberStageForm:
		return "Tab / ↑↓ move · ←→ change · Esc cancel"
	case c.stage == memberStageHosts:
		return "↑↓ host · Enter edit · Esc close"
	case c.stage == memberStageTemplate:
		return "Tab buttons · Ctrl-R reset · Esc close · draft kept"
	case c.stage == memberStageResult && c.join != nil:
		return "←→ choose · Enter select · Esc close"
	}
	return "Esc close"
}

func (c *newMemberForm) footerWidth() int {
	buttons := 16
	if c.reopened {
		buttons = 26
	}
	return buttons + 2 + clistyle.DisplayWidth(c.hint(false))
}

func (a *boardApp) renderNewMember(buffer *tui.Buffer, body tui.Rect) {
	c := a.newMember
	if c == nil || !c.shown {
		return
	}
	c.hits = memberHits{}
	if c.edit != nil {
		a.renderMemberEdit(buffer, body)
		return
	}
	look := a.look
	c.readable = false
	title := "+ New agent"
	switch c.stage {
	case memberStageTemplate, memberStageSaving:
		title = "Launch template · " + safe(c.loaded.label(c.draft.text(slotHost)))
	case memberStageHosts:
		title = "Launch templates"
	}
	modal := tui.Modal{Title: title, Placement: tui.PlacementCenter}
	unavailable := c.loaded == nil && (c.stage == memberStageForm || c.stage == memberStageHosts)
	status := c.notice != nil && !unavailable
	wide := uint16(100)
	if c.stage == memberStageForm && c.loaded != nil {
		wide = formDialogWidth(max(c.formWidth(), c.footerWidth()))
	}
	probe := modal.Areas(body, [2]uint16{wide, 29}, true, status)
	demand := c.contentHeight(probe.Content.Width)
	statusRows := 0
	if status {
		statusRows = 1
	}
	areas := modal.Areas(body, [2]uint16{wide, uint16(min(demand+4+statusRows, 0xffff))}, true, status)
	content := areas.Content
	complete := content.Width >= 34 && body.Height >= 10 && !unavailable
	if c.stage == memberStageForm || c.stage == memberStageHosts || c.stage == memberStageTemplate {
		complete = complete && int(content.Height) >= demand
	}
	copyOnly := false
	if c.loaded != nil {
		if review, problem := c.draft.review(c.loaded); problem == "" {
			copyOnly = review.outer == nil
		}
	}
	cancel, apply := "", ""
	var focus *memberControl
	control := func(value memberControl) *memberControl { return &value }
	switch {
	case c.stage == memberStageForm && unavailable:
		cancel = "Cancel"
	case c.stage == memberStageForm && c.list != nil:
		cancel, apply, focus = "Back", "Choose", control(controlApply)
	case c.stage == memberStageForm:
		cancel, apply = "Cancel", "Create"
		if copyOnly {
			apply = "Copy commands"
		}
		switch c.at {
		case focusCancel:
			focus = control(controlFirst)
		case focusDiscard:
			focus = control(controlDiscard)
		case focusCreate:
			focus = control(controlApply)
		}
	case c.stage == memberStageHosts && unavailable:
		cancel = "Close"
	case c.stage == memberStageHosts:
		cancel, apply, focus = "Close", "Edit template", control(controlApply)
	case c.stage == memberStageTemplate:
		cancel, apply = "Back", "Save template"
		if c.focus > 0 && c.focus-1 < len(c.templateControls()) {
			focus = control(c.templateControls()[c.focus-1])
		}
	case c.stage == memberStageResult:
		cancel, focus = "Close", control(controlFirst)
		if c.join != nil {
			apply = "Add to squad"
			if c.join.room == nil {
				apply = "Create squad and add"
			}
			if c.focus == 1 {
				focus = control(controlApply)
			}
			complete = complete && int(content.Height) >= demand
		}
	}
	var controls []memberControl
	var buttons []tui.Button
	if apply != "" {
		controls, buttons = append(controls, controlApply), append(buttons, tui.PrimaryButton(apply).WithEnabled(complete))
	}
	if cancel != "" {
		controls, buttons = append(controls, controlFirst), append(buttons, tui.SecondaryButton(cancel))
	}
	if c.discards() && !unavailable {
		controls, buttons = append(controls, controlDiscard), append(buttons, tui.SecondaryButton("Discard"))
	}
	index := len(controls)
	for i, each := range controls {
		if focus != nil && each == *focus {
			index = i
		}
	}
	state := tui.DialogState{Focus: tui.Focus{Kind: tui.FocusButtons, Index: index}}
	kind := tui.DialogForm
	if c.list != nil {
		kind = tui.DialogList
	}
	dialog := tui.Dialog{Title: title, Kind: kind, Placement: tui.PlacementCenter, Hints: c.hint(unavailable), Buttons: buttons}
	if !unavailable && dialog.FooterWidth() > areas.Footer.Width {
		switch c.stage {
		case memberStageHosts:
			dialog.Hints = "↑↓ host · Enter edit · Esc"
		case memberStageTemplate:
			dialog.Hints = "Tab · ^R reset · Esc"
		}
	}
	painted := dialog.Paint(areas, &state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true, Hovered: &a.pointerCue})
	a.frameDialogCard(buffer, areas, false)
	if index < len(buttons) && buttons[index].IsEnabled() {
		a.focusButton(buffer, painted, index, clistyle.RoleAccent)
	}
	a.inputBand = &areas.Outer
	hit := func(control memberControl) *tui.Rect {
		for i, each := range controls {
			if each == control && i < len(painted.Buttons) {
				return painted.Buttons[i]
			}
		}
		return nil
	}
	c.hits.first, c.hits.discard = hit(controlFirst), hit(controlDiscard)
	if complete {
		c.hits.apply = hit(controlApply)
	}
	paint := func(text string, row int, role clistyle.Role) {
		if row < int(content.Height) {
			tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(row), content.Width, 1), tui.StyledLine(safe(text), look.role(role)))
		}
	}
	loadingText := "Loading host templates…"
	if c.notice != nil {
		loadingText = "TMT could not read how to start here. ⏎ tries again."
	}
	switch {
	case c.stage == memberStageForm && c.loaded == nil:
		paint(loadingText, 0, clistyle.RoleMuted)
	case c.stage == memberStageForm:
		a.paintMemberForm(buffer, c, content)
	case c.stage == memberStageHosts && c.loaded == nil:
		paint(loadingText, 0, clistyle.RoleMuted)
	case c.stage == memberStageHosts:
		paint("Choose a host to edit its launch command.", 0, clistyle.RoleMuted)
		for index, host := range c.loaded.hosts {
			selected := host.Name == c.draft.text(slotHost)
			cursor, role := " ", clistyle.RoleText
			if selected {
				cursor, role = "›", clistyle.RoleAccent
			}
			source := host.State
			if host.State == "builtin" || host.State == "ok" {
				_, source = c.launchTemplate(host)
				if index+2 < int(content.Height) {
					c.hits.fields = append(c.hits.fields, memberHit{kind: "host", row: index, area: tui.NewRect(content.X, content.Y+uint16(index+2), content.Width, 1)})
				}
			}
			paint(cursor+" "+c.loaded.label(host.Name)+" · "+source, index+2, role)
		}
	case c.stage == memberStageTemplate:
		_, source := c.selectedTemplate()
		paint(source+" · JSON argv · whole {session} and {command}", 0, clistyle.RoleMuted)
		area := tui.NewRect(content.X, content.Y+2, content.Width, satSub16(content.Height, 2))
		layout := c.template.Layout(area.Width)
		offset := layout.Reveal(0, area.Height)
		c.hits.fields = append(c.hits.fields, memberHit{kind: "template", area: area, row: offset})
		pos := layout.Paint(buffer, area, offset, c.template.Selection(), look.role(clistyle.RoleText), look.selection())
		if c.focus == 0 {
			a.inputCaret = pos
		}
		c.editorWidth = area.Width
	default:
		var lines []string
		for _, line := range c.bodyLines() {
			lines = append(lines, noteWrap(safe(line), int(content.Width))...)
		}
		c.scroll.Update(content, len(lines), nil)
		for row := 0; row < int(content.Height) && c.scroll.Offset()+row < len(lines); row++ {
			paint(lines[c.scroll.Offset()+row], row, clistyle.RoleText)
		}
		complete = complete && c.scroll.Offset()+int(content.Height) >= len(lines)
		if position, ok := c.scroll.OverflowPosition(); ok {
			tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+position, look.role(clistyle.RoleMuted)))
		}
	}
	if c.notice != nil && !unavailable {
		tui.PaintLeft(buffer, areas.Status, tui.StyledLine(safe(*c.notice), look.role(clistyle.RoleWaiting)))
	}
	c.readable = complete
}

func (a *boardApp) paintMemberForm(buffer *tui.Buffer, c *newMemberForm, content tui.Rect) {
	look := a.look
	label := uint16(memberLabel)
	valueWidth := satSub16(content.Width, label)
	paint := func(text string, row int, role clistyle.Role) {
		if row < int(content.Height) {
			tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(row), content.Width, 1), tui.StyledLine(safe(text), look.role(role)))
		}
	}
	listSlot := memberSlot(-1)
	if c.list != nil {
		listSlot = c.list.slot
	}
	y := 0
	for _, row := range c.rowsShown() {
		if y >= int(content.Height) {
			y++
			continue
		}
		at := content.Y + uint16(y)
		area := tui.NewRect(content.X+label, at, valueWidth, 1)
		focus := c.at == row && c.list == nil
		if focus {
			a.formFocus(buffer, tui.NewRect(content.X, at, content.Width, 1), area)
		}
		if row == focusMore {
			paint("More", y, clistyle.RoleMuted)
			c.hits.fields = append(c.hits.fields, memberHit{kind: "more", area: tui.NewRect(content.X, at, content.Width, 1)})
			style := look.role(clistyle.RoleMuted)
			if focus {
				style = look.selection()
			}
			tui.PaintLeft(buffer, area, tui.StyledLine(c.moreSummary()+" ▸", style))
			y++
			continue
		}
		slot := row.slot
		paint(slot.label(), y, clistyle.RoleMuted)
		switch {
		case slot == slotKeep:
			if area.Width >= 7 {
				c.hits.fields = append(c.hits.fields, memberHit{kind: "keep", saved: true, area: tui.NewRect(area.X, area.Y, 7, 1)})
			}
			if area.Width >= 21 {
				c.hits.fields = append(c.hits.fields, memberHit{kind: "keep", area: tui.NewRect(area.X+10, area.Y, 11, 1)})
			}
			text := "● Saved   ○ Temporary"
			if !c.draft.saved {
				text = "○ Saved   ● Temporary"
			}
			style := look.role(clistyle.RoleText)
			if focus {
				style = look.selection()
			}
			tui.PaintLeft(buffer, area, tui.StyledLine(text, style))
			y++
			continue
		case slot == slotSquad && !c.draft.saved:
			tui.PaintLeft(buffer, area, tui.StyledLine("Common pool", look.role(clistyle.RoleMuted)))
			y++
			continue
		case slot == listSlot:
			list := c.list
			layout := list.filter.Layout(area.Width)
			a.inputCaret = layout.Paint(buffer, area, layout.Cursor[0], list.filter.Selection(), look.role(clistyle.RoleAccent), look.selection())
			c.editorWidth = area.Width
			typed := uint16(clistyle.DisplayWidth(list.filter.String()))
			tui.PaintLeft(buffer, tui.NewRect(area.X+typed+2, at, satSub16(area.Width, typed+2), 1), tui.StyledLine("type to filter", look.role(clistyle.RoleMuted)))
			y++
			for index, choice := range c.rows() {
				if y >= int(content.Height) {
					y++
					continue
				}
				cursor, role := " ", clistyle.RoleText
				if index == list.row {
					buffer.SetStyle(tui.NewRect(content.X+label, content.Y+uint16(y), valueWidth, 1), look.selection())
					cursor, role = "›", clistyle.RoleAccent
				}
				rect := tui.NewRect(content.X+label, content.Y+uint16(y), valueWidth, 1)
				tui.PaintLeft(buffer, rect, tui.StyledLine(cursor+" "+safe(choice.label), look.role(role)))
				c.hits.fields = append(c.hits.fields, memberHit{kind: "choice", row: index, area: rect})
				y++
			}
			continue
		}
		c.hits.fields = append(c.hits.fields, memberHit{kind: "slot", slot: slot, area: area})

		if slot.typed() {
			editor := &c.draft.fields[slot]
			textArea := area
			if slot.listed() {
				textArea.Width = satSub16(area.Width, 2)
			}
			role := clistyle.RoleText
			if focus {
				role = clistyle.RoleAccent
			}
			layout := editor.Layout(textArea.Width)
			offset := 0
			if focus {
				offset = layout.Cursor[0]
			}
			fieldStyle := look.role(role)
			if focus {
				fieldStyle = look.focusStyle()
			}
			pos := layout.Paint(buffer, textArea, offset, editor.Selection(), fieldStyle, fieldStyle.WithModifier(tui.ModifierReversed))
			if focus {
				a.inputCaret = pos
				c.editorWidth = textArea.Width
			}
			if editor.IsEmpty() {
				placeholder := "session"
				switch slot {
				case slotName:
					placeholder = "agent name"
				case slotTool:
					placeholder = "choose or type a tool"
				case slotModel:
					placeholder = providerDefault
				case slotSquad:
					placeholder = "Common pool"
				case slotCommand:
					placeholder = c.draft.shell + " (your shell)"
				}
				tui.PaintLeft(buffer, textArea, tui.StyledLine(placeholder, look.role(clistyle.RoleMuted)))

			}
		} else {
			shown, ok := c.draft.shown(slot, c.loaded)
			if !ok {
				shown = providerDefault
				if slot == slotHost {
					shown = "choose host"
				}
			}
			style := look.role(clistyle.RoleText)
			if focus {
				style = look.selection()
			}
			tui.PaintLeft(buffer, area, tui.StyledLine(shown, style))

		}
		if slot.listed() && area.Width >= 2 {
			x := area.Width - 1
			tui.PaintLeft(buffer, tui.NewRect(area.X+x, at, 1, 1), tui.StyledLine("▾", look.role(clistyle.RoleMuted)))
		}
		y++
	}
	if command, suffix, ok := c.runsLine(); c.list == nil && ok {
		y++
		paint("Runs", y, clistyle.RoleMuted)
		if y < int(content.Height) {
			area := tui.NewRect(content.X+label, content.Y+uint16(y), valueWidth, 1)
			width := int(area.Width)
			suffixWidth := clistyle.DisplayWidth(suffix) + 2
			line := fit(command, width)
			if width > suffixWidth {
				line = fit(command, width-suffixWidth) + "  " + suffix
			}
			tui.PaintLeft(buffer, area, tui.StyledLine(line, look.role(clistyle.RoleDim)))
		}
	}
}

// reopenHint names the key that reopens a hidden dialog or its result.
func (a *boardApp) reopenHint(action, preferred, what, reach string) string {
	keys := a.bindings()
	key := ""
	if bound, ok := keys[preferred]; ok && uiIs(bound, action) {
		key = preferred
	} else {
		events := make([]string, 0, len(keys))
		for event := range keys {
			events = append(events, event)
		}
		sort.Strings(events)
		for _, event := range events {
			if uiIs(keys[event], action) {
				key = event
				break
			}
		}
	}
	if key == "" {
		return reach + " reopens " + what + " or its result."
	}
	return keyLabel(key) + " reopens " + what + " or its result."
}
