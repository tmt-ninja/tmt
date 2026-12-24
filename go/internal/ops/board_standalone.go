package ops

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The board's Run command (standalone.rs): a one-off command in a member's
// terminal directory or the launch directory. Core owns the run, its
// retained output and the kept shells; the board shows the form, the live
// output and the result, and a Talk run's card in the conversation.

const (
	runOutputLeftPadding = 2
	legacyRunOutput      = "Live output needs a newer tmt."
	runHistoryLimit      = 32
)

// standaloneTaskKind is what a run asks of Core.
type standaloneTaskKind int

const (
	taskTarget standaloneTaskKind = iota
	taskDiscardAndTarget
	taskRun
	taskKeep
	// taskSavedRemove closes a saved terminal's busy shell and removes it.
	taskSavedRemove
	taskDiscard
	taskStop
)

type standaloneTask struct {
	kind       standaloneTaskKind
	generation uint64
	identity   string
	run        uint64
	request    *Object
	runID      string
	saved      *savedRow
}

type runTarget struct {
	label string
	input *Object
}

type runMember struct {
	identity string
	room     *string
	label    string
}

type runForm struct {
	command  tui.Editor
	saved    *Object
	targets  []runTarget
	selected int
	member   *runMember
	// observing: the member's directory is being resolved.
	observing bool
	// talk is the Talk draft this run came from; fence a transcript script.
	talk    *boardInput
	fence   bool
	history *int
	draft   tui.Editor
}

type runPageKind int

const (
	runPageForm runPageKind = iota
	runPageRunning
	runPageFinished
	runPageRefused
	// runPageSaved is a saved terminal's output; runPageRemove asks to close
	// its busy shell and remove it.
	runPageSaved
	runPageRemove
)

type runPage struct {
	copiedUntil uint64
	kind        runPageKind
	form        *runForm
	// running
	command, cwd string
	started      time.Time
	stopping     bool
	// finished
	result  *Object
	keeping bool
	// refused
	reason string
	// remove
	saved *savedRow
}

type runOutputLine struct {
	text   string
	stderr bool
}

func (l runOutputLine) labelled() string {
	if l.stderr {
		return "stderr · " + l.text
	}
	return l.text
}

type resultSend int

const (
	resultReady resultSend = iota
	resultQueued
	resultSending
	resultResolved
)

type resultButton int

const (
	resultSendButton resultButton = iota
	resultAgain
	resultEdit
	resultKeep
)

type outputScroll struct {
	kind int // 0 lines, 1 page, 2 start, 3 end
	step int
}

type runRecipient struct {
	draft      boardInput
	visibility runVisibility
	startedMS  uint64
	button     string
}

type fenceReview struct {
	id      uint64
	draft   boardInput
	command string
}

// standaloneState is the Run controller.
type standaloneState struct {
	launchDirectory *string
	pending         bool
	page            *runPage
	shown           bool
	history         []string
	request         *Object
	runLabel        string
	dialog          *tui.DialogState
	hits            tui.DialogHits
	hovered         *tui.Rect
	directory       tui.Rect
	scroll          int
	scrollEnd       int
	liveViewport    [2]uint16
	followOutput    bool
	live            []runOutputLine
	livePartial     bool
	runID           uint64
	targetGen       uint64
	runDraft        *boardInput
	recipient       *runRecipient
	fence           *fenceReview
	resultSend      resultSend
	resultDelivered bool
	elapsed         uint64
	notice          *string
	// session is what the run session lane does next, in order.
	session []standaloneTask
}

func (s *standaloneState) editing() bool { return s.page != nil && s.page.kind == runPageForm }
func (s *standaloneState) running() bool { return s.page != nil && s.page.kind == runPageRunning }
func (s *standaloneState) finished() bool {
	return s.page != nil && s.page.kind == runPageFinished
}
func (s *standaloneState) sendBusy() bool {
	return s.resultSend == resultQueued || s.resultSend == resultSending
}

// tick is the running clock's whole seconds; true when a shown run changed.
func (s *standaloneState) tick(now time.Time) bool {
	if !s.running() || !(s.shown || s.recipient != nil) {
		return false
	}
	seconds := uint64(max(now.Sub(s.page.started), 0) / time.Second)
	changed := s.elapsed != seconds
	s.elapsed = seconds
	return changed
}

func (s *standaloneState) stop() *standaloneTask {
	if s.running() && !s.page.stopping {
		s.page.stopping = true
		return &standaloneTask{kind: taskStop}
	}
	return nil
}

func (s *standaloneState) resultSent(run uint64, notice string, delivered bool) {
	if s.runID == run && s.resultSend == resultSending {
		// An ambiguous delivery stays resolved so a second press cannot resend it.
		s.resultSend, s.resultDelivered, s.notice = resultResolved, delivered, &notice
	}
}

func (s *standaloneState) localTarget() *runTarget {
	if s.launchDirectory == nil {
		return nil
	}
	return &runTarget{label: "Local", input: Obj("kind", "local", "cwd", *s.launchDirectory)}
}

func (s *standaloneState) openForm(member *runMember, command tui.Editor, talk *boardInput) *standaloneTask {
	s.targetGen++
	var task *standaloneTask
	if member != nil {
		task = &standaloneTask{kind: taskTarget, generation: s.targetGen, identity: member.identity}
	}
	var targets []runTarget
	if talk == nil {
		if local := s.localTarget(); local != nil {
			targets = append(targets, *local)
		}
	}
	s.show(&runPage{kind: runPageForm, form: &runForm{command: command, targets: targets, observing: member != nil, member: member, talk: talk}})
	return task
}

func (s *standaloneState) editResult() *standaloneTask {
	request := s.request
	if request == nil {
		return nil
	}
	s.request = nil
	input, _ := request.Get("target").(*Object)
	command, _ := Str(request.Get("command"))
	targets := []runTarget{{label: s.runLabel, input: input}}
	if local := s.localTarget(); local != nil && !Equal(input, local.input) {
		targets = append(targets, *local)
	}
	s.show(&runPage{kind: runPageForm, form: &runForm{command: tui.NewEditor(command), targets: targets}})
	return &standaloneTask{kind: taskDiscard}
}

