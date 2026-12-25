package ops

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// What runs in the framed terminal, and what its keys do while nothing
// does. Core's answer and the stream's end decide it; the header, the lines
// over the screen and every way to type read it here.

type framedKind int

const (
	framedLive framedKind = iota
	framedPaused
	framedEnded
	framedStarting
	// framedAsks: the member shows after the person's yes.
	framedAsks
)

type framedState struct {
	kind framedKind
	// how the program ended, as Core words it.
	how string
	// member: an agent that can be started again. An extra terminal cannot.
	member bool
	// gone: its supervisor ended too, so no shell can open there.
	gone bool
	// failed is why the restart asked for here did not start it.
	failed string
}

// frameRestart is the restart the frame asked for, until the member's own
// operation tells how it goes.
type frameRestart struct {
	identity, id, failed string
	sentMS               uint64
}

const (
	// restartListedMS is how long a restart may take to reach the board's rows.
	restartListedMS = 20_000
	// typingGap: a key acts here only after this long without one, counted
	// from when the end was drawn. Before that it was meant for the program.
	typingGap = 700 * time.Millisecond
)

func (a *boardApp) framedState() framedState {
	identity, _ := a.terminal.framedIdentity()
	term, member := a.framedTerm()
	if !member {
		if view := a.terminalView(); view != nil && view.condition.kind == conditionExited {
			return framedState{kind: framedEnded, how: exitWords(view.condition.exit)}
		}
		return framedState{}
	}
	state := framedState{member: true, gone: term.gone}
	starting, failed := a.frameRestarting(identity)
	switch view := a.terminalView(); {
	case view != nil && view.condition.kind == conditionAsks:
		state.kind = framedAsks
	case term.paused:
		state.kind = framedPaused
	case term.ended == nil && term.shell && starting:
		state.kind = framedStarting
	case term.ended == nil:
		state.failed = failed
	case starting:
		state.kind = framedStarting
	default:
		state.kind, state.how, state.failed = framedEnded, *term.ended, failed
	}
	return state
}

// frameRestarting reads the member's restart: under way, or why the one asked
// for here failed.
func (a *boardApp) frameRestarting(identity string) (bool, string) {
	o := a.operationOf(identity)
	working := o != nil && (o.state == "queued" || o.state == "handoff" || o.state == "starting")
	asked := a.terminal.restart
	switch {
	case asked == nil || asked.identity != identity:
		return working, ""
	case asked.failed != "":
		return false, asked.failed
	case o != nil && o.id == asked.id && o.state == "failed":
		return false, refusalText(o.reason)
	case o != nil && o.id == asked.id:
		return working, ""
	}
	return working || a.nowMS < asked.sentMS+restartListedMS, ""
}

func exitWords(exit ptyprotocol.Exit) string {
	if exit.Kind == ptyprotocol.ExitSignal {
		return "signal " + itoa(int(exit.Value))
	}
	return "exit " + itoa(int(exit.Value))
}

type endedChoice struct {
	key   tui.KeyCode
	label [2]string
	hit   frameHit
}

func (s framedState) choices() []endedChoice {
	back := endedChoice{tui.KeyCode{Kind: tui.KeyEsc}, [2]string{"Esc", "Board"}, frameHit{kind: hitBack}}
	if s.kind == framedAsks {
		return []endedChoice{{tui.KeyCode{Kind: tui.KeyEnter}, [2]string{"⏎", "Show it"}, frameHit{kind: hitActivate}}, back}
	}
	if s.kind != framedEnded || !s.member {
		return []endedChoice{back}
	}
	choices := []endedChoice{
		{tui.KeyCode{Kind: tui.KeyEnter}, [2]string{"⏎", "Resume"}, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchResume}},
		{tui.CharKey('n'), [2]string{"n", "New conversation"}, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchNew}},
	}
	if !s.gone {
		choices = append(choices, endedChoice{tui.CharKey('s'), [2]string{"s", "Shell"}, frameHit{kind: hitRelaunch, relaunch: ptyprotocol.RelaunchShell}})
	}
	return append(choices, back)
}

// noProgram: the framed terminal has no program that takes input.
func (a *boardApp) noProgram() bool {
	kind := a.framedState().kind
	return a.isFramed() && (kind == framedEnded || kind == framedStarting || kind == framedAsks)
}

