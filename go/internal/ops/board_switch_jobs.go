package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The switch dialog's keys and its launch (board/switch_tool/mod.rs
// switch_tool_event, load.rs launch).

// switchOutcome is a launch's answer for the dialog.
type switchOutcome struct {
	kind  switchResultKind
	text  string
	model *string
}

func unknownSwitch(detail string) switchOutcome {
	return switchOutcome{kind: switchUnknown, text: detail +
		"\nCheck the old agent and destination before retrying. Nothing was automatically relaunched or closed."}
}

// observed is a same-UUID row now running the requested driver where it was.
func (r *switchReview) observed(row any) bool {
	source := r.source
	if Path(row, "id") != source.id() || Path(row, "location", "host") != source.host() ||
		Path(row, "location", "session") != source.session() || Path(row, "runningDriver") != r.driver ||
		Path(row, "session", "unbound") == true {
		return false
	}
	if r.driver != source.driver() {
		return true
	}
	current, _ := Str(Path(row, "pane"))
	previous, _ := Str(source.observation.Get("pane"))
	return current != "" && previous != "" && current != previous
}

// launchSwitch runs the reviewed host command, then watches `tmt ls` for the
// relaunched member: a host failure can follow a partial launch.
func launchSwitch(core *Core, review *switchReview, budget time.Duration) (switchOutcome, *SquadError) {
	before, err := core.JSONWithin([]string{"ls"}, 5*time.Second)
	if err != nil {
		return switchOutcome{}, err
	}
	rows, ok := Arr(Path(before, "identities"))
	if !ok {
		return switchOutcome{}, launchUnavailable("Member observation unavailable; nothing launched.")
	}
	matched := false
	for _, row := range rows {
		matched = matched || Path(row, "id") == review.source.id() && review.source.sameRuntimeObservation(row)
	}
	if !matched {
		return switchOutcome{}, launchUnavailable("Selected member or session observation changed. Close and review again; nothing launched.")
	}
	outer := review.outer
	if outer == nil {
		return switchOutcome{}, launchUnavailable("Copy only; nothing launched.")
	}
	loaded, err := readLaunch(core)
	if err != nil {
		return switchOutcome{}, err
	}
	again, err := loaded.prepare(review.source.host(), review.source.session(), review.command)
	if err != nil {
		return switchOutcome{}, err
	}
	if loaded.executable != review.command[0] || !slicesEqual(again, outer) {
		return switchOutcome{}, launchUnavailable("Host launch changed; review again.")
	}
	until := time.Now().Add(budget)
	launchError := ""
	launched, failure := runBounded(outer[0], outer[1:], nil, min(budget, 10*time.Second), 65536)
	switch {
	case failure != nil:
		launchError = "Host command timed out or failed; a partial launch may exist."
	case !launched.success:
		launchError = "Host command failed; a partial launch may exist."
		if document, err := Decode([]byte(launched.stdout)); err == nil {
			if message, ok := Str(Path(document, "error", "message")); ok {
				launchError = message
			}
		}
	}
	for {
		remaining := time.Until(until)
		if remaining <= 0 {
			break
		}
		listed, err := core.JSONWithin([]string{"ls"}, min(remaining, 5*time.Second))
		if err != nil {
			return unknownSwitch(firstNonEmpty(launchError, err.Message)), nil
		}
		rows, _ := Arr(Path(listed, "identities"))
		for _, row := range rows {
			if !review.observed(row) {
				continue
			}
			model, hasModel := Str(Path(row, "resume", "observedModel", "model"))
			shown := "unavailable"
			var observed *string
			if hasModel {
				shown, observed = model, &model
			}
			return switchOutcome{kind: switchSwitched, model: observed, text: review.source.name + " is running " + review.driver +
				" in " + review.source.host() + " / " + review.source.session() + ".\nObserved model: " + shown +
				"\nName, UUID, notes and open requests stay."}, nil
		}
		time.Sleep(min(remaining, time.Second))
	}
	return unknownSwitch(firstNonEmpty(launchError, "No same-UUID running-driver observation arrived within the observation window.")), nil
}

func firstNonEmpty(first, second string) string {
	if first != "" {
		return first
	}
	return second
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}

// cycle steps the focused field through its choices (the tool or its model).
func (c *switchTool) cycle(back bool) {
	if c.focus > 1 {
		return
	}
	var options []string
	if c.focus == 0 {
		for _, tool := range c.tools {
			if c.source == nil || c.source.driver() != tool {
				options = append(options, tool)
			}
		}
	} else {
		options = append([]string{""}, c.models[c.fields[0].String()]...)
	}
	if len(options) == 0 {
		return
	}
	next := 0
	for index, option := range options {
		if option == c.fields[c.focus].String() {
			step := 1
			if back {
				step = len(options) - 1
			}
			next = (index + step) % len(options)
		}
	}
	c.fields[c.focus] = tui.NewEditor(options[next])
	if c.focus == 0 {
		c.fields[1].Clear()
	}
}