func (s *standaloneState) show(page *runPage) {
	s.page, s.shown = page, true
	s.scroll, s.scrollEnd, s.liveViewport, s.followOutput = 0, 0, [2]uint16{}, false
	s.live, s.livePartial, s.notice = nil, false, nil
	s.hits = tui.DialogHits{}
	s.hovered = nil
	s.directory = tui.Rect{}
	dialog, fields := s.presentation()
	state := tui.NewDialogState(fields, dialog.Buttons)
	s.dialog = &state
}

func (s *standaloneState) close() *standaloneTask {
	if s.pending || s.page == nil {
		if s.page == nil {
			s.shown = false
		}
		return nil
	}
	switch {
	case s.running():
		s.shown = false
		return nil
	case s.finished() && (s.page.keeping || s.sendBusy()):
		return nil
	}
	s.shown, s.page, s.recipient = false, nil, nil
	if s.request != nil {
		s.request = nil
		return &standaloneTask{kind: taskDiscard}
	}
	return nil
}

func (s *standaloneState) run(request *Object, command, cwd string) *standaloneTask {
	s.resultSend, s.resultDelivered = resultReady, false
	if s.recipient != nil {
		s.recipient.startedMS = nowMS()
	}
	s.request = request
	s.elapsed = 0
	s.show(&runPage{kind: runPageRunning, command: command, cwd: cwd, started: time.Now()})
	if s.recipient != nil {
		s.shown = false
	}
	s.runID++
	s.followOutput = true
	return &standaloneTask{kind: taskRun, run: s.runID, request: request}
}

func (s *standaloneState) progress(run uint64, text string, stderr, legacy bool) {
	if s.runID != run || !s.running() {
		return
	}
	for text != "" {
		end := strings.IndexByte(text, '\n')
		chunk := text
		if end >= 0 {
			chunk, text = text[:end+1], text[end+1:]
		} else {
			text = ""
		}
		line := strings.TrimRight(chunk, "\n")
		if s.livePartial && len(s.live) > 0 && s.live[len(s.live)-1].stderr == stderr {
			s.live[len(s.live)-1].text += line
		} else {
			s.live = append(s.live, runOutputLine{text: line, stderr: stderr})
		}
		s.livePartial = !strings.HasSuffix(chunk, "\n")
	}
	if legacy {
		notice := legacyRunOutput
		s.notice = &notice
	}
}

func (s *standaloneState) outputPage() bool {
	return s.page != nil && (s.page.kind == runPageRunning || s.page.kind == runPageFinished || s.page.kind == runPageSaved)
}

func (s *standaloneState) scrollOutput(key outputScroll) {
	running := s.running()
	width, height := s.liveViewport[0], s.liveViewport[1]
	end := s.scrollEnd
	if running {
		end = max(len(wrappedRunRows(s.live, width))-int(height), 0)
	}
	start := min(s.scroll, end)
	if s.followOutput {
		start = end
	}
	switch key.kind {
	case 0:
		s.scroll = min(max(start+key.step, 0), end)
	case 1:
		s.scroll = min(max(start+key.step*max(int(height), 1), 0), end)
	case 2:
		s.scroll = 0
	default:
		s.scroll = end
	}
	if end != 0 || key.kind >= 2 {
		s.followOutput = running && s.scroll == end && key.kind != 2
	}
}

func (s *standaloneState) resultButtons() []resultButton {
	if s.recipient != nil {
		return []resultButton{resultSendButton, resultAgain, resultEdit, resultKeep}
	}
	return []resultButton{resultKeep, resultAgain, resultEdit}
}

func (s *standaloneState) choose(index int) *standaloneTask {
	if s.finished() {
		if s.sendBusy() {
			return nil
		}
		buttons := s.resultButtons()
		if index < 0 || index >= len(buttons) {
			return nil
		}
		index = map[resultButton]int{resultKeep: 0, resultAgain: 1, resultEdit: 3, resultSendButton: -1}[buttons[index]]
		if index < 0 {
			return nil
		}
	}
	page := s.page
	switch {
	case page != nil && page.kind == runPageForm && index == 0:
		form := page.form
		command := form.command.String()
		if form.selected >= len(form.targets) {
			return nil
		}
		target := form.targets[form.selected]
		admitted := ptyprotocol.ValidCommand(command)
		if form.talk != nil {
			_, admitted = ptyprotocol.Script(command)
		}
		if form.observing || !admitted {
			return nil
		}
		cwd, _ := Str(target.input.Get("cwd"))
		request := form.saved
		if request == nil {
			request = Obj("target", target.input, "command", command)
		}
		s.runLabel = target.label
		s.history = slices.DeleteFunc(s.history, func(previous string) bool { return previous == command })
		s.history = slices.Insert(s.history, 0, command)
		s.history = s.history[:min(len(s.history), runHistoryLimit)]
		talk := form.talk
		form.talk = nil
		s.runDraft = nil
		if !form.fence {
			s.runDraft = talk
		}
		if talk != nil {
			visibility, _, _ := shellPrefix(talk.text.String())
			s.recipient = &runRecipient{button: "➤ Send to " + singleLine(talk.to), visibility: visibility, startedMS: nowMS(), draft: *talk}
		} else if kind, _ := Str(target.input.Get("kind")); kind != "member" ||
			s.recipient != nil && s.recipient.draft.draftKey != nil && !Equal(target.input.Get("identityId"), s.recipient.draft.draftKey.recipient) {
			s.recipient = nil
		}
		return s.run(request, command, cwd)
	case s.running() && index == 1:
		return s.stop()
	case s.finished() && index == 0 && !page.keeping:
		if runID, ok := Str(page.result.Get("runId")); ok {
			page.keeping = true
			return &standaloneTask{kind: taskKeep, runID: runID}
		}
		return nil
	case s.finished() && index == 1 && !page.keeping:
		command, _ := Str(page.result.Get("command"))
		cwd, _ := Str(page.result.Get("cwd"))
		if s.request == nil {
			return nil
		}
		return s.run(s.request, command, cwd)
	case page.kind == runPageRemove && index == 1 && !s.pending:
		s.pending = true
		return &standaloneTask{kind: taskSavedRemove, saved: page.saved}
	case s.finished() && index == 3 && !page.keeping:
		if s.request != nil {
			if _, ok := Str(s.request.Get("command")); ok {
				return s.editResult()
			}
		}
		return nil
	}
	return s.close()
}