// choosesNow: the key answers what the frame offers. It does not belong to
// text that the end or the pause of the program interrupted.
func (a *boardApp) choosesNow(key tui.KeyEvent) bool {
	t := &a.terminal
	return key.Modifiers == tui.KeyModNone && t.endShown && time.Since(t.typedAt) >= typingGap
}

// showEnd notes when the end or the pause of the program was first drawn.
func (t *terminalTab) showEnd() {
	if !t.endShown {
		t.endShown, t.typedAt = true, time.Now()
	}
}

// endedKey is a key while no program takes it: a choice, or typing that the
// lines over the screen answer.
func (a *boardApp) endedKey(key tui.KeyEvent) bool {
	if !a.noProgram() || !a.choosesNow(key) {
		return false
	}
	for _, choice := range a.framedState().choices() {
		if choice.key == key.Code {
			a.frameAct(choice.hit)
			return true
		}
	}
	return false
}

// relaunchFramed starts a program in the framed member's terminal. An agent
// starts through `tmt restart`, as from Edit and Actions; a running one is
// replaced when its turn ends. A shell is ended first; agreed also ends what
// runs in it, which Core names and the frame asks about.
func (a *boardApp) relaunchFramed(kind ptyprotocol.RelaunchKind, agreed *frameAsk) {
	t := &a.terminal
	identity, _ := t.framedIdentity()
	state := a.framedState()
	if state.kind == framedStarting {
		return
	}
	t.setNotice(identity, nil)
	term, _ := a.framedTerm()
	ended := state.kind == framedEnded
	if kind == ptyprotocol.RelaunchShell {
		t.restart = nil
		a.frameCall("Opening a shell…", "terminal.relaunch", Obj("identityId", identity, "kind", "shell"), relaunchWithin)
		return
	}
	asked := &frameRestart{identity: identity, sentMS: a.nowMS}
	t.restart = asked
	request := restartRequest{identity: identity, fresh: kind == ptyprotocol.RelaunchNew, whenIdle: !ended && !term.shell}
	if agreed != nil {
		request = agreed.restart
		request.whenIdle, request.agreed = false, agreed.found
	}
	a.submit("", func(core *Core) func(*boardApp) {
		// Another viewer may have started it since the last answer, and a
		// restart would stop that agent. Without an answer nothing starts.
		var id string
		var held *terminalCheck
		var err *SquadError
		start := !ended
		if ended {
			start, err = stillEnded(core, identity)
		}
		if start {
			id, held, err = request.attempt(core)
		}
		return func(a *boardApp) {
			asked.id = id
			switch {
			case held != nil:
				a.terminal.restart = nil
				a.askRestart(request, held)
			case err != nil:
				asked.failed = refusalText(err.Message)
			}
			a.refreshWanted = true
			a.terminal.recheck(identity)
		}
	})
}

// Core's codes for a terminal that only a person's yes frees.
const terminalBusy, terminalSilentCode, terminalChanged = "TERMINAL_BUSY", "TERMINAL_SILENT", "TERMINAL_CHANGED"

func holdsTerminal(err *SquadError) bool {
	return err != nil && (err.Code == terminalBusy || err.Code == terminalSilentCode || err.Code == terminalChanged)
}

// terminalCheck is what Core found in a terminal. A question names it, and the
// yes sends seen back, so that Core ends nothing else.
type terminalCheck struct {
	running              []string
	ended, silent, shell bool
	seen                 any
}

func checkTerminal(core *Core, identity string) (*terminalCheck, *SquadError) {
	answer, err := core.APIWithin("terminal.reset", Obj("identityId", identity, "check", true), terminalResetWithin)
	if err != nil {
		return nil, err
	}
	found := &terminalCheck{ended: Path(answer, "reset") == true, silent: Path(answer, "silent") == true,
		shell: Path(answer, "shell") == true, seen: Path(answer, "seen")}
	names, _ := Arr(Path(answer, "running"))
	for _, each := range names {
		if text, ok := Str(each); ok {
			found.running = append(found.running, singleLine(text))
		}
	}
	return found, nil
}

func (c *terminalCheck) input(identity string) *Object {
	input := Obj("identityId", identity, "seen", c.seen)
	if c.silent {
		input.Set("silent", true)
	}
	return input
}

