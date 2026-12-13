package ops

import (
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The member-scoped driver-switch review (board/switch_tool); Core owns
// the handoff and stopping the old agent. The template read and the
// confirmed switch join with the input port's action lane.

type switchStage int

const (
	switchForm switchStage = iota
	switchReviewing
	switchPending
	switchResult
)

type switchResultKind int

const (
	switchSwitched switchResultKind = iota
	switchUnknown
	switchRefused
	switchChanged
	switchCopyOnly
)

type switchTool struct {
	shown, reopened bool
	source          *switchSource
	loaded          *launchLoaded
	stage           switchStage
	result          string
	fields          [2]tui.Editor
	fieldHits       [2]*tui.Rect
	choices         []switchChoice
	controls        [3]*tui.Rect
	tools           []string
	models          map[string][]string
	review          *switchReview
	focus           int
	notice          *string
	readable        bool
	// editorWidth is the painted field width the editor scrolls within.
	editorWidth uint16
	scroll      tui.ScrollState
}

type switchChoice struct {
	area  tui.Rect
	field int
	value string
}

func (c *switchTool) clearHits() {
	c.fieldHits, c.choices, c.controls = [2]*tui.Rect{}, nil, [3]*tui.Rect{}
}

func (c *switchTool) finish(kind switchResultKind, text string) {
	mark, word := map[switchResultKind]clistyle.Mark{switchSwitched: clistyle.MarkDone, switchUnknown: clistyle.MarkDecision,
		switchRefused: clistyle.MarkFailed, switchChanged: clistyle.MarkFailed, switchCopyOnly: clistyle.MarkDecision}[kind],
		[...]string{"Switched", "Unknown", "Refused", "Changed", "Copy only"}[kind]
	c.stage, c.result = switchResult, mark.Symbol()+" "+word+" · "+text
	c.focus, c.notice = 0, nil
	c.scroll.Step(tui.Step{Kind: tui.StepTop})
}

func (c *switchTool) reviewFromFields() (*switchReview, string) {
	if c.source == nil {
		return nil, "Member observation unavailable. Close and reopen."
	}
	if c.loaded == nil {
		return nil, "Host templates unavailable. Close and reopen."
	}
	return newSwitchReview(*c.source, c.fields[0].String(), c.fields[1].String(), c.loaded)
}

// buttons are the stage's buttons in order; on the form they follow its two
// fields (focus 2, 3, …).
func (c *switchTool) buttons() []memberControl {
	switch c.stage {
	case switchForm, switchReviewing:
		buttons := []memberControl{controlFirst}
		if c.reopened {
			buttons = append(buttons, controlDiscard)
		}
		return append(buttons, controlApply)
	case switchResult:
		return []memberControl{controlFirst}
	}
	return nil
}

func (c *switchTool) focused() (memberControl, bool) {
	at := c.focus
	if c.stage == switchForm {
		at -= 2
	}
	if buttons := c.buttons(); at >= 0 && at < len(buttons) {
		return buttons[at], true
	}
	return 0, false
}

// switchSourceFromApp is the selected member as observed now.
func (a *boardApp) switchSourceFromApp() *switchSource {
	target := a.workspace.Selected
	if target == nil || target.Kind != TargetMember || !a.selectionVisible() {
		return nil
	}
	agent, ok := a.references.agents[target.Identity]
	if !ok || a.references.err != nil {
		return nil
	}
	source := frozenSource(*target, agent.name, agent.parameters)
	return &source
}

func (s *switchSource) stillSelected(a *boardApp) bool {
	current := a.switchSourceFromApp()
	return current != nil && current.target == s.target && Encode(current.observation) == Encode(s.observation)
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

func (a *boardApp) switchToolReopenHint() string {
	return a.reopenHint("SwitchTool", "S", "this switch", "Switch tool on an agent row")
}

func (a *boardApp) openSwitchTool() {
	if a.tab != TabAgents || a.workspace.Selected == nil || a.workspace.Selected.Kind != TargetMember || a.input != nil || a.searching {
		a.say("Select an agent and close the current input or overlay before switching AI tool.")
		return
	}
	dropped := ""
	if c := a.switchTool; c != nil && (c.stage == switchForm || c.stage == switchReviewing) && (c.source == nil || !c.source.stillSelected(a)) {
		dropped = "an agent"
		if c.source != nil {
			dropped = c.source.name
		}
		a.switchTool = nil
	}
	if c := a.switchTool; c != nil {
		c.shown = true
		control, ok := c.focused()
		c.reopened = c.stage == switchForm || c.stage == switchReviewing
		if ok {
			for index, each := range c.buttons() {
				if each == control {
					c.focus = index
					if c.stage == switchForm {
						c.focus += 2
					}
				}
			}
		}
		return
	}
	tools, models := observedToolChoices(a.references)
	owner := &switchTool{shown: true, source: a.switchSourceFromApp(), tools: tools, models: models, editorWidth: 40}
	a.switchTool = owner
	a.submit("Preparing or switching AI tool…", func(core *Core) func(a *boardApp) {
		loaded, err := readLaunch(core)
		return func(a *boardApp) {
			// A result for a closed or replaced dialog is dropped.
			if a.switchTool != owner {
				return
			}
			if err != nil {
				a.finishedSwitch(switchRefused, err.Message)
				return
			}
			a.finishedSwitchLoad(loaded)
		}
	})
	if dropped != "" {
		a.say("Dropped the kept Switch tool draft for " + dropped + ".")
	}
}

// finishedSwitchLoad takes the host templates read for the open form.
func (a *boardApp) finishedSwitchLoad(loaded *launchLoaded) {
	if c := a.switchTool; c != nil && c.stage == switchForm {
		c.loaded = loaded
	}
}

// finishedSwitch takes a switch's outcome; a hidden result says so in the
// footer with its reopen key.
func (a *boardApp) finishedSwitch(kind switchResultKind, text string) {
	c := a.switchTool
	if c == nil {
		return
	}
	c.finish(kind, text)
	if !c.shown {
		first, _, _ := strings.Cut(c.result, "\n")
		a.notice = &boardNotice{text: first + " · " + a.switchToolReopenHint()}
	}
}

// switchToolClose: a loaded form or review hides and keeps its draft; a
// running switch hides and keeps going; a load or a result closes.
func (a *boardApp) switchToolClose() {
	c := a.switchTool
	if c == nil {
		return
	}
	if c.stage == switchReviewing || c.stage == switchForm && c.loaded != nil {
		c.shown = false
		return
	}
	if c.stage != switchPending {
		a.switchTool = nil
		return
	}
	c.shown = false
	name := "selected agent"
	if c.source != nil {
		name = c.source.name
	}
	a.say("⠋ Switching · " + name + ". " + a.switchToolReopenHint())
}

func (c *switchTool) lines() []string {
	name, driver, host, session := "selected agent", "unknown", "—", "—"
	if c.source != nil {
		name, driver, host, session = c.source.name, c.source.driver(), c.source.host(), c.source.session()
	}
	switch {
	case c.stage == switchForm && c.loaded == nil:
		return []string{"⠋ Loading · host templates…"}
	case c.stage == switchForm:
		return []string{"Switch " + name + " from " + driver, "", "AI tool", "", "", "Model", "", "",
			"←→ choose an observed tool/model, or type a value. Empty model uses the selected tool's policy."}
	case c.stage == switchReviewing:
		if c.review == nil {
			return nil
		}
		return c.review.lines()
	case c.stage == switchPending:
		return []string{"⠋ Switching · " + name + " to " + c.fields[0].String() + " in " + host + " / " + session + "…",
			"Waiting for the same UUID to report the requested running tool.", "Esc hides · the switch continues."}
	}
	return strings.Split(c.result, "\n")
}

func (a *boardApp) renderSwitchTool(buffer *tui.Buffer, body tui.Rect) {
	c := a.switchTool
	if c == nil || !c.shown {
		return
	}
	look := a.look
	modal := tui.Modal{Title: "Switch AI tool", Placement: tui.PlacementCenter}
	status := c.notice != nil
	wrap := func(width uint16) []string {
		var lines []string
		for _, line := range c.lines() {
			lines = append(lines, noteWrap(sanitize(clistyle.Escape(line)), int(max(width, 1)))...)
		}
		return lines
	}
	probe := modal.Areas(body, [2]uint16{100, 29}, true, status)
	statusRows := 0
	if status {
		statusRows = 1
	}
	areas := modal.Areas(body, [2]uint16{100, uint16(min(len(wrap(probe.Content.Width))+4+statusRows, 29))}, true, status)
	modal.Paint(areas, buffer, look.Theme, look.Depth)
	a.inputBand = &areas.Outer
	c.clearHits()
	content := areas.Content
	lines := wrap(content.Width)
	c.scroll.Update(content, len(lines), nil)
	offset := c.scroll.Offset()
	for i := 0; i < int(content.Height) && offset+i < len(lines); i++ {
		tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y+uint16(i), content.Width, 1), tui.StyledLine(lines[offset+i], look.role(clistyle.RoleText)))
	}
	loadedForm := c.stage == switchForm && c.loaded != nil
	readable := body.Height >= 10 && content.Width >= 34 && offset == 0 && len(lines) <= int(content.Height)
	if loadedForm {
		intro := len(noteWrap(c.lines()[0], int(content.Width)))
		for index := range c.fields {
			field := &c.fields[index]
			y := intro + 1 + index*3
			if y >= int(content.Height) {
				readable = false
				continue
			}
			rect := tui.NewRect(content.X+12, content.Y+uint16(y), satSub16(content.Width, 12), 1)
			c.fieldHits[index] = &rect
			role := clistyle.RoleText
			if c.focus == index {
				role = clistyle.RoleAccent
			}
			layout := field.Layout(rect.Width)
			layout.Paint(buffer, rect, 0, field.Selection(), look.role(role), look.selection())
			if c.focus == index {
				c.editorWidth = rect.Width
			}
			if field.IsEmpty() {
				placeholder := "remembered / default"
				if index == 0 {
					placeholder = "choose or type tool"
				}
				tui.PaintLeft(buffer, rect, tui.StyledLine(placeholder, look.role(clistyle.RoleMuted)))
			}
		}
		for index, field := range c.fieldHits {
			if field == nil || field.Y+1 >= content.Bottom() {
				continue
			}
			values := c.tools
			if index == 1 {
				values = append([]string{""}, c.models[c.fields[0].String()]...)
			}
			var choices []chipChoice
			for n, value := range values {
				current := index == 0 && c.source != nil && c.source.driver() == value
				text := " " + value + " "
				switch {
				case value == "":
					text = " default "
				case current:
					text = " " + value + " · current "
				}
				choices = append(choices, chipChoice{id: "choice-" + strconv.Itoa(n), text: text, gap: " ", actionable: true,
					selected: value == c.fields[index].String(), disabled: current})
			}
			for _, hit := range a.paintChips(buffer, tui.NewRect(field.X, field.Y+1, field.Width, 1), []chipGroup{{choices: choices}}, look.role(clistyle.RoleMuted), true) {
				for i, choice := range choices {
					if choice.id == hit.id {
						c.choices = append(c.choices, switchChoice{hit.area, index, values[i]})
						break
					}
				}
			}
		}
	}
	if position, ok := c.scroll.OverflowPosition(); ok {
		tui.PaintLeft(buffer, areas.Position, tui.StyledLine("Read · "+position, look.role(clistyle.RoleMuted)))
	}
	if c.notice != nil {
		tui.PaintLeft(buffer, areas.Status, tui.StyledLine(singleLine(*c.notice), look.role(clistyle.RoleWaiting)))
	}
	first, apply := "", ""
	switch c.stage {
	case switchForm:
		first = "Cancel"
		if loadedForm {
			apply = "Review"
		}
	case switchReviewing:
		first, apply = "Back", "Switch"
		if c.review != nil && c.review.outer == nil {
			apply = "Copy command"
		}
	case switchResult:
		first = "Close"
	}
	canApply := readable && apply != ""
	if canApply && c.stage == switchForm {
		_, problem := c.reviewFromFields()
		canApply = problem == ""
	}
	focus, hasFocus := c.focused()
	var buttons []tui.Button
	for _, control := range c.buttons() {
		var button tui.Button
		switch control {
		case controlFirst:
			button = tui.SecondaryButton(first)
		case controlDiscard:
			button = tui.SecondaryButton("Discard")
		case controlApply:
			if apply == "" {
				continue
			}
			button = tui.PrimaryButton(apply).WithEnabled(canApply)
		}
		buttons = append(buttons, button.WithFocused(hasFocus && focus == control))
	}
	row := tui.ButtonRow{Theme: look.Theme, Depth: look.Depth, Align: clistyle.AlignLeft, Active: true}
	hits := row.Paint(buffer, areas.Footer, buttons)
	for i, control := range c.buttons() {
		if i < len(hits) && buttons[i].IsEnabled() {
			c.controls[control] = hits[i]
		}
	}
	if c.stage == switchReviewing && c.review != nil && c.review.outer != nil {
		x := areas.Footer.X
		for _, hit := range hits {
			if hit != nil {
				x = max(x, hit.Right())
			}
		}
		x++
		if satSub16(areas.Footer.Right(), x) >= 14 {
			tui.PaintLeft(buffer, tui.NewRect(x, areas.Footer.Y, areas.Footer.Right()-x, 1), tui.StyledLine("c copy command", look.role(clistyle.RoleMuted)))
		}
	}
	if c.stage == switchPending {
		tui.PaintLeft(buffer, areas.Footer, tui.StyledLine(a.switchToolReopenHint(), look.role(clistyle.RoleMuted)))
	}
	c.readable = readable
}