func (s *standaloneState) commandEditable() bool {
	return s.editing() && s.page.form.saved == nil && s.page.form.talk == nil
}

// input is one event on the shown page; Field keys edit the command here.
func (s *standaloneState) input(event tui.Event) tui.DialogInput {
	ignored := tui.DialogInput{Kind: tui.DialogInputIgnored}
	if s.commandEditable() {
		form := s.page.form
		switch {
		case event.Kind == tui.EventKey && event.Key.Modifiers == 0 && event.Key.Code.Kind == tui.KeyTab,
			event.Kind == tui.EventMouse && left(event.Mouse, tui.MouseDown) && s.directory.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}):
			if len(form.targets) > 0 {
				form.selected = (form.selected + 1) % len(form.targets)
				s.notice = nil
			}
			return ignored
		case event.Kind == tui.EventKey && event.Key.Modifiers == 0 && event.Key.Code.Kind == tui.KeyUp:
			index := 0
			if form.history != nil {
				index = *form.history + 1
			} else {
				form.draft = form.command
			}
			if index < len(s.history) {
				form.history = &index
				form.command = tui.NewEditor(s.history[index])
			}
			return ignored
		case event.Kind == tui.EventKey && event.Key.Modifiers == 0 && event.Key.Code.Kind == tui.KeyDown && form.history != nil:
			if *form.history == 0 {
				form.history, form.command = nil, form.draft
			} else {
				*form.history--
				form.command = tui.NewEditor(s.history[*form.history])
			}
			return ignored
		case event.Kind == tui.EventPaste:
			if command := strings.TrimRight(event.Paste, "\r\n\t "); ptyprotocol.ValidCommand(command) {
				if !form.command.Insert(command, ptyprotocol.CommandLimit) {
					notice := "The command is too long."
					s.notice = &notice
				}
			} else {
				notice := "Not pasted: a command is one line without tabs. Paste its lines one at a time."
				s.notice = &notice
			}
			return ignored
		}
	}
	if event.Kind == tui.EventKey {
		key := event.Key
		if s.finished() {
			var button *resultButton
			pick := func(b resultButton) { button = &b }
			switch {
			case key.Code == tui.CharKey('K') && (key.Modifiers == 0 || key.Modifiers == tui.KeyModShift):
				pick(resultKeep)
			case key.Modifiers == 0 && key.Code == tui.CharKey('s'):
				pick(resultSendButton)
			case key.Modifiers == 0 && key.Code == tui.CharKey('r'):
				pick(resultAgain)
			case key.Modifiers == 0 && key.Code == tui.CharKey('e'):
				pick(resultEdit)
			}
			if button != nil {
				if at := slices.Index(s.resultButtons(), *button); at >= 0 {
					return tui.DialogInput{Kind: tui.DialogInputChoose, Index: at}
				}
				return ignored
			}
		}
		if s.outputPage() && key.Modifiers == 0 {
			var scroll *outputScroll
			switch {
			case key.Code.Kind == tui.KeyUp || key.Code == tui.CharKey('k'):
				scroll = &outputScroll{0, -1}
			case key.Code.Kind == tui.KeyDown || key.Code == tui.CharKey('j'):
				scroll = &outputScroll{0, 1}
			case key.Code.Kind == tui.KeyPageUp:
				scroll = &outputScroll{1, -1}
			case key.Code.Kind == tui.KeyPageDown:
				scroll = &outputScroll{1, 1}
			case key.Code.Kind == tui.KeyHome:
				scroll = &outputScroll{2, 0}
			case key.Code.Kind == tui.KeyEnd:
				scroll = &outputScroll{3, 0}
			}
			if scroll != nil {
				s.scrollOutput(*scroll)
				return ignored
			}
		}
	}
	if event.Kind == tui.EventMouse && s.outputPage() {
		step := map[tui.MouseEventKind]int{tui.MouseScrollUp: -3, tui.MouseScrollDown: 3}[event.Mouse.Kind]
		if step != 0 {
			if s.hits.Content.Contains(tui.Position{X: event.Mouse.Column, Y: event.Mouse.Row}) {
				s.scrollOutput(outputScroll{0, step})
			}
			return ignored
		}
	}
	dialog, fields := s.presentation()
	input := ignored
	switch {
	case event.Kind == tui.EventKey:
		input = s.dialog.Key(dialog.Kind, event.Key, fields, dialog.Buttons)
	case event.Kind == tui.EventMouse && !s.hits.Outer.IsEmpty():
		input = s.dialog.Mouse(event.Mouse, s.hits, dialog.Buttons)
	}
	if input.Kind == tui.DialogInputField {
		if s.editing() && s.page.form.talk == nil {
			width := max(s.hits.Content.Width, 3) - 3
			s.page.form.command.Key(input.Key, max(width, 1), ptyprotocol.CommandLimit)
		}
		return ignored
	}
	return input
}

