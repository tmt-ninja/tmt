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

func (c *memberConflict) step() string {
	return "Run in pane " + c.pane + ": " + singleLine(c.nextStep)
}

// refusal answers a key or a form that would reach or start the member. The
// command comes first: a narrow bottom line cuts the end.
func (c *memberConflict) refusal() string {
	return c.step() + " · it still runs there, without its mark"
}

// conflictLine is the reason with the next step, for the member's header.
func (a *boardApp) conflictLine(c *memberConflict, width int) tui.Line {
	state, _ := a.operationState(&memberOperation{state: "needs_you"}, width)
	return tui.LineFromSpans(append([]tui.Span{tui.RawSpan(" ")}, append(state.Spans,
		tui.StyledSpan("  "+c.step(), a.role(clistyle.RoleText)))...)...)
}

// choice copies the next step: the one thing Actions can do for it.
func (c *memberConflict) choice() boardMenuEntry {
	return boardMenuEntry{kind: choiceAction, label: "Copy the command for pane " + c.pane,
		discover: func(a *boardApp) { a.copyJob(c.nextStep, copyDestination) }}
}