// switchToolKey is one key for the shown switch dialog.
func (a *boardApp) switchToolKey(key tui.KeyEvent) {
	c := a.switchTool
	c.clearHits()
	if key.Code.Kind == tui.KeyEsc {
		a.switchToolClose()
		return
	}
	if c.stage == switchPending {
		return
	}
	if key.Code == tui.CharKey('c') && c.stage == switchReviewing && !key.Modifiers.Intersects(tui.KeyModControl|tui.KeyModAlt) && c.review != nil {
		a.copyJob(c.review.copy(), copyDestination)
		return
	}
	form := c.stage == switchForm
	buttons := c.buttons()
	var activate *memberControl
	switch code := key.Code.Kind; {
	case code == tui.KeyEnter:
		if form && c.focus < 2 {
			c.focus++
		} else if control, ok := c.focused(); ok {
			activate = &control
		}
	case code == tui.KeyUp && form && c.focus > 0:
		c.focus = min(c.focus, 2) - 1
	case code == tui.KeyDown && form && c.focus < 2:
		c.focus++
	case (code == tui.KeyLeft || code == tui.KeyRight) && form && c.focus < 2:
		c.cycle(code == tui.KeyLeft)
	case (code == tui.KeyLeft || code == tui.KeyRight) && len(buttons) > 0:
		if _, ok := c.focused(); ok {
			base := 0
			if form {
				base = 2
			}
			step := 1
			if code == tui.KeyLeft {
				step = len(buttons) - 1
			}
			c.focus = base + (c.focus-base+step)%len(buttons)
		}
	case form && c.focus < 2:
		before := c.fields[0].String()
		c.fields[c.focus].Key(key, c.editorWidth, 1024)
		if c.fields[0].String() != before {
			c.fields[1].Clear()
		}
	}
	if activate != nil {
		a.switchToolActivate(*activate)
	}
}

func (a *boardApp) switchToolMouse(event tui.MouseEvent) {
	c := a.switchTool
	if !left(event, tui.MouseDown) {
		if c.scroll.Input(tui.Event{Kind: tui.EventMouse, Mouse: event}) {
			c.readable = false
			c.clearHits()
		}
		return
	}
	at := tui.Position{X: event.Column, Y: event.Row}
	if c.stage == switchForm {
		for _, choice := range c.choices {
			if choice.area.Contains(at) {
				c.focus = choice.field
				c.fields[c.focus] = tui.NewEditor(choice.value)
				if c.focus == 0 {
					c.fields[1].Clear()
				}
				c.clearHits()
				return
			}
		}
		for i, field := range c.fieldHits {
			if field != nil && field.Contains(at) {
				c.focus = i
				return
			}
		}
	}
	for i, r := range c.controls {
		if r != nil && r.Contains(at) {
			c.clearHits()
			a.switchToolActivate(memberControl(i))
			return
		}
	}
}

func (a *boardApp) switchToolActivate(control memberControl) {
	c := a.switchTool
	switch control {
	case controlDiscard:
		a.switchTool = nil
		return
	case controlFirst:
		// Back from the review to the form; Cancel hides the form; Close ends a result.
		if c.stage == switchReviewing {
			c.stage, c.focus = switchForm, 0
			return
		}
		a.switchToolClose()
		return
	}
	if !c.readable {
		return
	}
	switch c.stage {
	case switchForm:
		review, problem := c.reviewFromFields()
		if problem != "" {
			c.notice = &problem
			return
		}
		c.review, c.stage, c.focus, c.notice = review, switchReviewing, 0, nil
		c.scroll.Step(tui.Step{Kind: tui.StepTop})
	case switchReviewing:
		review := c.review
		if review == nil {
			return
		}
		if review.outer == nil {
			c.finish(switchCopyOnly, "Nothing ran. Run the command in a suitable host pane.")
			a.copyJob(review.copy(), copyDestination)
			return
		}
		c.stage, c.notice = switchPending, nil
		owner := c
		a.submit("Preparing or switching AI tool…", func(core *Core) func(a *boardApp) {
			outcome, err := launchSwitch(core, review, 90*time.Second)
			return func(a *boardApp) {
				if a.switchTool != owner {
					return
				}
				if err != nil {
					a.finishedSwitch(switchRefused, err.Message)
					return
				}
				a.finishedSwitch(outcome.kind, outcome.text)
			}
		})
	}
}