func (s *standaloneState) presentation() (tui.Dialog, []tui.FieldKind) {
	dialog := tui.Dialog{Kind: tui.DialogConfirm, Placement: tui.PlacementCenter}
	var fields []tui.FieldKind
	page := s.page
	switch {
	case page != nil && page.kind == runPageForm:
		form := page.form
		run := !form.observing && form.selected < len(form.targets) && ptyprotocol.ValidCommand(form.command.String())
		dialog.Title, dialog.Kind = "Run command", tui.DialogForm
		dialog.Buttons = []tui.Button{tui.PrimaryButton("Run").WithEnabled(run), tui.SecondaryButton("Cancel")}
		dialog.Hints = "↑↓ history · Tab directory"
		fields = []tui.FieldKind{tui.FieldText}
		if form.saved != nil {
			dialog.Hints, fields = "⏎ run · Esc cancel", nil
		}
	case page != nil && page.kind == runPageRunning:
		dialog.Buttons = []tui.Button{tui.PrimaryButton("Hide"), tui.SecondaryButton("Stop").WithEnabled(!page.stopping)}
		dialog.Hints = "^C stop · Esc hide"
	case page != nil && page.kind == runPageFinished:
		idle := !page.keeping && !s.sendBusy()
		_, hasRun := Str(page.result.Get("runId"))
		for _, action := range s.resultButtons() {
			switch action {
			case resultSendButton:
				dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton(s.recipient.button).WithEnabled(idle && s.resultSend == resultReady))
			case resultAgain:
				dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("r Rerun").WithEnabled(idle))
			case resultEdit:
				_, command := Str(s.request.Get("command"))
				dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("e Edit").WithEnabled(idle && s.request != nil && command))
			case resultKeep:
				if s.recipient != nil {
					dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("Keep").WithEnabled(idle && hasRun))
				} else {
					dialog.Buttons = append(dialog.Buttons, tui.PrimaryButton("K Keep").WithEnabled(idle && hasRun))
				}
			}
		}
	case page != nil && page.kind == runPageRemove:
		dialog.Title = "Remove saved terminal"
		dialog.Buttons = []tui.Button{tui.PrimaryButton("Cancel").WithEnabled(!s.pending),
			tui.SecondaryButton("Close shell and remove").WithDestructive(true).WithEnabled(!s.pending)}
		dialog.Hints = "Esc cancel"
	default:
		dialog.Title = "Command result"
		dialog.Buttons = []tui.Button{tui.PrimaryButton("Close")}
		dialog.Hints = "Esc close"
	}
	if s.outputPage() {
		dialog.Title = ""
		dialog.Buttons = append(dialog.Buttons, tui.SecondaryButton("c Copy output"))
	}
	return dialog, fields
}

func runCommandTitle(command string) string { return "! " + singleLine(command) }

func runTargetLine(label, cwd string) string {
	cwd = singleLine(cwd)
	if label == "" {
		return cwd
	}
	return label + " · " + cwd
}

func runResultParts(result *Object) (clistyle.Mark, string) {
	mark, status := clistyle.MarkFailed, "exit status unavailable"
	code, hasCode := I64(result.Get("exitCode"))
	signal, hasSignal := I64(result.Get("signal"))
	truncated := result.Get("truncated") == true
	switch {
	case result.Get("timedOut") == true:
		status = "timed out"
	case hasCode:
		if code == 0 {
			mark = clistyle.MarkDone
		}
		status = fmt.Sprintf("exited %d", code)
	case hasSignal:
		status = fmt.Sprintf("ended by signal %d", signal)
	case truncated:
		status = "output truncated"
	}
	start, okStart := U64(result.Get("startedMs"))
	end, okEnd := U64(result.Get("endedMs"))
	if okStart && okEnd {
		status += fmt.Sprintf(" · %ds", satSub(end, start)/1000)
	}
	if truncated && !strings.Contains(status, "truncated") {
		status += " · output truncated"
	}
	return mark, status
}

func runResultStatus(result *Object) string {
	mark, status := runResultParts(result)
	return mark.Symbol() + " " + status
}

func capturedRunOutput(result *Object) []runOutputLine {
	var lines []runOutputLine
	for _, stream := range []string{"stdout", "stderr"} {
		text, _ := Str(result.Get(stream))
		for _, line := range rustLines(sanitize(text)) {
			lines = append(lines, runOutputLine{text: line, stderr: stream == "stderr"})
		}
	}
	return lines
}

func runOutputLines(result *Object) []string {
	var lines []string
	for _, line := range capturedRunOutput(result) {
		lines = append(lines, line.labelled())
	}
	return lines
}

func wrappedRunRows(lines []runOutputLine, width uint16) []runOutputLine {
	textWidth := max(int(width)-runOutputLeftPadding, 1)
	var rows []runOutputLine
	for _, line := range lines {
		for _, text := range tui.TextLines(line.labelled(), uint16(textWidth), tui.WrapFlow()) {
			rows = append(rows, runOutputLine{text: text, stderr: line.stderr})
		}
	}
	return rows
}

func longestRun(text string, token rune) int {
	longest, current := 0, 0
	for _, r := range text {
		if r == token {
			current++
			longest = max(longest, current)
		} else {
			current = 0
		}
	}
	return longest
}

// runResultMessage is the result as a Talk message within limit bytes:
// the command, its status and as many final output lines as fit, fenced.
func runResultMessage(command string, result *Object, limit int) (string, bool) {
	title := runCommandTitle(command)
	status := runResultStatus(result)
	lines := runOutputLines(result)
	bytes, tildes, ticks := 0, 0, 0
	found := false
	var omitted, fenceLen int
	var token, omission string
	for keep := 0; keep <= min(len(lines), 200); keep++ {
		left := len(lines) - keep
		if keep > 0 {
			line := lines[left]
			bytes += len(line)
			if keep > 1 {
				bytes++
			}
			tildes, ticks = max(tildes, longestRun(line, '~')), max(ticks, longestRun(line, '`'))
		}
		mark, longest := "`", ticks
		if ticks > tildes {
			mark, longest = "~", tildes
		}
		length := max(3, longest+1)
		note := ""
		if left != 0 {
			note = fmt.Sprintf("\n(%d earlier lines omitted)", left)
		}
		if len(title)+len(status)+len(note)+bytes+2*length+5 <= limit {
			found, omitted, token, fenceLen, omission = true, left, mark, length, note
		}
	}
	if !found {
		return "", false
	}
	fence := strings.Repeat(token, fenceLen)
	return title + "\n" + status + omission + "\n\n" + fence + "\n" + strings.Join(lines[omitted:], "\n") + "\n" + fence, true
}

func runResultHints(talk bool, width int) string {
	if talk {
		for _, hint := range []string{"s send · K keep · r run again · e edit · Esc close", "s send · Esc close", "s send"} {
			if clistyle.DisplayWidth(hint) <= width {
				return hint
			}
		}
		return ""
	}
	if width >= len("Esc close") {
		return "Esc close"
	}
	return ""
}

