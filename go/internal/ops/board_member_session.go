package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Member Session keeps the exact observation and argv reviewed on screen
// until the board has restored the terminal for foreground handoff.

const memberSessionFile = "ops.member-session.xml"

const memberSessionMarkup = `<tmt-view version="1"><tmt-modal id="member-session" title="Session" placement="center" class="w-110 h-32"><tmt-scroll id="body"><tmt-repeat each="$.notes" as="note"><tmt-text id-bind="note.id" bind="note.text" wrap="true"/></tmt-repeat><tmt-repeat each="$.recovery" as="note"><tmt-text id-bind="note.id" bind="note.text" token="muted" wrap="true"/></tmt-repeat><tmt-list id="choices" bind="$.rows" empty=""><tmt-row class="flex-row gap-1"><tmt-text bind="row.cursor" class="w-1 shrink-0"/><tmt-text bind="row.label" wrap="true"/></tmt-row></tmt-list></tmt-scroll><tmt-text slot="status" bind="$.status" token="waiting" wrap="true"/><tmt-text slot="footer" bind="$.footer" token="muted" wrap="true"/></tmt-modal></tmt-view>`

var memberSessionTemplates = struct {
	once           [2]sync.Once
	sized, unbound *tui.SurfaceTemplate[struct{}]
}{}

func memberSessionTemplate(unbound bool) *tui.SurfaceTemplate[struct{}] {
	index := map[bool]int{false: 0, true: 1}[unbound]
	memberSessionTemplates.once[index].Do(func() {
		schema := pickerSchema([]string{"cursor", "label"}, nil)
		schema.Fields["recovery"] = schema.Fields["notes"]
		markup := memberSessionMarkup
		if unbound {
			markup = strings.Replace(markup, `class="w-110 h-32"`, `class="w-110"`, 1)
			memberSessionTemplates.unbound = compilePicker(memberSessionFile, markup, schema)
		} else {
			memberSessionTemplates.sized = compilePicker(memberSessionFile, markup, schema)
		}
	})
	if unbound {
		return memberSessionTemplates.unbound
	}
	return memberSessionTemplates.sized
}

// sessionObserved is the public read's result.
type sessionObserved struct {
	preset            *string
	program, launcher string
}

// memberSession is the open controller's held state.
type memberSession struct {
	target       OpsTarget
	readable     bool
	identity     string
	evidence     sessionEvidence
	loaded       *sessionObserved
	loadFailed   *string
	confirmation *sessionCommand
	recovery     *string
	status       *string
	ui           *pickerState
}

// sessionCommand is a reviewed resume or move command.
type sessionCommand struct {
	exec reloadLauncher
	line string
	move bool
}

type sessionRow struct {
	id, label string
	disabled  bool
}

func (s *memberSession) rows() []sessionRow {
	if s.confirmation != nil {
		return []sessionRow{{"cancel", "Cancel", false}, {"confirm", "Close board and continue", false}}
	}
	unavailable := !s.evidence.remembered() || s.loaded == nil
	if s.evidence.settledInPane() {
		return []sessionRow{{"close", "Close", false}, {"copy", "Copy command", unavailable && s.evidence.conflict == nil}}
	}
	return []sessionRow{{"close", "Close", false}, {"resume", "Resume here…", unavailable}, {"move", "Move here…", unavailable}}
}

func (s *memberSession) listRows() []tui.ListRow {
	var rows []tui.ListRow
	for _, row := range s.rows() {
		rows = append(rows, tui.ListRow{ID: row.id, Disabled: row.disabled})
	}
	return rows
}

