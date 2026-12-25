package ops

import (
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// After a reboot the built-in host's members are offline with no pane to
// type `tmt resume` in (board/offline_resume). The board reads the
// built-in capture once per run and asks once whether to resume them; each
// choice is one `terminal.relaunch` on the action lane, one at a time.

type relaunchKind int

const (
	relaunchResume relaunchKind = iota
	relaunchNew
)

// capturedMember is one member the capture names, with Core's word for
// what a restore would do now.
type capturedMember struct{ identity, name, action string }

// offlineOffline are the capture's actions the dialog lists.
var offlineOffline = []string{"resumable", "stale_requires_retry", "no_remembered_session", "folder_missing"}

type rowState int

const (
	rowIdle rowState = iota
	rowQueued
	rowRunning
	rowDone
	rowFailed
)

type offlineRow struct {
	member  capturedMember
	now     rowState
	kind    relaunchKind
	message string
}

// offers: Resume needs a remembered conversation; New needs a folder.
func (r *offlineRow) offers(kind relaunchKind) bool {
	if kind == relaunchResume {
		return r.member.action == "resumable" || r.member.action == "stale_requires_retry"
	}
	return r.member.action != "folder_missing"
}

func (r *offlineRow) choosable() bool { return r.now == rowIdle }

type offlineDialog struct {
	rows     []offlineRow
	selected int
	shown    bool
	state    tui.DialogState
}

func offlineButtons(resumeAll bool) []tui.Button {
	return []tui.Button{tui.PrimaryButton("Resume all").WithEnabled(resumeAll), tui.SecondaryButton("Not now")}
}

func (d *offlineDialog) choose(index int, kind relaunchKind) bool {
	if index >= len(d.rows) || !d.rows[index].choosable() || !d.rows[index].offers(kind) {
		return false
	}
	d.rows[index].now, d.rows[index].kind = rowQueued, kind
	return true
}

// resumeAllAvailable: no row waits for Core and some row can still resume.
func (d *offlineDialog) resumeAllAvailable() bool {
	any := false
	for index := range d.rows {
		row := &d.rows[index]
		if row.now == rowQueued || row.now == rowRunning {
			return false
		}
		any = any || row.choosable() && row.offers(relaunchResume)
	}
	return any
}

func (d *offlineDialog) resumeAll() {
	if !d.resumeAllAvailable() {
		return
	}
	for index := range d.rows {
		d.choose(index, relaunchResume)
	}
}

type offlineResume struct {
	asked, reading bool
	dialog         *offlineDialog
}

func (o *offlineResume) running() bool {
	if o.reading {
		return true
	}
	if o.dialog != nil {
		for _, row := range o.dialog.rows {
			if row.now == rowRunning {
				return true
			}
		}
	}
	return false
}

// offlineResumeStart is the capture read, once per board run.
func (a *boardApp) offlineResumeStart() bool {
	if a.offline.asked {
		return false
	}
	a.offline.asked, a.offline.reading = true, true
	return true
}

// offlineResumeCaptured opens the dialog on what the capture named offline;
// a failed read shows nothing.
func (a *boardApp) offlineResumeCaptured(members []capturedMember, err *SquadError) {
	a.offline.reading = false
	if err != nil {
		return
	}
	var rows []offlineRow
	for _, member := range members {
		if contains(offlineOffline, member.action) {
			rows = append(rows, offlineRow{member: member})
		}
	}
	if len(rows) > 0 {
		a.offline.dialog = &offlineDialog{rows: rows, shown: true, state: tui.NewDialogState(nil, offlineButtons(true))}
		a.openedItself()
	}
}

// offlineResumeOffer is the lane's next relaunch: the next chosen row.
func (a *boardApp) offlineResumeOffer() (string, relaunchKind, bool) {
	if a.offline.running() || a.offline.dialog == nil {
		return "", 0, false
	}
	for index := range a.offline.dialog.rows {
		if row := &a.offline.dialog.rows[index]; row.now == rowQueued {
			row.now = rowRunning
			return row.member.identity, row.kind, true
		}
	}
	return "", 0, false
}

// offlineResumeRelaunched takes one relaunch's answer.
func (a *boardApp) offlineResumeRelaunched(identity string, kind relaunchKind, err *SquadError) {
	d := a.offline.dialog
	if d == nil {
		return
	}
	index := -1
	for i := range d.rows {
		if d.rows[i].member.identity == identity {
			index = i
		}
	}
	if index < 0 {
		return
	}
	switch {
	case err == nil:
		d.rows[index].now, d.rows[index].kind = rowDone, kind
	case err.Code == "TERMINAL_RELAUNCH_UNSUPPORTED":
		// Core cannot relaunch it here (a binding on another host): the row goes.
		d.rows = append(d.rows[:index], d.rows[index+1:]...)
		if d.selected >= len(d.rows) {
			d.selected = max(len(d.rows)-1, 0)
		}
	default:
		d.rows[index].now, d.rows[index].message = rowFailed, singleLine(err.Message)
	}
	if len(d.rows) == 0 {
		a.offline.dialog = nil
	}
}

// offlineResumeKey is a content key on the shown dialog.
func (a *boardApp) offlineResumeKey(key string) {
	d := a.offline.dialog
	if d == nil {
		return
	}
	last := max(len(d.rows)-1, 0)
	switch key {
	case "up":
		d.selected = max(d.selected-1, 0)
	case "down":
		d.selected = min(d.selected+1, last)
	case "home":
		d.selected = 0
	case "end":
		d.selected = last
	case "enter":
		d.choose(d.selected, relaunchResume)
	case "n":
		d.choose(d.selected, relaunchNew)
	case "a":
		d.resumeAll()
	}
}

const (
	offlineTitle = "Resume offline members"
	offlineIntro = "These members ran on the built-in host and are offline now. Resume continues each one's last conversation."
	offlineWidth = 84
)

func offlineStatus(row *offlineRow) (string, clistyle.Role) {
	switch {
	case row.now == rowIdle && row.member.action == "resumable":
		return "", clistyle.RoleMuted
	case row.now == rowIdle:
		return recoveryMemberAction(row.member.action), clistyle.RoleWaiting
	case row.now == rowQueued:
		return "Waiting…", clistyle.RoleDim
	case row.now == rowRunning && row.kind == relaunchResume:
		return "Resuming…", clistyle.RoleWaiting
	case row.now == rowRunning:
		return "Starting a new session…", clistyle.RoleWaiting
	case row.now == rowDone && row.kind == relaunchResume:
		return clistyle.MarkDone.Symbol() + " Resumed", clistyle.RoleWorking
	case row.now == rowDone:
		return clistyle.MarkDone.Symbol() + " New session started", clistyle.RoleWorking
	}
	return clistyle.MarkFailed.Symbol() + " " + row.message, clistyle.RoleBlocked
}

// offlineHints: the selected row's keys, Resume all while available, Esc.
func offlineHints(d *offlineDialog) [][2]string {
	hints := [][2]string{{"↑↓", "select"}}
	if d.selected < len(d.rows) && d.rows[d.selected].choosable() {
		row := &d.rows[d.selected]
		if row.offers(relaunchResume) {
			hints = append(hints, [2]string{"⏎", "resume"})
		}
		if row.offers(relaunchNew) {
			hints = append(hints, [2]string{"n", "new session"})
		}
	}
	if d.resumeAllAvailable() {
		hints = append(hints, [2]string{"a", "resume all"})
	}
	return append(hints, [2]string{"esc", "not now"})
}

// fitOfflineHints drops `↑↓ select` first, then the row's keys; Esc stays.
func fitOfflineHints(hints [][2]string, width int) [][2]string {
	wide := func() int {
		total := 2 * max(len(hints)-1, 0)
		for _, hint := range hints {
			total += utf8.RuneCountInString(hint[0]) + 1 + utf8.RuneCountInString(hint[1])
		}
		return total
	}
	for len(hints) > 1 && wide() > width {
		at := len(hints) - 2
		if hints[0][0] == "↑↓" {
			at = 0
		}
		hints = append(hints[:at:at], hints[at+1:]...)
	}
	return hints
}

func (a *boardApp) renderOfflineResume(buffer *tui.Buffer, body tui.Rect) {
	d := a.offline.dialog
	if d == nil || !d.shown {
		return
	}
	look := a.look
	width := min(offlineWidth, int(body.Width))
	inner := max(width-4, 1)
	nameWidth := 0
	for _, row := range d.rows {
		nameWidth = max(nameWidth, utf8.RuneCountInString(row.member.name))
	}
	nameWidth = min(nameWidth, inner/3)
	indent := 4 + nameWidth + 2
	reasonWidth := max(inner-indent, 1)
	type wrappedRow struct {
		lines []string
		role  clistyle.Role
	}
	var lines []wrappedRow
	rowLines := 0
	for index := range d.rows {
		words, role := offlineStatus(&d.rows[index])
		wrapped := []string{""}
		if words != "" {
			wrapped = noteWrap(words, reasonWidth)
		}
		lines = append(lines, wrappedRow{wrapped, role})
		rowLines += len(wrapped)
	}
	intro := noteWrap(offlineIntro, inner)
	contentRows := len(intro) + 1 + rowLines + 2
	dialog := tui.Dialog{Title: offlineTitle, Kind: tui.DialogList, Placement: tui.PlacementCenter, Buttons: offlineButtons(d.resumeAllAvailable())}
	areas := dialog.Areas(body, [2]uint16{uint16(width), uint16(min(contentRows+4, 0xffff))}, false)
	dialog.Paint(areas, &d.state, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: true})
	area := areas.Content
	innerWidth, height := int(area.Width), int(area.Height)
	lineAt := func(y int) tui.Rect { return tui.NewRect(area.X, area.Y+uint16(y), area.Width, 1) }
	keysLine := max(height-1, 0)
	room := max(keysLine-1, 0)
	introShown := 0
	if len(intro)+1+rowLines <= room {
		introShown = len(intro)
	}
	y := 0
	for _, line := range intro[:introShown] {
		tui.PaintLeft(buffer, lineAt(y), tui.StyledLine(line, look.role(clistyle.RoleText)))
		y++
	}
	if introShown > 0 {
		y++
	}
	budget := max(room-y, 0)
	first := 0
	for first < d.selected {
		total := 0
		for _, row := range lines[first : d.selected+1] {
			total += len(row.lines)
		}
		if total <= budget {
			break
		}
		first++
	}
	for index := first; index < len(d.rows); index++ {
		wrapped, role := lines[index].lines, lines[index].role
		if y+len(wrapped) > max(room, y+1) {
			break
		}
		selected := index == d.selected
		style := func(value tui.Style) tui.Style { return look.selected(selected, value) }
		if selected {
			buffer.SetStyle(tui.NewRect(area.X, area.Y+uint16(y), area.Width, uint16(len(wrapped))), look.selection())
		}
		name := fit(d.rows[index].member.name, nameWidth)
		for n, words := range wrapped {
			var spans []tui.Span
			if n == 0 {
				cursor := "  "
				if selected {
					cursor = "› "
				}
				spans = []tui.Span{tui.StyledSpan(cursor, style(look.role(clistyle.RoleAccent))),
					tui.StyledSpan(clistyle.MarkOffline.Symbol()+" ", style(look.role(clistyle.RoleDim))),
					tui.StyledSpan(name+strings.Repeat(" ", max(nameWidth-clistyle.DisplayWidth(name), 0))+"  ", style(look.role(clistyle.RoleText)))}
			} else {
				spans = []tui.Span{tui.StyledSpan(strings.Repeat(" ", indent), style(look.role(clistyle.RoleText)))}
			}
			spans = append(spans, tui.StyledSpan(fit(words, max(innerWidth-indent, 0)), style(look.role(role))))
			tui.PaintLeft(buffer, lineAt(y+n), tui.Line{Spans: spans})
		}
		y += len(wrapped)
	}
	if height > 0 {
		tui.PaintLeft(buffer, lineAt(keysLine), keyHintsLine(fitOfflineHints(offlineHints(d), innerWidth), look, look.role(clistyle.RoleText), "  "))
	}
}