func (s *standaloneState) lines() []string {
	page := s.page
	switch {
	case page == nil:
		return nil
	case page.kind == runPageForm:
		form := page.form
		where := ""
		switch {
		case form.observing:
			where = "In  Resolving member directory…"
		case form.selected < len(form.targets):
			target := form.targets[form.selected]
			suffix := ""
			if form.saved == nil && len(form.targets) > 1 {
				suffix = "  ▾"
			}
			cwd, _ := Str(target.input.Get("cwd"))
			where = runTargetLine(target.label, cwd) + suffix
		case len(form.targets) == 0:
			where = "In  No local directory"
		default:
			where = "In  Choose a place with Tab"
		}
		return []string{runCommandTitle(form.command.String()), where}
	case page.kind == runPageRefused:
		return rustLines(sanitize(page.reason))
	case page.kind == runPageRemove:
		return []string{"The shell for " + page.saved.command + " is busy.", "Close the shell and remove the saved result?"}
	}
	return nil
}

// renderStandalone paints the shown Run page over body.
func (a *boardApp) renderStandalone(buffer *tui.Buffer, body tui.Rect) {
	s := &a.standalone
	if !s.shown || s.page == nil || a.confirm != nil {
		return
	}
	dialog, _ := s.presentation()
	look := a.look
	status := s.notice != nil
	form := s.editing()
	rows := s.lines()
	output := s.outputPage()
	width := uint16(min(max(uint32(body.Width)*2/3, 68), 82))
	var area tui.ModalAreas
	formRows := uint16(4)
	if form {
		formRows = 5
	}
	statusRow := uint16(0)
	if status {
		statusRow = 1
	}
	if output {
		area = dialog.Areas(body, [2]uint16{max(width, dialog.FooterWidth()), 0xffff}, status)
	} else {
		area = dialog.Areas(body, [2]uint16{max(dialog.FooterWidth()+4, width), uint16(min(len(rows), 14)) + formRows + statusRow}, status)
	}
	var outputRows []runOutputLine
	if output {
		lines := s.live
		if s.finished() || s.page.kind == runPageSaved {
			lines = capturedRunOutput(s.page.result)
		}
		outputRows = wrappedRunRows(lines, area.Content.Width)
		demand := min(max(len(outputRows), 2)+5+int(statusRow), 0xffff)
		area = dialog.Areas(body, [2]uint16{max(width, dialog.FooterWidth()), uint16(demand)}, status)
	}
	if output {
		if dialog.FooterWidth() > area.Footer.Width {
			dialog.Hints = ""
		}
		if dialog.FooterWidth() > area.Footer.Width {
			dialog.Buttons[len(dialog.Buttons)-1] = tui.SecondaryButton("c Copy")
		}
	}
	hits := dialog.Paint(area, s.dialog, buffer, tui.DialogLook{Theme: look.Theme, Depth: look.Depth, Active: a.menu == nil, Hovered: s.hovered})
	if output && a.nowMS < s.page.copiedUntil && len(hits.Buttons) > 0 {
		if button := hits.Buttons[len(hits.Buttons)-1]; button != nil {
			a.clock.changesAt(s.page.copiedUntil)
			a.paintCopied(buffer, *button)
		}
	}
	s.directory = tui.Rect{}
	if form {
		// The position row above the buttons carries content on these pages.
		hits.Content.Height += area.Position.Height
	}
	if s.finished() {
		end := area.Footer.X
		for _, rect := range hits.Buttons {
			if rect != nil {
				end = max(end, rect.Right())
			}
		}
		available := max(int(area.Footer.Right())-int(end)-2, 0)
		if hint := runResultHints(s.recipient != nil, available); hint != "" {
			tui.PaintRight(buffer, area.Footer, tui.StyledLine(hint, look.role(clistyle.RoleDim)))
		}
	}
	if output {
		s.paintOutput(buffer, look, area, &hits, outputRows)
	}
	if form && hits.Content.Height >= 2 {
		content := hits.Content
		if content.Height >= 4 {
			content.Y++
			content.Height -= 2
		}
		rect := tui.NewRect(content.X, content.Y, content.Width, 1)
		s.directory = rect
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(rows[1], int(rect.Width)), look.role(clistyle.RoleMuted)))
		rect.Y++
		style := look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack))
		buffer.SetStyle(rect, style)
		tui.PaintLeft(buffer, rect, tui.StyledLine(" $ ", look.role(clistyle.RoleAccent).Patch(look.role(clistyle.RoleTrack)).WithModifier(tui.ModifierBold)))
		if rect.Width > 3 {
			input := tui.NewRect(rect.X+3, rect.Y, rect.Width-3, 1)
			command := &s.page.form.command
			layout := command.Layout(input.Width)
			cursor := layout.Paint(buffer, input, layout.Reveal(0, 1), command.Selection(), style, look.selection())
			if s.commandEditable() {
				hits.Fields = append(hits.Fields, input)
				if command.IsEmpty() {
					tui.PaintLeft(buffer, input, tui.StyledLine("Type a command", look.role(clistyle.RoleMuted).Patch(look.role(clistyle.RoleTrack))))
				}
				if cursor != nil && s.dialog.Focus.Kind == tui.FocusField {
					buffer.SetStyle(tui.NewRect(cursor.X, cursor.Y, 1, 1), look.selection().WithModifier(tui.ModifierReversed))
				}
			}
		}
		rows = nil
	}
	content := hits.Content
	text := look.role(clistyle.RoleText)
	for index, line := range rows {
		if index >= int(content.Height) {
			break
		}
		rect := tui.NewRect(content.X, content.Y+uint16(index), content.Width, 1)
		tui.PaintLeft(buffer, rect, tui.StyledLine(fit(line, int(rect.Width)), text))
	}
	if s.notice != nil {
		tui.PaintLeft(buffer, area.Status, tui.StyledLine(fit(*s.notice, int(area.Status.Width)), text))
	}
	s.hits = hits
}

