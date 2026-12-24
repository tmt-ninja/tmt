package ops

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The New member form's keys (new_member/input.rs new_member_event).
// Creating, saving a template and copying leave on the lane.

func (r *memberReview) copy() string {
	outer := r.displayOuter
	if outer == nil {
		outer = r.displayCommand
	}
	lines := []string{ShellLine(outer)}
	if line, ok := r.saveLine(); ok {
		lines = append(lines, line)
	}
	return strings.Join(append(lines, r.squadLines()...), "\n")
}

func (r *memberReview) copyNotice() string {
	if r.save || r.room != nil {
		return "Copy-only commands. Nothing was created. Run the later commands only after the member started."
	}
	return "Copy-only command. Nothing was created."
}

// stops are the form's focus stops: the shown rows (Squad only for a saved
// member), then the buttons, primary first.
func (c *newMemberForm) stops() []memberFocus {
	var stops []memberFocus
	for _, row := range c.rowsShown() {
		if row != focusSlot(slotSquad) || c.draft.saved {
			stops = append(stops, row)
		}
	}
	stops = append(stops, focusCreate, focusCancel)
	if c.discards() {
		stops = append(stops, focusDiscard)
	}
	return stops
}

func stepIn(stops []memberFocus, at memberFocus, back bool) memberFocus {
	index := 0
	for i, stop := range stops {
		if stop == at {
			index = i
		}
	}
	step := 1
	if back {
		step = len(stops) - 1
	}
	return stops[(index+step)%len(stops)]
}

func (c *newMemberForm) stepFocus(back bool) { c.at = stepIn(c.stops(), c.at, back) }

// stepButton: ←→ on the button row move between its buttons only.
func (c *newMemberForm) stepButton(back bool) {
	var buttons []memberFocus
	for _, stop := range c.stops() {
		if stop.kind != "slot" && stop != focusMore {
			buttons = append(buttons, stop)
		}
	}
	c.at = stepIn(buttons, c.at, back)
}

// expand opens the More line and focuses its first field.
func (c *newMemberForm) expand() {
	c.more, c.at = true, focusCreate
	for _, slot := range c.draft.visible(c.loaded) {
		if slot.folded() {
			c.at = focusSlot(slot)
			return
		}
	}
}

// choose takes the open list's row, or the typed filter for a free row.
func (c *newMemberForm) choose(row int) {
	rows := c.rows()
	list := c.list
	if list == nil || row >= len(rows) {
		return
	}
	c.list = nil
	value := rows[row].value
	if value == nil && list.filter.String() != "" {
		text := list.filter.String()
		value = &text
	}
	if list.after {
		if c.edit != nil && value != nil {
			c.edit.after = tui.NewEditor(*value)
		}
		return
	}
	text := ""
	if value != nil {
		text = *value
	}
	c.draft.set(list.slot, text)
	c.at = focusSlot(list.slot)
}

// cycle: ←→ on a listed field take the next or previous fixed choice.
func (c *newMemberForm) cycle(slot memberSlot, back bool) {
	if c.loaded == nil {
		return
	}
	var choices []string
	for _, choice := range c.listChoices(&memberList{slot: slot}) {
		if choice.value != nil {
			choices = append(choices, *choice.value)
		}
	}
	if len(choices) == 0 {
		return
	}
	next := 0
	for index, choice := range choices {
		if choice == c.draft.text(slot) {
			step := 1
			if back {
				step = len(choices) - 1
			}
			next = (index + step) % len(choices)
		}
	}
	c.draft.set(slot, choices[next])
}