func (s *memberSession) notes(a *boardApp) []string {
	if command := s.confirmation; command != nil {
		lines := []string{
			"Identity UUID: " + s.identity,
			"Destination: this board pane. The board closes here before the command starts.",
			"Command: " + command.line,
			"Core checks the remembered session again and may refuse. No automatic retry or fresh launch.",
		}
		if command.move {
			lines = append(lines, "Move may stop the verified old agent: one TERM, up to three seconds, no force-kill.")
		}
		return lines
	}
	lines := []string{"Identity UUID: " + s.identity}
	evidence := s.evidence
	if s.loadFailed != nil {
		evidence.err = s.loadFailed
	}
	var last *uint64
	if member, ok := a.snapshot().Roster.Members[s.identity]; ok {
		last = member.Activity.LastMS
	}
	lines = append(lines, evidence.lines(a.nowMS, last, &a.clock)...)
	switch {
	case s.loadFailed != nil:
	case s.loaded == nil:
		lines = append(lines, "Loading session… you can cancel while the public read finishes.")
	case s.loaded.preset != nil:
		lines = append(lines, "Launch preset: "+*s.loaded.preset+" (preset only; not current resumability)")
	default:
		lines = append(lines, "Launch preset: none associated; Core checks the registered driver at launch.")
	}
	if s.recovery != nil {
		lines = append(lines, "Command: "+*s.recovery)
	}
	return lines
}

func (a *boardApp) renderMemberSession(buffer *tui.Buffer, body tui.Rect) {
	s := a.memberSession
	if s == nil {
		return
	}
	if s.ui == nil {
		s.ui = newPickerState(s.listRows())
	}
	s.ui.reconcile(s.listRows())
	var notes []any
	lines := s.notes(a)
	for index, text := range lines {
		notes = append(notes, map[string]any{"id": sessionNoteID(index, text), "text": singleLine(text)})
	}
	recovery := []any{}
	if s.evidence.settledInPane() {
		recovery = append(recovery, map[string]any{"id": "recovery:unbound", "text": "Run it in the agent's pane"})
	}
	selected, _ := s.ui.list.Selected()
	var rows []any
	for _, row := range s.rows() {
		cursor := " "
		if row.id == selected {
			cursor = "›"
		}
		rows = append(rows, map[string]any{"id": row.id, "label": row.label, "disabled": row.disabled, "cursor": cursor})
	}
	short := buffer.Area.Height < 16
	footer := "↑↓ select · Enter review · Esc close"
	switch {
	case short && s.confirmation != nil:
		footer = "Esc cancel · c copy command · enlarge to continue"
	case s.confirmation != nil:
		footer = "Esc cancel · c copy command · ↑↓ select · Enter continue"
	case s.evidence.settledInPane():
		footer = "↑↓ select · Enter copy · Esc close"
	}
	status := ""
	switch {
	case s.status != nil:
		status = *s.status
	case short && s.loaded == nil && s.loadFailed == nil:
		status = "Loading session…"
	case short:
		status = "Enlarge terminal to read session details."
	}
	if short {
		body = buffer.Area
	}
	if notes == nil {
		notes = []any{}
	}
	s.ui.render(memberSessionFile, memberSessionTemplate(s.evidence.settledInPane()), map[string]any{
		"rows": rows, "notes": notes, "recovery": recovery, "query": "", "status": singleLine(status), "footer": footer,
	}, buffer, a.look, body)
	s.readable = s.confirmation != nil && s.ui.reviewReadable(lines, sessionNoteID, "confirm")
}

func sessionNoteID(index int, _ string) string { return "note:" + strconv.Itoa(index) }

func observeSession(core *Core, id string) (*sessionObserved, *string) {
	value, err := core.ResumeShow(id)
	if err != nil {
		return nil, &err.Message
	}
	doc, ok := value.(*Object)
	launch := Path(value, "launch")
	preset := nonEmpty(Path(launch, "executable"))
	if !ok || nonEmpty(Path(value, "identity")) == nil || !doc.Has("launch") || launch != nil && preset == nil {
		msg := "Session preset observation unavailable."
		return nil, &msg
	}
	program := core.Executable()
	if !utf8.ValidString(program) || strings.IndexFunc(program, unicode.IsControl) >= 0 {
		msg := "The Core executable path cannot be represented as one copyable command line."
		return nil, &msg
	}
	return &sessionObserved{preset: preset, program: program, launcher: DisplayExecutable(program, invoke.Getenv("PATH"))}, nil
}