func (s *standaloneState) paintOutput(buffer *tui.Buffer, look Look, area tui.ModalAreas, hits *tui.DialogHits, rows []runOutputLine) {
	page := s.page
	var command, target, status string
	var role clistyle.Role
	if page.kind == runPageRunning {
		state := "running"
		if page.stopping {
			state = "stopping"
		}
		command, target = page.command, runTargetLine(s.runLabel, page.cwd)
		status, role = fmt.Sprintf("⠋ %s %d:%02d", state, s.elapsed/60, s.elapsed%60), clistyle.RoleWaiting
	} else {
		command, _ = Str(page.result.Get("command"))
		cwd, _ := Str(page.result.Get("cwd"))
		label := s.runLabel
		if page.kind == runPageSaved {
			label = ""
		}
		target, status = runTargetLine(label, cwd), runResultStatus(page.result)
		role = clistyle.RoleBlocked
		if code, ok := I64(page.result.Get("exitCode")); ok && code == 0 && page.result.Get("timedOut") != true {
			role = clistyle.RoleWorking
		}
	}
	titleHeight := uint16(0)
	if area.Outer.Height > 0 {
		titleHeight = 1
	}
	title := tui.NewRect(area.Outer.X+1, area.Outer.Y, max(area.Outer.Width, 2)-2, titleHeight)
	mark, rest, ok := strings.Cut(status, " ")
	if !ok {
		mark, rest = "", status
	}
	rest = " " + rest + " "
	leftWidth := uint16(max(int(title.Width)-clistyle.DisplayWidth(rest), 0))
	left := tui.NewRect(title.X, title.Y, leftWidth, title.Height)
	tui.PaintLeft(buffer, left, tui.LineFromSpans(tui.StyledSpan(" "+mark+" ", look.role(role)),
		tui.StyledSpan(fit(singleLine(command)+" ", max(int(leftWidth)-clistyle.DisplayWidth(mark)-2, 0)), look.role(clistyle.RoleCode).WithModifier(tui.ModifierBold))))
	right := tui.NewRect(title.X+leftWidth, title.Y, title.Width-leftWidth, title.Height)
	tui.PaintRight(buffer, right, tui.StyledLine(fit(rest, int(right.Width)), look.role(role)))
	content := hits.Content
	if content.Height > 0 {
		tui.PaintLeft(buffer, tui.NewRect(content.X, content.Y, content.Width, 1), tui.StyledLine(fit(target, int(content.Width)), look.role(clistyle.RoleMuted)))
		content.Y++
		content.Height--
	}
	hits.Content = content
	s.liveViewport = [2]uint16{content.Width, content.Height}
	end := max(len(rows)-int(content.Height), 0)
	start := min(s.scroll, end)
	if s.followOutput {
		start = end
	}
	s.scrollEnd = end
	bar := "│ "
	if look.Depth == clistyle.NoColor {
		bar = "| "
	}
	for index := 0; index < int(content.Height) && start+index < len(rows); index++ {
		row := rows[start+index]
		rect := tui.NewRect(content.X, content.Y+uint16(index), content.Width, 1)
		style := look.role(clistyle.RoleText)
		if row.stderr {
			style = look.role(clistyle.RoleBlocked)
		}
		tui.PaintLeft(buffer, rect, tui.StyledLine(bar, look.role(clistyle.RoleDim)))
		tui.PaintLeft(buffer, runOutputTextArea(rect), tui.StyledLine(row.text, style))
	}
	if len(rows) == 0 && content.Height > 0 {
		style := look.role(clistyle.RoleMuted)
		rect := tui.NewRect(content.X, content.Y, content.Width, 1)
		tui.PaintLeft(buffer, rect, tui.StyledLine(bar, look.role(clistyle.RoleDim)))
		tui.PaintLeft(buffer, runOutputTextArea(rect), tui.StyledLine("No output.", style))
	}
	shown := min(len(rows), start+int(content.Height))
	units := "lines"
	if len(rows) == 1 {
		units = "line"
	}
	position := ""
	if end > 0 && shown > start {
		position = fmt.Sprintf("%d–%d of %d %s · ↑↓ scroll", start+1, shown, len(rows), units)
	}
	tui.PaintLeft(buffer, area.Position, tui.StyledLine(fit(position, int(area.Position.Width)), look.role(clistyle.RoleDim)))
}

func runOutputTextArea(area tui.Rect) tui.Rect {
	left := min(uint16(runOutputLeftPadding), area.Width)
	return tui.NewRect(area.X+left, area.Y, area.Width-left, area.Height)
}

// standaloneTaskDo hands a task to its lane: a member's directory to the
// action lane, a run, keep, discard or stop to the run session.
func (a *boardApp) standaloneTaskDo(task *standaloneTask) {
	if task == nil {
		return
	}
	switch task.kind {
	case taskTarget, taskDiscardAndTarget:
		if task.kind == taskDiscardAndTarget {
			a.standalone.session = append(a.standalone.session, standaloneTask{kind: taskDiscard})
		}
		generation, identity := task.generation, task.identity
		a.submit("", func(core *Core) func(*boardApp) {
			result, err := core.API("terminal.command.target", Obj("identityId", identity))
			return func(a *boardApp) { a.standaloneTarget(generation, identity, result, err) }
		})
	case taskSavedRemove:
		a.savedAction("terminal.saved.remove", *task.saved, Obj("force", true))
	default:
		a.standalone.session = append(a.standalone.session, *task)
	}
}

// revealBusyRun reopens the page that owns the action in flight.
func (a *boardApp) revealBusyRun() bool {
	s := &a.standalone
	notice := ""
	switch {
	case s.running():
		notice = "The previous command is still running."
	case s.finished() && s.page.keeping:
		notice = "The previous result is still being kept."
	case s.finished() && s.sendBusy():
		notice = "The previous result is still being sent."
	case s.pending:
		notice = "A saved terminal action is still in progress."
	case s.page != nil && s.page.kind == runPageRemove:
		notice = "Finish or cancel the saved terminal removal first."
	default:
		return false
	}
	if s.recipient == nil && s.page != nil {
		s.shown, s.notice = true, &notice
	} else {
		a.say(notice)
	}
	return true
}

func (a *boardApp) replaceRunPage() (bool, string) {
	s := &a.standalone
	if s.page == nil {
		return false, ""
	}
	notice := "Replaced the previous command result."
	if s.editing() {
		notice = "Replaced the previous unsent command."
	}
	task := s.close()
	return task != nil && task.kind == taskDiscard, notice
}

