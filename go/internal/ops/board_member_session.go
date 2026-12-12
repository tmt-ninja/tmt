package ops

import (
	"strconv"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The member Session modal's drawing (member_session/surface.rs). Opening
// it, the public read, the picker keys and the resume or move commands are
// the Terminal slice's; this paints the held controller state.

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
type sessionObserved struct{ preset *string }

// memberSession is the open controller's held state.
type memberSession struct {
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
	if s.evidence.isUnbound() {
		return []sessionRow{{"close", "Close", false}, {"copy", "Copy command", unavailable}}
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
	lines = append(lines, evidence.lines(a.nowMS, last)...)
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
	for index, text := range s.notes(a) {
		notes = append(notes, map[string]any{"id": "note:" + strconv.Itoa(index), "text": singleLine(text)})
	}
	recovery := []any{}
	if s.evidence.isUnbound() {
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
	case s.evidence.isUnbound():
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
	s.ui.render(memberSessionFile, memberSessionTemplate(s.evidence.isUnbound()), map[string]any{
		"rows": rows, "notes": notes, "recovery": recovery, "query": "", "status": singleLine(status), "footer": footer,
	}, buffer, a.look, body)
}