func namesOf(running []string) string {
	last := len(running) - 1
	if last < 1 {
		return strings.Join(running, "")
	}
	return strings.Join(running[:last], ", ") + " and " + running[last]
}

// lastTurn is what an end can cost.
const lastTurn = "The last turn may be lost. "

// frameAsk is one question over the framed terminal: what would be ended, and
// the choice that goes on.
type frameAsk struct {
	title, text, label string
	then               frameHit
	// restart is what goes on after the end, with the choices it was asked with.
	restart restartRequest
	// found is what the question names.
	found *terminalCheck
}

func (q *frameAsk) choices() []dialogChoice {
	return []dialogChoice{{"Cancel", frameHit{kind: hitDismiss}}, {q.label, frameHit{kind: hitConfirm, ask: q}}}
}

func (a *boardApp) askFramed(identity string, ask *frameAsk) {
	if framed, _ := a.terminal.framedIdentity(); framed == identity {
		a.terminal.setMenu(nil)
		a.terminal.ask, a.terminal.endShown = ask, false
	}
}

// heldText says what holds the terminal.
func (a *boardApp) heldText(identity string, found *terminalCheck) string {
	where := a.memberName(identity) + "'s terminal"
	names := cmp.Or(namesOf(found.running), "A program")
	switch {
	case found.silent:
		return "The terminal of " + a.memberName(identity) + " does not answer."
	case found.shell:
		return names + " runs in the shell of " + where + "."
	}
	return names + " runs in " + where + "."
}

// askRestart asks before a start ends what Core found in the terminal.
func (a *boardApp) askRestart(request restartRequest, found *terminalCheck) {
	label, kind := "End it and resume", ptyprotocol.RelaunchResume
	if request.fresh {
		label, kind = "End it and start new", ptyprotocol.RelaunchNew
	}
	text := a.heldText(request.identity, found)
	ask := &frameAsk{title: "The terminal is in use", text: strings.TrimSuffix(text, ".") + " and will end.", label: label,
		then: frameHit{kind: hitRelaunch, relaunch: kind}, restart: request, found: found}
	if found.silent {
		ask.title, ask.text = "No answer", text+" This ends it and its agent."
	}
	if found.silent || !found.shell {
		ask.text += " " + strings.TrimSpace(lastTurn)
	}
	a.askFramed(request.identity, ask)
}

// confirmFramed goes on with what the question was about.
func (a *boardApp) confirmFramed(ask *frameAsk) {
	a.terminal.ask = nil
	if ask.then.kind == hitRelaunch {
		a.relaunchFramed(ask.then.relaunch, ask)
		return
	}
	identity, _ := a.terminal.framedIdentity()
	a.frameCall("Resetting the terminal…", "terminal.reset", ask.found.input(identity), terminalResetWithin)
}

// terminalResetWithin is longer than Core takes to end a program that ignores
// its hangup.
const terminalResetWithin = 45 * time.Second

// resetFramed asks Core what runs in the framed terminal and names it before
// anything ends.
func (a *boardApp) resetFramed() {
	identity, _ := a.terminal.framedIdentity()
	name := a.terminalMemberName()
	a.submit("", func(core *Core) func(*boardApp) {
		found, err := checkTerminal(core, identity)
		return func(a *boardApp) {
			if framed, _ := a.terminal.framedIdentity(); framed != identity {
				return
			}
			if err != nil {
				a.terminal.restart = &frameRestart{identity: identity, failed: a.noticeNames(refusalText(err.Message))}
				return
			}
			if found.ended {
				a.say("Nothing runs in this terminal. Choose what to start.")
				a.terminal.recheck(identity)
				return
			}
			running := found.running
			if found.shell {
				running = append(slices.Clone(running), "the shell")
			}
			what := cmp.Or(namesOf(running), "the program in it")
			text := "This ends " + what + ". "
			if found.silent {
				text = "The terminal does not answer. This ends it and everything in it. "
			}
			if found.silent || !found.shell {
				text += lastTurn
			}
			a.askFramed(identity, &frameAsk{title: "Reset terminal", text: text + name + " stays, with its conversation, notes and messages. Then choose Resume, New or a shell.",
				label: "Reset terminal", then: frameHit{kind: hitReset}, found: found})
		}
	})
}