func withDiscard(task *standaloneTask, discard bool) *standaloneTask {
	switch {
	case !discard:
		return task
	case task == nil:
		return &standaloneTask{kind: taskDiscard}
	case task.kind == taskTarget:
		task.kind = taskDiscardAndTarget
	}
	return task
}

// openStandalone is `!`: the Run form for the selected member or here.
func (a *boardApp) openStandalone() {
	if a.revealBusyRun() {
		return
	}
	s := &a.standalone
	if s.page != nil && s.recipient == nil {
		s.shown = true
		return
	}
	discard, _ := a.replaceRunPage()
	var member *runMember
	if target := a.workspace.Selected; target != nil && target.Kind == TargetMember {
		label := "Member"
		for _, row := range a.rows() {
			if row.Target == *target {
				label = row.Title
			}
		}
		var room *string
		if target.HasRoom {
			held := target.Room
			room = &held
		}
		member = &runMember{identity: target.Identity, room: room, label: label}
	}
	a.standaloneTaskDo(withDiscard(a.openRunForm(member, tui.NewEditor(""), nil), discard))
}

// openPrefilledRun opens the form with command for member.
func (a *boardApp) openPrefilledRun(member runMember, command string, talk *boardInput) {
	if a.revealBusyRun() {
		return
	}
	discard, notice := a.replaceRunPage()
	next := a.openRunForm(&member, tui.NewEditor(command), talk)
	if notice != "" {
		s := &a.standalone
		switch {
		case s.shown:
			if s.notice != nil {
				notice += " " + *s.notice
			}
			s.notice = &notice
		case a.notice != nil:
			a.say(notice + " " + a.notice.text)
		}
	}
	a.standaloneTaskDo(withDiscard(next, discard))
}

func (a *boardApp) openRunForm(member *runMember, command tui.Editor, talk *boardInput) *standaloneTask {
	offline := false
	if member != nil {
		if snapshot := a.snapshot(); snapshot != nil {
			if held := snapshot.Roster.Members[member.identity]; held != nil && held.Presence != nil && !*held.Presence {
				offline = true
			}
		}
	}
	s := &a.standalone
	s.recipient, s.fence = nil, nil
	task := s.openForm(member, command, talk)
	if talk != nil {
		s.shown = false
	}
	if offline && task != nil {
		a.standaloneTarget(task.generation, task.identity, nil, newError("SHELL_RUN_UNAVAILABLE", "No live terminal."))
		return nil
	}
	return task
}

// copyOutput uses the captured streams without visual wrapping or UI labels.
func (s *standaloneState) copyOutput() string {
	if s.running() {
		var out strings.Builder
		for i, line := range s.live {
			out.WriteString(line.text)
			if i+1 < len(s.live) || !s.livePartial {
				out.WriteByte('\n')
			}
		}
		return sanitize(out.String())
	}
	stdout, _ := Str(s.page.result.Get("stdout"))
	stderr, _ := Str(s.page.result.Get("stderr"))
	if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
		stdout += "\n"
	}
	return sanitize(stdout + stderr)
}

// standaloneEvent is one event on the shown Run page.
func (a *boardApp) standaloneEvent(event tui.Event) {
	s := &a.standalone
	input := s.input(event)
	if s.outputPage() {
		if event.Kind == tui.EventKey && event.Key.Modifiers == 0 && event.Key.Code == tui.CharKey('c') ||
			input.Kind == tui.DialogInputChoose && input.Index == len(s.hits.Buttons)-1 {
			if text := s.copyOutput(); text != "" {
				a.copyJob(text, copyRunOutput)
			} else {
				s.notice = ptr("No output to copy.")
			}
			return
		}
	}
	switch input.Kind {
	case tui.DialogInputChoose:
		if s.finished() {
			if buttons := s.resultButtons(); input.Index < len(buttons) && buttons[input.Index] == resultSendButton {
				a.sendRunResult()
				break
			}
		}
		a.standaloneTaskDo(s.choose(input.Index))
	case tui.DialogInputCancel:
		a.standaloneTaskDo(s.close())
	}
	a.syncTalkRunCard()
}

func (a *boardApp) dispatchQueuedRunResult() {
	s := &a.standalone
	if s.resultSend != resultQueued || a.inFlight > 0 {
		return
	}
	// The intent is consumed first: a failed revalidation never dispatches later.
	s.resultSend = resultResolved
	a.dispatchRunResult()
}

func (a *boardApp) sendRunResult() {
	if a.standalone.resultSend != resultReady || a.inFlight > 0 {
		return
	}
	a.dispatchRunResult()
}

// runDraftValid: the draft's member is still the row it was written to.
func (a *boardApp) runDraftValid(draft *boardInput) bool {
	if draft.target == nil || draft.draftKey == nil || a.view == nil || a.view.meID == nil || *a.view.meID != draft.draftKey.sender {
		return false
	}
	id, ok := Str(a.targetRow(*draft.target).Get("id"))
	return ok && id == draft.draftKey.recipient
}

func (a *boardApp) dispatchRunResult() {
	s := &a.standalone
	if !s.finished() || s.page.keeping || s.recipient == nil {
		return
	}
	draft := s.recipient.draft
	if !a.runDraftValid(&draft) {
		a.say("The original Talk member or sender changed; nothing sent.")
		return
	}
	name := draft.to
	limit := messageLimit - len(messageTag(draft.squad, name))
	command, ok := Str(s.request.Get("command"))
	if s.request == nil || !ok {
		a.say("The command is unavailable; nothing sent.")
		return
	}
	text, fits := runResultMessage(command, s.page.result, limit)
	if !fits {
		a.say("The command result exceeds the Talk message limit; nothing sent.")
		return
	}
	squad := draft.squad
	fallback := inlineBody(&squad, &name, text, false)
	draft.keepReply = false
	s.resultSend = resultSending
	sending := "Sending result…"
	s.notice = &sending
	run := s.runID
	ticket := a.beginOutgoingRun(&draft, text, &run)
	key := *draft.draftKey
	a.submit("", func(core *Core) func(*boardApp) {
		completed := sendCompleted{ticket: ticket, what: "Message", to: name}
		config, err := LoadConfig(core)
		if err == nil {
			completed.outcome.accepted, err = sendChat(core, config, key.sender, key.recipient, text, fallback, false)
		}
		completed.outcome.err = err
		return func(a *boardApp) { a.finishedSend(completed) }
	})
}