func (s *memberSession) command(move bool) *sessionCommand {
	args := []string{"resume"}
	if move {
		args = append(args, "--move")
	}
	args = append(args, "--", s.identity)
	return &sessionCommand{line: ShellLine(append([]string{s.loaded.launcher}, args...)), move: move, exec: reloadLauncher{program: s.loaded.program, args: args}}
}

func (a *boardApp) openMemberSession() {
	target := a.selectedMember()
	if target == nil || a.input != nil || a.searching || a.overlayOpen() {
		a.say("Select a visible agent before opening Session.")
		return
	}
	s := &memberSession{target: *target, identity: target.Identity, evidence: a.memberSessionEvidence(target.Identity)}
	if conflict := s.evidence.conflict; conflict != nil {
		s.recovery = &conflict.nextStep
	}
	a.memberSession = s
	a.submit("", func(core *Core) func(*boardApp) {
		observed, failure := observeSession(core, s.identity)
		return func(a *boardApp) {
			if a.memberSession != s || !a.sessionCurrent(s) {
				return
			}
			s.loaded, s.loadFailed, s.ui = observed, failure, nil
			if observed != nil && s.evidence.conflict == nil && s.evidence.isUnbound() && s.evidence.remembered() {
				s.recovery = &s.command(false).line
			}
		}
	})
}

func (a *boardApp) sessionCurrent(s *memberSession) bool {
	if s.loadFailed != nil {
		return false
	}
	if target := a.selectedMember(); target != nil && *target == s.target && reflect.DeepEqual(s.evidence, a.memberSessionEvidence(s.identity)) {
		return true
	}
	msg := "Selected member or session observation changed. Close and reopen Session."
	s.loadFailed = &msg
	s.loaded, s.confirmation, s.recovery, s.ui, s.status = nil, nil, nil, nil, nil
	s.readable = false
	return false
}

func (a *boardApp) memberSessionEvent(event tui.Event) {
	s := a.memberSession
	a.sessionCurrent(s)
	if event.Kind == tui.EventKey {
		if event.Key.Code.Kind == tui.KeyEsc {
			if s.confirmation != nil {
				s.cancelReview()
			} else {
				a.memberSession = nil
			}
			return
		}
		if key, _ := eventName(event.Key); key == "c" && s.confirmation != nil {
			a.copyJob(s.confirmation.line, copyDestination)
			return
		}
	}
	if s.ui == nil {
		return
	}
	input := s.ui.input(event)
	if input == nil || input.Kind != tui.PickerInputEvent || input.Event.Kind != tui.PickerConfirm {
		return
	}
	switch choice := input.Event.Value; choice {
	case "close":
		a.memberSession = nil
	case "cancel":
		s.cancelReview()
	case "copy":
		if s.recovery != nil {
			a.copyJob(*s.recovery, copyDestination)
		}
	case "resume", "move":
		if s.loaded != nil && s.evidence.remembered() && !s.evidence.settledInPane() {
			s.confirmation = s.command(choice == "move")
			s.ui = nil
			s.readable = false
		}
	case "confirm":
		if reason := a.handoffBlocker(); reason != "" {
			s.status = &reason
			s.readable = false
		} else if s.readable && s.confirmation != nil {
			a.handoff = &s.confirmation.exec
			a.quit = true
		}
	}
}

func (s *memberSession) cancelReview() {
	s.confirmation, s.status, s.ui = nil, nil, nil
	s.readable = false
}

func (a *boardApp) handoffBlocker() string {
	unsent := append(a.unsentMessages(), a.unsent()...)
	switch {
	case a.input != nil:
		return "Keep or send the conversation draft before closing this board."
	case len(unsent) > 0:
		return "Send, save or discard " + unsent[0] + " before closing this board."
	case a.inFlight > 0:
		return "Wait for the pending action before closing this board."
	case a.loading || a.pendingResume != nil || a.pendingTyping != nil:
		return "Wait for the pending board refresh before closing this board."
	}
	return ""
}