// stillEnded: Core still reports no agent in the member's terminal. An error
// says that Core did not tell.
func stillEnded(core *Core, identity string) (bool, *SquadError) {
	unknown := func(reason string) (bool, *SquadError) {
		return false, newError("SQUAD_CORE_INVALID", "TMT could not check whether an agent runs there: "+reason)
	}
	now := locateMember(core, identity)
	switch now.kind {
	case locatedFailed:
		return unknown(now.failed)
	case locatedStream:
		return now.term.ended != nil, nil
	}
	listed, err := core.JSON("ls")
	if err != nil {
		return unknown(err.Message)
	}
	rows, _ := Arr(Path(listed, "identities"))
	for _, row := range rows {
		if Path(row, "id") == identity {
			host, bound := Str(Path(row, "location", "host"))
			return !bound || host == builtInHost, nil
		}
	}
	return false, nil
}

// paintEnded is what the terminal says while no program takes its keys: the
// lines over the top of the last screen. Scrolling up moves them to its end,
// so every row of it can be read.
func (a *boardApp) paintEnded(buffer *tui.Buffer, area tui.Rect, state framedState, name string) {
	look := a.look
	identity, _ := a.terminal.framedIdentity()
	_, refused := a.terminal.inputNotice(identity)
	glyph := cardGlyph{a.asciiGlyphs}
	has := name + " has ended"
	if state.how != "" {
		has += " (" + state.how + ")"
	}
	text, role := clistyle.MarkOffline.Symbol()+" "+has+".", clistyle.RoleText
	elsewhere := ""
	switch {
	case state.kind == framedAsks:
		text, elsewhere = a.activateWords(name)
		if refused {
			text = "Not sent. " + text
		}
		text, role = glyph.pick("◆", "*")+" "+text, clistyle.RoleWaiting
	case state.kind == framedStarting && refused:
		text, role = glyph.pick("◆", "*")+" Not sent: "+name+" is still starting.", clistyle.RoleWaiting
	case state.kind == framedStarting:
		text = glyph.pick("◌", "o") + " Starting " + name + "…"
	case refused:
		text, role = glyph.pick("◆", "*")+" Not sent: "+has+". Choose a key below.", clistyle.RoleWaiting
	case state.failed != "":
		text, role = clistyle.MarkFailed.Symbol()+" Not started: "+state.failed, clistyle.RoleBlocked
	}
	band := look.role(clistyle.RoleTrack)
	a.terminal.showEnd()
	lines := []string{fit(text, int(satSub16(area.Width, 1)))}
	if role == clistyle.RoleBlocked || state.kind == framedAsks {
		lines = reasonRows(text, int(satSub16(area.Width, 2)), int(area.Height)-1)
	}
	height := uint16(len(lines)) + 1
	if a.terminal.lifted && area.Height > height {
		area.Y = area.Bottom() - height
	}
	rows := tui.NewRect(area.X, area.Y, area.Width, min(area.Height, height))
	buffer.Clear(rows)
	buffer.SetStyle(rows, band)
	for index, line := range lines {
		tui.PaintLeft(buffer, tui.NewRect(area.X, area.Y+uint16(index), area.Width, 1), tui.StyledLine(" "+line, look.role(role).Patch(band)))
	}
	if rows.Height < height {
		return
	}
	x := area.X + 1
	for _, choice := range state.choices() {
		width := uint16(clistyle.DisplayWidth(choice.label[0] + " " + choice.label[1]))
		if x+width > area.Right() {
			break
		}
		hit := tui.NewRect(x, rows.Bottom()-1, width, 1)
		tui.PaintLeft(buffer, hit, tui.Line{Spans: []tui.Span{tui.StyledSpan(choice.label[0], look.role(clistyle.RoleKeycap)),
			tui.StyledSpan(" "+choice.label[1], look.role(clistyle.RoleText).Patch(band))}})
		a.terminal.addHit(hit, choice.hit)
		x += width + 3
	}
	if elsewhere != "" && x < area.Right() {
		tui.PaintLeft(buffer, tui.NewRect(x, rows.Bottom()-1, area.Right()-x, 1),
			tui.StyledLine(fit(elsewhere, int(area.Right()-x)), look.role(clistyle.RoleMuted).Patch(band)))
	}
}