// openTalkRun runs a Talk draft's script in its member's directory.
func (a *boardApp) openTalkRun(command string, draft boardInput) {
	if draft.draftKey == nil {
		a.say("Select a member; nothing was run.")
		return
	}
	var room *string
	if draft.target != nil && draft.target.Kind == TargetMember && draft.target.HasRoom {
		held := draft.target.Room
		room = &held
	}
	a.openPrefilledRun(runMember{identity: draft.draftKey.recipient, room: room, label: draft.to}, command, &draft)
}

func (a *boardApp) sameTalkRunDraft(draft *boardInput) bool {
	input := a.input
	return input != nil && sameDraftKey(input.draftKey, draft.draftKey) && input.text.Equal(&draft.text) &&
		maps.Equal(input.inlineQuotes, draft.inlineQuotes) && a.runDraftValid(input)
}

func sameDraftKey(a, b *draftKey) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// standaloneTarget applies a member's resolved directory to the open form.
func (a *boardApp) standaloneTarget(generation uint64, identity string, result any, err *SquadError) {
	defer a.syncTalkRunCard()
	s := &a.standalone
	if generation != s.targetGen || !s.editing() {
		return
	}
	form := s.page.form
	if form.member == nil || form.member.identity != identity || !form.observing {
		return
	}
	label := form.member.label
	form.observing = false
	if err != nil {
		message := label + ": " + err.Message + " Choose another place with Tab."
		switch {
		case form.talk != nil:
			message = label + ": " + err.Message + " Draft retained."
		case err.Code == "SHELL_RUN_UNAVAILABLE":
			message = label + ": no live terminal directory · Tab choose a place"
		}
		if form.talk != nil {
			a.standaloneTaskDo(s.close())
			a.say(message)
			return
		}
		form.selected = len(form.targets)
		s.notice = &message
		return
	}
	input, ok := result.(*Object)
	if !ok {
		input = Obj()
	}
	input = input.Clone()
	input.Set("kind", "member")
	input.Set("identityId", identity)
	if form.member.room != nil {
		input.Set("roomId", *form.member.room)
	} else {
		input.Set("roomId", nil)
	}
	form.targets = slices.Insert(form.targets, 0, runTarget{label: label, input: input})
	form.selected = 0
	if form.talk == nil {
		return
	}
	draft := form.talk
	admitted := a.sameTalkRunDraft(draft)
	if form.fence {
		conversation := a.conversationTarget()
		admitted = conversation != nil && draft.target != nil && *conversation == *draft.target && a.runDraftValid(draft)
	}
	if !admitted {
		a.standaloneTaskDo(s.close())
		a.say("The member or draft changed; nothing was run. Draft retained.")
		return
	}
	editorRun := !form.fence
	task := s.choose(0)
	if editorRun && task != nil && task.kind == taskRun {
		a.removeRunDraft(draft)
		a.input = nil
		a.focus = 1
	}
	a.standaloneTaskDo(task)
}

// standaloneOutput is live output of the run in flight.
func (a *boardApp) standaloneOutput(run uint64, chunks []runOutputLine, legacy bool) {
	s := &a.standalone
	s.progress(run, "", false, legacy)
	for _, chunk := range chunks {
		s.progress(run, chunk.text, chunk.stderr, false)
	}
	a.syncTalkRunCard()
}

// standaloneFinished settles the run Core answered.
func (a *boardApp) standaloneFinished(run uint64, result *Object, err *SquadError) {
	s := &a.standalone
	if s.runID != run || !s.running() {
		return
	}
	if draft := s.runDraft; draft != nil {
		s.runDraft = nil
		if err != nil {
			a.restoreRefusedRunDraft(draft)
		}
	}
	shown := s.shown
	scroll, follow := s.scroll, s.followOutput && len(s.live) > 0
	legacy := s.notice != nil && *s.notice == legacyRunOutput
	if err != nil {
		s.show(&runPage{kind: runPageRefused, reason: err.Message})
	} else {
		s.show(&runPage{kind: runPageFinished, result: result})
		s.scroll, s.followOutput = scroll, follow
		if s.recipient != nil && s.recipient.visibility == runPublic {
			s.resultSend = resultQueued
		}
	}
	if legacy {
		notice := legacyRunOutput
		s.notice = &notice
	}
	s.shown = shown
	if !shown && s.recipient == nil {
		a.say("Command finished. Run command shows its result.")
	}
	a.dispatchQueuedRunResult()
	a.syncTalkRunCard()
}

// standaloneKept settles Keep: the result is kept as a saved terminal.
func (a *boardApp) standaloneKept(result any, err *SquadError) {
	s := &a.standalone
	if err != nil {
		if s.finished() {
			s.page.keeping = false
		}
		s.notice = &err.Message
		a.syncTalkRunCard()
		return
	}
	if row, ok := parseSavedRow(result); ok {
		a.saved.updateRow(row)
	}
	a.saved.changed()
	s.page, s.request, s.shown = nil, nil, false
	a.say("Kept in list.")
	a.syncTalkRunCard()
}

func (a *boardApp) removeRunDraft(input *boardInput) {
	if input.draftKey == nil {
		return
	}
	if held, ok := a.composer.drafts[*input.draftKey]; ok && held.text.Equal(&input.text) && maps.Equal(held.inlineQuotes, input.inlineQuotes) && held.keepReply == input.keepReply {
		delete(a.composer.drafts, *input.draftKey)
	}
}

func (a *boardApp) restoreRefusedRunDraft(input *boardInput) {
	if input.draftKey == nil {
		return
	}
	if a.composer.drafts == nil {
		a.composer.drafts = map[draftKey]composerDraft{}
	}
	if _, ok := a.composer.drafts[*input.draftKey]; !ok {
		a.composer.drafts[*input.draftKey] = composerDraft{text: input.text.Clone(), inlineQuotes: cloneQuotes(input.inlineQuotes), keepReply: input.keepReply}
	}
}