// newMemberKey is one key for the shown New member form.
func (a *boardApp) newMemberKey(key tui.KeyEvent) {
	c := a.newMember
	if c.edit != nil {
		a.memberEditKey(key)
		return
	}
	if key.Code.Kind == tui.KeyEsc {
		if c.stage == memberStageForm && c.list != nil {
			c.list = nil
			return
		}
		a.newMemberClose()
		return
	}
	if c.stage == memberStageLaunching || c.stage == memberStageSaving || c.stage == memberStageJoining {
		return
	}
	// While templates load, the name field still takes typing and Enter.
	if c.loaded == nil && (c.stage == memberStageHosts || c.stage == memberStageForm && c.notice != nil) {
		if c.notice != nil && key.Code.Kind == tui.KeyEnter {
			c.notice = nil
			a.loadMemberForm()
		}
		return
	}
	if c.stage == memberStageForm && c.list == nil && dialogTab(key) {
		c.stepFocus(backTab(key))
		return
	}
	width := c.editorWidth
	if c.list != nil {
		a.memberEditListKey(key)
		return
	}
	plain := !key.Modifiers.Intersects(tui.KeyModControl | tui.KeyModAlt)
	if key.Code == tui.CharKey('e') && plain && c.stage == memberStageForm &&
		(c.at == focusSlot(slotHost) || c.at == focusCancel || c.at == focusDiscard || c.at == focusCreate) {
		c.beginTemplate()
		return
	}
	if key.Code == tui.CharKey('r') && key.Modifiers == tui.KeyModControl && c.stage == memberStageTemplate {
		a.saveLaunchTemplate(nil)
		return
	}
	if c.stage == memberStageHosts && c.loaded != nil {
		var available []string
		for _, host := range c.loaded.hosts {
			if host.State == "builtin" || host.State == "ok" {
				available = append(available, host.Name)
			}
		}
		if (key.Code.Kind == tui.KeyDown || key.Code.Kind == tui.KeyUp) && len(available) > 0 {
			current := 0
			for index, host := range available {
				if host == c.draft.text(slotHost) {
					current = index
				}
			}
			step := 1
			if key.Code.Kind == tui.KeyUp {
				step = len(available) - 1
			}
			c.draft.set(slotHost, available[(current+step)%len(available)])
			return
		}
		if key.Code.Kind == tui.KeyEnter {
			c.beginTemplate()
			return
		}
	}
	var activate *memberControl
	press := func(control memberControl) { activate = &control }
	if c.stage == memberStageForm {
		slot, onSlot := c.at.slot, c.at.kind == "slot"
		switch code := key.Code.Kind; {
		case code == tui.KeyUp:
			c.stepFocus(true)
		case code == tui.KeyDown:
			c.stepFocus(false)
		case (code == tui.KeyLeft || code == tui.KeyRight) && (c.at == focusCancel || c.at == focusDiscard || c.at == focusCreate):
			c.stepButton(code == tui.KeyLeft)
		case (code == tui.KeyLeft || code == tui.KeyRight || key.Code == tui.CharKey(' ')) && c.at == focusSlot(slotKeep):
			c.draft.saved = !c.draft.saved
		case (code == tui.KeyLeft || code == tui.KeyRight) && onSlot && slot.listed():
			c.cycle(slot, code == tui.KeyLeft)
		case key.Code == tui.CharKey(' ') && onSlot && slot.listed() && !slot.typed():
			c.cycle(slot, false)
		case (code == tui.KeyRight || code == tui.KeyEnter) && c.at == focusMore:
			c.expand()
		case code == tui.KeyEnter && c.at == focusSlot(slotKeep):
			c.draft.saved = !c.draft.saved
		case code == tui.KeyEnter && onSlot && slot.listed():
			c.openList(slot)
		case code == tui.KeyEnter && onSlot:
			c.stepFocus(false)
		case code == tui.KeyEnter && c.at == focusCancel:
			press(controlFirst)
		case code == tui.KeyEnter && c.at == focusDiscard:
			press(controlDiscard)
		case code == tui.KeyEnter && c.at == focusCreate:
			press(controlApply)
		case onSlot && slot.typed():
			c.draft.fields[slot].Key(key, width, 1024)
		}
	} else {
		template := c.stage == memberStageTemplate
		buttons := c.templateControls()
		switch code := key.Code.Kind; {
		case c.stage == memberStageResult && c.join != nil && (dialogTab(key) || code == tui.KeyLeft || code == tui.KeyRight):
			c.focus = 1 - c.focus
			return
		case template && dialogTab(key):
			c.focus = nextStop(c.focus, 1+len(buttons), backTab(key))
		case code == tui.KeyDown && template && c.focus == 0 && func() bool {
			layout := c.template.Layout(width)
			return layout.Cursor[0]+1 >= len(*layout.Lines)
		}():
			c.focus = 1 + slices.Index(buttons, controlFirst)
		case code == tui.KeyUp && template && c.focus > 0:
			c.focus = 0
		case (code == tui.KeyLeft || code == tui.KeyRight) && template && c.focus > 0:
			step := 1
			if code == tui.KeyLeft {
				step = len(buttons) - 1
			}
			c.focus = 1 + (c.focus-1+step)%len(buttons)
		case code == tui.KeyEnter:
			switch {
			case template && c.focus == 0:
				// Enter twice must not save a draft. Start at Back, as before.
				c.focus = 1 + slices.Index(buttons, controlFirst)
			case template:
				if c.focus-1 < len(buttons) {
					press(buttons[c.focus-1])
				}
			case c.focus == 0:
				press(controlFirst)
			default:
				press(controlApply)
			}
		default:
			if template && c.focus == 0 {
				c.template.Key(key, width, 16384)
			}
		}
	}
	if c.stage == memberStageResult {
		if c.scroll.Input(tui.Event{Kind: tui.EventKey, Key: key}) {
			c.readable = false
		}
	}
	if activate != nil {
		a.newMemberActivate(*activate)
	}
}

func (a *boardApp) newMemberActivate(control memberControl) {
	c := a.newMember
	switch control {
	case controlDiscard:
		a.newMember = nil
		return
	case controlFirst:
		switch {
		case c.stage == memberStageTemplate:
			c.stage, c.focus = memberStageForm, 0
			if c.destination == destinationSettings {
				c.stage = memberStageHosts
			}
		case c.stage == memberStageForm && c.list != nil:
			c.list = nil
		default:
			a.newMemberClose()
		}
		return
	}
	if !c.readable {
		text := "Enlarge the terminal to review every field and command before continuing."
		c.notice = &text
		return
	}
	switch c.stage {
	case memberStageResult:
		if c.join != nil && c.hits.apply != nil {
			a.retryMemberJoin(c)
		}
	case memberStageForm:
		if c.list != nil {
			c.choose(c.list.row)
			return
		}
		name := c.draft.text(slotName)
		for _, agent := range a.references.agents {
			if agent.name == name || agent.canonical == name {
				text := "That identity already exists; choose a new name."
				c.notice = &text
				return
			}
		}
		if c.loaded == nil {
			return
		}
		review, problem := c.draft.review(c.loaded)
		switch {
		case problem != "":
			c.notice = &problem
		case review.outer == nil:
			// No template: Create copies the commands instead.
			c.stage, c.result = memberStageResult, review.copyNotice()
			a.copyJob(review.copy(), copyDestination)
		default:
			c.review, c.stage, c.notice = review, memberStageLaunching, nil
			a.createMember(review)
		}
	case memberStageHosts:
		c.beginTemplate()
	case memberStageTemplate:
		var value any
		var argv []string
		problem := ""
		if err := json.Unmarshal([]byte(c.template.String()), &value); err != nil {
			problem = err.Error()
		} else if argv, problem = launchWords(value); problem == "" {
			problem = ValidateLaunch(argv)
		}
		if problem != "" {
			c.notice = &problem
			return
		}
		a.saveLaunchTemplate(argv)
	}
}
