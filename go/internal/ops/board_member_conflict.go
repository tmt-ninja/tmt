package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// memberConflict is a member whose process still runs in its recorded pane
// while the pane no longer carries its mark (Core's `conflict`): nothing may
// start it again, and nextStep, run in that pane, settles it.
type memberConflict struct{ pane, nextStep string }

func readMemberConflict(row any) *memberConflict {
	pane, _ := Str(Path(row, "conflict", "pane"))
	nextStep, _ := Str(Path(row, "conflict", "nextStep"))
	if pane == "" || nextStep == "" {
		return nil
	}
	return &memberConflict{singleLine(pane), nextStep}
}

func (a *boardApp) conflictOf(identity string) *memberConflict {
	agent, ok := a.references.agents[identity]
	if !ok {
		return nil
	}
	return readMemberConflict(agent.parameters)
}

// conflictLabel is waiting for a member in conflict, whatever its agent does.
func (a *boardApp) conflictLabel(identity string, observed activityLabel) activityLabel {
	if a.conflictOf(identity) == nil {
		return observed
	}
	return activityLabel{state: "waiting"}
}

func (c *memberConflict) step() string {
	return "Run in pane " + c.pane + ": " + singleLine(c.nextStep)
}

// line is the reason and the step in width cells. A narrow line drops
// the reason: the command is of use only whole.
func (c *memberConflict) line(width int) string {
	command := singleLine(c.nextStep)
	for _, text := range []string{"Pane " + c.pane + " lost its mark. Run there: " + command, c.step()} {
		if clistyle.DisplayWidth(text) <= width {
			return text
		}
	}
	return c.pane + ": " + command
}

// refusal answers a key or a form that would reach or start the member. The
// command comes first: a narrow bottom line cuts the end.
func (c *memberConflict) refusal() string { return c.step() + " · the pane lost its mark" }

// conflictLine is the state, the reason and the next step, for the member's header.
func (a *boardApp) conflictLine(c *memberConflict, width int) tui.Line {
	state, _ := a.operationState(&memberOperation{state: "needs_you"}, width)
	room := width - state.Width() - 3
	return tui.LineFromSpans(append([]tui.Span{tui.RawSpan(" ")}, append(state.Spans,
		tui.StyledSpan("  "+c.line(room), a.role(clistyle.RoleText)))...)...)
}

// choice copies the next step: the one thing Actions can do for it.
func (c *memberConflict) choice() boardMenuEntry {
	return boardMenuEntry{kind: choiceAction, label: "Copy the command for pane " + c.pane,
		discover: func(a *boardApp) { a.copyJob(c.nextStep, copyDestination) }}
}
