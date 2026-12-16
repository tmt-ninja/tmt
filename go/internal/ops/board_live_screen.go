package ops

import (
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The live screen (conversation/screen.rs, screen_view.rs): `v` swaps the
// selected agent's chat for its visible pane, read through pane.screen about
// once a second while it is shown and never otherwise. It is output to look
// at; the composer stays the only way in.

const screenEveryMS = 1000

type screenKind int

const (
	screenPending screenKind = iota
	screenGone
	screenUnavailable
	screenShown
)

type screenObservation struct {
	kind   screenKind
	reason string
	rows   [][]clistyle.ForeignRun
	width  int
	readMS uint64
}

// readPaneScreen is one pane.screen read of identity.
func readPaneScreen(core *Core, identity string) screenObservation {
	if !canonicalIdentity(identity) {
		return screenObservation{kind: screenUnavailable, reason: "not an agent identity"}
	}
	value, err := core.APIWithin("pane.screen", Obj("identityId", identity), 3*time.Second)
	if err != nil {
		if err.Code == "PANE_NOT_FOUND" || err.Code == "NAME_NOT_FOUND" {
			return screenObservation{kind: screenGone}
		}
		return screenObservation{kind: screenUnavailable, reason: singleLine(err.Message)}
	}
	return paneScreenFrom(identity, value, nowMS())
}

func paneScreenFrom(identity string, value any, readMS uint64) screenObservation {
	id, _ := Str(Path(value, "identityId"))
	format, _ := Str(Path(value, "format"))
	text, ok := Str(Path(value, "text"))
	if id != identity || format != "ansi" && format != "plain" || !ok {
		return screenObservation{kind: screenUnavailable, reason: "the answer was not a pane screen"}
	}
	return shownScreen(text, readMS)
}

func shownScreen(text string, readMS uint64) screenObservation {
	rows := clistyle.ParseForeign(text)
	width := 0
	for _, row := range rows {
		width = max(width, clistyle.ForeignWidth(row))
	}
	return screenObservation{kind: screenShown, rows: rows, width: width, readMS: readMS}
}

// liveScreen is a session's screen state.
type liveScreen struct {
	observation screenObservation
	failed      *string
	dueMS       uint64
	round       uint64
	failures    uint
	pin         bool
}

// apply takes one read: a failure after a good screen keeps it, marked stale;
// each failure doubles the wait up to 8 s.
func (s *liveScreen) apply(observation screenObservation, now uint64) {
	s.round++
	s.failed = nil
	failed := observation.kind == screenUnavailable
	if failed {
		s.failures++
		s.dueMS = now + screenEveryMS<<min(s.failures, 3)
	} else {
		s.failures = 0
		s.dueMS = now + screenEveryMS
	}
	if failed && s.observation.kind == screenShown {
		reason := observation.reason
		s.failed = &reason
		return
	}
	s.observation = observation
}

func (s *liveScreen) title(width int, now uint64, clock *frameClock) string {
	title := "Live screen · reading"
	switch s.observation.kind {
	case screenGone:
		title = "Live screen · pane gone"
	case screenUnavailable:
		title = "Live screen · unavailable"
	case screenShown:
		clipped := ""
		if s.observation.width > width {
			clipped = " · clipped"
		}
		title = fmt.Sprintf("Live screen %d×%d%s · updated %s ago", s.observation.width, len(s.observation.rows), clipped, clock.age(now, s.observation.readMS))
	}
	if s.failed != nil {
		title += " · stale"
	}
	return title
}

// toggleScreen is `v`: the chat and the live screen swap places.
func (a *boardApp) toggleScreen() {
	state := &a.conversation
	state.screenMode = !state.screenMode
	// A text selection belongs to the chat; the screen is not selectable.
	state.selection = nil
	if state.active != nil {
		if session := state.sessions[*state.active]; session != nil {
			session.screen.dueMS, session.screen.pin = 0, true
		}
	}
}

// paneScreenRead is the read the shown screen wants next.
func (a *boardApp) paneScreenRead() (sessionKey, uint64, bool) {
	if !a.conversation.screenMode || !a.scrollVisible(PaneReplies) {
		return sessionKey{}, 0, false
	}
	target := a.conversationTarget()
	if target == nil {
		return sessionKey{}, 0, false
	}
	id, ok := Str(a.targetRow(*target).Get("id"))
	if !ok || !canonicalIdentity(id) {
		return sessionKey{}, 0, false
	}
	key := keyOf(a.viewerID(), id)
	due, round := uint64(0), uint64(0)
	if session := a.conversation.sessions[key]; session != nil {
		due, round = session.screen.dueMS, session.screen.round
	}
	return key, round, nowMS() >= due
}

func (a *boardApp) applyPaneScreen(key sessionKey, round uint64, observation screenObservation) {
	if wanted, wantedRound, due := a.paneScreenRead(); !due || wanted != key || wantedRound != round {
		return
	}
	a.conversation.session(key).screen.apply(observation, nowMS())
}

// screenJob is the shown screen's read when it is due.
func (a *boardApp) screenJob() (LaneJob, bool) {
	key, round, due := a.paneScreenRead()
	if !due || a.selected.screenAsked != nil && *a.selected.screenAsked == [2]any{key, round} {
		return LaneJob{}, false
	}
	asked := [2]any{key, round}
	a.selected.screenAsked = &asked
	identity := key.agent
	return LaneJob{slot: selectedSlot, work: func(core *Core) func(*boardApp) {
		observation := readPaneScreen(core, identity)
		return func(a *boardApp) { a.applyPaneScreen(key, round, observation) }
	}}, true
}

// renderScreen paints target's live screen in place of its exchanges.
func (a *boardApp) renderScreen(buffer *tui.Buffer, area tui.Rect, target OpsTarget) {
	id, ok := Str(a.targetRow(target).Get("id"))
	if !ok {
		return
	}
	key := keyOf(a.viewerID(), id)
	state := &a.conversation
	switched := state.active == nil || *state.active != key
	state.active, state.responseArea = &key, nil
	session := state.session(key)
	if switched {
		session.screen.pin = true
	}
	look := a.look
	say := func(text string) {
		a.showLines(buffer, PaneReplies, area, []tui.Line{tui.StyledLine(fit(text, int(area.Width)), look.role(clistyle.RoleMuted))})
	}
	screen := &session.screen
	switch screen.observation.kind {
	case screenPending:
		say("Reading the screen…")
	case screenGone:
		say("This pane is gone. Pick the agent again.")
	case screenUnavailable:
		say("The screen cannot be read: " + screen.observation.reason + ". Trying again.")
	default:
		lines := make([]tui.Line, 0, len(screen.observation.rows))
		for _, row := range screen.observation.rows {
			lines = append(lines, clipForeign(row, int(area.Width), look))
		}
		if screen.pin {
			// Opening the screen starts where a terminal's prompt is.
			a.scrolls[PaneReplies] = len(lines)
			screen.pin = false
		}
		a.showLines(buffer, PaneReplies, area, lines)
	}
}

// screenTitle is the rule above target's live screen.
func (a *boardApp) screenTitle(target OpsTarget, width int) string {
	id, _ := Str(a.targetRow(target).Get("id"))
	if session := a.conversation.sessions[keyOf(a.viewerID(), id)]; session != nil {
		return session.screen.title(width, nowMS(), &a.clock)
	}
	return "Live screen · reading"
}

func clipForeign(row []clistyle.ForeignRun, width int, look Look) tui.Line {
	used := 0
	var spans []tui.Span
	for _, run := range row {
		text := ""
		cut := false
		for _, r := range run.Text {
			size := clistyle.DisplayWidth(string(r))
			if used+size > width {
				cut = true
				break
			}
			used += size
			text += string(r)
		}
		if text != "" {
			spans = append(spans, tui.StyledSpan(text, tui.ForeignStyle(run.Attr, look.Depth)))
		}
		if cut {
			break
		}
	}
	return tui.LineFromSpans(spans...)
}
