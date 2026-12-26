package ops

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Talk runs (standalone.rs TalkRunCard, conversation.rs talk_runs): a
// command admitted from a Talk draft shows as a card in that member's
// conversation, with its live output, its result and what the viewer can
// still do with it.

type talkRunAction int

const (
	runConfirm talkRunAction = iota
	runOutput
	runStop
	runAgain
	runEdit
	runKeep
	runSend
	runCopy
	runCopyOutput
)

func (action talkRunAction) hint(expanded bool) string {
	switch action {
	case runConfirm:
		return "⏎ run"
	case runOutput:
		if expanded {
			return "⏎ close output"
		}
		return "⏎ full output"
	case runStop:
		return "Esc stop"
	case runAgain:
		return "r again"
	case runEdit:
		return "e edit"
	case runKeep:
		return "K keep"
	case runSend:
		return "s send"
	case runCopyOutput:
		return "c copy output"
	}
	return "c copy"
}

type talkRunCard struct {
	id         uint64
	startedMS  uint64
	command    string
	visibility runVisibility
	status     string
	mark       *clistyle.Mark
	output     []string
	captured   string
	delivery   string
	actions    []talkRunAction
	expanded   bool
}

func (c talkRunCard) equal(other talkRunCard) bool {
	return c.id == other.id && c.startedMS == other.startedMS && c.command == other.command && c.visibility == other.visibility &&
		c.status == other.status && (c.mark == nil) == (other.mark == nil) && (c.mark == nil || *c.mark == *other.mark) &&
		slices.Equal(c.output, other.output) && c.captured == other.captured && c.delivery == other.delivery && slices.Equal(c.actions, other.actions) && c.expanded == other.expanded
}

const retainedTalkRuns = 16

// activeTalkRun is the conversation and card the controller still drives.
type activeTalkRun struct {
	key sessionKey
	id  uint64
}

func talkRunTarget(run uint64, action talkRunAction) linkTarget {
	return linkTarget{kind: linkTalkRun, value: strconv.Itoa(int(action)), actionID: run}
}

func (t linkTarget) talkRunAction() talkRunAction {
	action, _ := strconv.Atoi(t.value)
	return talkRunAction(action)
}

// talkCard projects the run the controller holds for its Talk conversation.
func (s *standaloneState) talkCard() (*draftKey, *talkRunCard) {
	recipient := s.recipient
	if recipient == nil || recipient.draft.draftKey == nil || s.request == nil || s.page == nil {
		return nil, nil
	}
	command, ok := Str(s.request.Get("command"))
	if !ok {
		return nil, nil
	}
	var mark clistyle.Mark
	var status string
	var output []string
	page := s.page
	switch page.kind {
	case runPageRunning:
		mark, status = clistyle.MarkRunning, "running "+itoa(int(s.elapsed))+"s"
		if page.stopping {
			status = "stopping…"
		}
		for _, line := range s.live {
			output = append(output, line.labelled())
		}
	case runPageFinished:
		mark, status = runResultParts(page.result)
		output = runOutputLines(page.result)
	case runPageRefused:
		mark, status = clistyle.MarkFailed, page.reason
	default:
		return nil, nil
	}
	name := singleLine(recipient.draft.to)
	delivery := ""
	switch {
	case s.resultSend == resultReady && recipient.visibility == runPrivate:
		delivery = "Only you"
	case s.resultSend == resultReady && s.running():
		delivery = name + " sees the result when it ends"
	case s.sendBusy():
		delivery = "Sending result…"
	case s.resultSend == resultResolved && s.resultDelivered:
		delivery = "✓ sent to " + name
	case s.resultSend == resultResolved && s.notice != nil:
		delivery = *s.notice
	}
	var actions []talkRunAction
	switch {
	case page.kind == runPageRunning && !page.stopping:
		actions = []talkRunAction{runOutput, runStop}
	case page.kind == runPageRunning:
		actions = []talkRunAction{runOutput}
	case page.kind == runPageFinished && !page.keeping && !s.sendBusy():
		actions = []talkRunAction{runOutput, runAgain, runEdit, runKeep}
		if s.resultSend == resultReady && recipient.visibility == runPrivate {
			actions = slices.Insert(actions, 1, runSend)
		}
	case page.kind == runPageFinished:
		actions = []talkRunAction{runOutput}
	default:
		actions = []talkRunAction{runCopy}
	}
	var captured string
	if s.finished() && len(output) > 0 {
		captured = s.copyOutput()
		actions = slices.Insert(actions, 1, runCopyOutput)
	}
	return recipient.draft.draftKey, &talkRunCard{id: s.runID, startedMS: recipient.startedMS, command: command, captured: captured,
		visibility: recipient.visibility, status: status, mark: &mark, output: output, delivery: delivery, actions: actions}
}

// retireTalkRunActions leaves the last card only Copy and Output.
func (a *boardApp) retireTalkRunActions() {
	state := &a.conversation
	active := state.activeTalkRun
	state.activeTalkRun = nil
	if active == nil {
		return
	}
	session := state.sessions[active.key]
	if session == nil {
		return
	}
	for index := range session.talkRuns {
		if card := &session.talkRuns[index]; card.id == active.id {
			card.actions = slices.DeleteFunc(card.actions, func(action talkRunAction) bool {
				return action != runCopy && action != runCopyOutput && action != runOutput
			})
			session.stale = true
		}
	}
}

func (a *boardApp) retainTalkRun(key draftKey, card talkRunCard) {
	session := keyOf(&key.sender, key.recipient)
	active := activeTalkRun{session, card.id}
	if held := a.conversation.activeTalkRun; held == nil || *held != active {
		a.retireTalkRunActions()
	}
	state := &a.conversation
	state.activeTalkRun = &active
	s := state.session(session)
	if at := slices.IndexFunc(s.talkRuns, func(held talkRunCard) bool { return held.id == card.id }); at >= 0 {
		card.expanded = s.talkRuns[at].expanded
		if s.talkRuns[at].equal(card) {
			return
		}
		s.talkRuns[at] = card
	} else {
		if len(s.talkRuns) == retainedTalkRuns {
			s.talkRuns = s.talkRuns[1:]
		}
		s.talkRuns = append(s.talkRuns, card)
	}
	s.stale = true
}

func (a *boardApp) syncTalkRunCard() {
	if key, card := a.standalone.talkCard(); card != nil {
		a.retainTalkRun(*key, *card)
	} else if a.standalone.fence == nil {
		a.retireTalkRunActions()
	}
}

func (a *boardApp) followTalkRunReview() {
	if active := a.conversation.activeTalkRun; active != nil {
		if session := a.conversation.sessions[active.key]; session != nil {
			session.setFollow(true)
		}
	}
}

func (a *boardApp) removeTalkRunReview(id uint64) {
	active := a.conversation.activeTalkRun
	if active == nil || active.id != id {
		return
	}
	a.conversation.activeTalkRun = nil
	if session := a.conversation.sessions[active.key]; session != nil {
		session.talkRuns = slices.DeleteFunc(session.talkRuns, func(card talkRunCard) bool { return card.id == id })
		session.stale = true
	}
}

// talkRunForAction is the active conversation's card when it offers action;
// Output folds or unfolds it.
func (a *boardApp) talkRunForAction(id uint64, action talkRunAction) *talkRunCard {
	state := &a.conversation
	if state.active == nil {
		return nil
	}
	session := state.sessions[*state.active]
	if session == nil {
		return nil
	}
	at := slices.IndexFunc(session.talkRuns, func(card talkRunCard) bool { return card.id == id })
	if at < 0 || !slices.Contains(session.talkRuns[at].actions, action) {
		return nil
	}
	card := &session.talkRuns[at]
	if action == runOutput {
		card.expanded = !card.expanded
		session.stale = true
	}
	held := *card
	return &held
}

func (a *boardApp) focusTalkRunControl(run uint64, action talkRunAction) {
	a.focus = 1
	target := talkRunTarget(run, action)
	a.links.pendingRunFocus = &target
}

// talkRunAction is one card action.
func (a *boardApp) talkRunAction(id uint64, action talkRunAction) {
	card := a.talkRunForAction(id, action)
	if card == nil {
		return
	}
	switch action {
	case runCopy, runCopyOutput:
		text := card.command
		if action == runCopyOutput {
			text = card.captured
		}
		a.copyThen(text, copySelection, func(a *boardApp) {
			a.links.copied = talkRunTarget(id, action)
			a.links.copiedUntil = a.nowMS + copyFlashMS
		})
		return
	case runOutput:
		return
	case runConfirm:
		review := a.standalone.fence
		if review == nil || review.id != id {
			return
		}
		a.standalone.fence = nil
		a.removeTalkRunReview(id)
		a.launchTalkFence(review.command, review.draft)
		return
	}
	s := &a.standalone
	if s.runID != id || s.recipient == nil {
		return
	}
	switch action {
	case runStop:
		a.standaloneTaskDo(s.stop())
	case runSend:
		a.sendRunResult()
	case runAgain, runKeep:
		button := map[talkRunAction]resultButton{runAgain: resultAgain, runKeep: resultKeep}[action]
		a.standaloneTaskDo(s.choose(slices.Index(s.resultButtons(), button)))
	case runEdit:
		recipient := s.recipient
		if !a.runDraftValid(&recipient.draft) || recipient.draft.target == nil {
			a.say("The original member is unavailable.")
			return
		}
		prefix := "!!"
		if recipient.visibility == runPublic {
			prefix = "!"
		}
		a.composeTalk(*recipient.draft.target, recipient.draft.to, recipient.draft.squad)
		if input := a.input; input != nil {
			if !input.text.IsEmpty() {
				a.say("Finish or clear your current draft before editing this command.")
				return
			}
			input.text = tui.NewEditor(prefix + " " + card.command)
			a.rememberDraft()
		}
	}
	a.syncTalkRunCard()
}

// Clicked commands stay private until the user explicitly sends their result.
func (a *boardApp) runTranscriptCommand(source *sessionKey, command string, clipped bool) {
	script, ok := ptyprotocol.Script(command)
	if !ok {
		a.say("This script cannot be run. You can still copy it.")
		return
	}
	if a.revealBusyRun() {
		return
	}
	var draft *boardInput
	if target := a.conversationTarget(); target != nil && a.view != nil && a.view.meID != nil {
		row := a.targetRow(*target)
		name, okName := Str(row.Get("name"))
		id, okID := Str(row.Get("id"))
		if squad, okSquad := a.targetSquad(*target); okName && okID && okSquad && source != nil && *source == keyOf(a.view.meID, id) {
			held := *target
			draft = &boardInput{compose: composeTalk, to: name, squad: squad, target: &held, text: tui.NewEditor("!! " + script),
				draftKey: &draftKey{sender: *a.view.meID, recipient: id}}
		}
	}
	if draft == nil {
		a.say("Select a member before running this script.")
		return
	}
	if !clipped {
		a.launchTalkFence(script, *draft)
		return
	}
	discard, _ := a.replaceRunPage()
	s := &a.standalone
	s.runID++
	id := s.runID
	s.fence = &fenceReview{id: id, draft: *draft, command: script}
	a.retainTalkRun(*draft.draftKey, talkRunCard{id: id, startedMS: nowMS(), visibility: runPrivate, status: "Review this script",
		output: rustLines(script), command: script, actions: []talkRunAction{runConfirm, runCopy}, expanded: true})
	a.followTalkRunReview()
	a.focusTalkRunControl(id, runConfirm)
	if discard {
		a.standaloneTaskDo(&standaloneTask{kind: taskDiscard})
	}
}

func (a *boardApp) launchTalkFence(command string, draft boardInput) {
	a.openTalkRun(command, draft)
	if s := &a.standalone; s.editing() && s.page.form.observing {
		s.page.form.fence = true
	}
}

// talkRunKey is a run card's key on the focused transcript: K, Esc, r, e,
// s or c act on the focused card; j and k move between its actions.
func (a *boardApp) talkRunKey(key tui.KeyEvent) bool {
	if a.focus != 1 || a.input != nil {
		return false
	}
	focused := a.links.focused
	if focused == nil || !a.links.contains(*focused) || focused.target.kind != linkTalkRun || key.Modifiers != 0 && key.Modifiers != tui.KeyModShift {
		return false
	}
	run := focused.target.actionID
	var action *talkRunAction
	pick := func(each talkRunAction) { action = &each }
	switch {
	case key.Code == tui.CharKey('K'):
		pick(runKeep)
	case key.Modifiers != 0:
		return false
	case key.Code.Kind == tui.KeyEsc:
		pick(runStop)
	case key.Code == tui.CharKey('r'):
		pick(runAgain)
	case key.Code == tui.CharKey('e'):
		pick(runEdit)
	case key.Code == tui.CharKey('s'):
		pick(runSend)
	case key.Code == tui.CharKey('c'):
		pick(runCopy)
		for _, hit := range a.links.hits {
			if hit.target.equal(talkRunTarget(run, runCopyOutput)) {
				pick(runCopyOutput)
				break
			}
		}
	}
	step := 0
	switch {
	case key.Modifiers != 0:
	case key.Code.Kind == tui.KeyUp || key.Code == tui.CharKey('k'):
		step = -1
	case key.Code.Kind == tui.KeyDown || key.Code == tui.CharKey('j'):
		step = 1
	}
	if step != 0 {
		var hits []linkHit
		for _, hit := range a.links.hits {
			if hit.reader && hit.target.kind == linkTalkRun && hit.target.actionID == run {
				hits = append(hits, hit)
			}
		}
		if at := slices.IndexFunc(hits, func(hit linkHit) bool { return hit.equal(*focused) }); at >= 0 {
			next := hits[min(max(at+step, 0), len(hits)-1)]
			a.links.focused = &next
			return true
		}
	}
	if action != nil && slices.ContainsFunc(a.links.hits, func(hit linkHit) bool {
		return hit.reader && hit.target.equal(talkRunTarget(run, *action))
	}) {
		a.talkRunAction(run, *action)
		return true
	}
	return false
}

func (s *convSession) talkRunRepresents(entry *outgoingEntry) bool {
	return entry.ticket.run != nil && slices.ContainsFunc(s.talkRuns, func(card talkRunCard) bool { return card.id == *entry.ticket.run })
}

// timelineRun keeps command output in the transcript's own gutter.
// Only the result text participates in drag selection.
func (s *convSession) timelineRun(paint *convPaint, card talkRunCard) {
	s.notesThrough(paint, card.startedMS)
	paint.gap()
	look := paint.look
	inner := max(paint.width-bodyIndent-1, 1)
	dim := look.role(clistyle.RoleDim)
	code := look.role(clistyle.RoleCode)
	role := clistyle.RoleMuted
	mark := "$"
	if card.mark != nil {
		mark = card.mark.Glyph(paint.glyphs)
		switch *card.mark {
		case clistyle.MarkDone:
			role = clistyle.RoleWorking
		case clistyle.MarkFailed:
			role = clistyle.RoleBlocked
		case clistyle.MarkRunning:
			role = clistyle.RoleWaiting
		}
	}
	title, _, _ := strings.Cut(card.command, "\n")
	if more := strings.Count(card.command, "\n"); more > 0 {
		title += "  +" + itoa(more) + " lines"
	}
	status := singleLine(card.status)
	if strings.HasPrefix(status, "exited 0 · ") {
		status = strings.TrimPrefix(status, "exited 0 · ")
	}
	tag := strings.TrimSpace(fit(status, max(inner/2, 1)))
	left := max(inner-clistyle.DisplayWidth(tag)-clistyle.DisplayWidth(mark)-3, 0)
	name := strings.TrimSpace(fit(singleLine(title), left))
	gap := strings.Repeat(" ", max(left-clistyle.DisplayWidth(name)+2, 1))
	paint.line(exchangeBody(tui.LineFromSpans(tui.StyledSpan(mark+" ", look.role(role)), tui.StyledSpan(name, code.WithModifier(tui.ModifierBold)), tui.RawSpan(gap), tui.StyledSpan(tag, look.role(role))), look), nil, "run "+itoa(int(card.id)))
	paint.chrome()
	if tag != status && card.mark != nil && *card.mark == clistyle.MarkFailed {
		paint.caption(status)
	}
	start := 0
	if !card.expanded {
		start = max(len(card.output)-3, 0)
	}
	var output []tui.Line
	for _, line := range card.output[start:] {
		style := look.role(clistyle.RoleText)
		if strings.HasPrefix(line, "stderr · ") {
			style = look.role(clistyle.RoleBlocked)
		}
		output = append(output, wrapStyled(tui.StyledLine(sanitize(line), style), max(inner-2, 1))...)
	}
	fold := card.expanded || start > 0 || len(output) > 3
	if !card.expanded && len(output) > 3 {
		output = output[len(output)-3:]
	}
	bar := "│ "
	if paint.glyphs == clistyle.GlyphsASCII {
		bar = "| "
	}
	for _, row := range output {
		row.Spans = append([]tui.Span{tui.StyledSpan(bar, dim)}, row.Spans...)
		paint.line(exchangeBody(row, look), nil, "")
	}
	if paint.readOnly {
		paint.caption(card.delivery)
		return
	}
	var spans []tui.Span
	var links []paintedLink
	col := 0
	flush := func() {
		if len(spans) > 0 {
			paint.line(exchangeBody(tui.LineFromSpans(spans...), look), links, "")
			paint.chrome()
			spans, links, col = nil, nil, 0
		}
	}
	for _, action := range card.actions {
		if action == runOutput && !fold {
			continue
		}
		hint := action.hint(card.expanded)
		switch action {
		case runOutput:
			if card.expanded {
				hint = "▴ Less"
			} else {
				hint = "▾ More"
			}
		case runCopyOutput:
			hint = "⎘ Copy"
		case runAgain:
			hint = "Rerun"
		case runKeep:
			hint = "Keep"
		case runEdit:
			hint = "Edit"
		case runSend:
			hint = "Send"
		}
		hint = " " + hint + " "
		width := clistyle.DisplayWidth(hint)
		if width > inner {
			continue
		}
		if col+width > inner {
			flush()
		}
		spans = append(spans, tui.StyledSpan(hint, look.role(clistyle.RoleMuted).Patch(look.role(clistyle.RoleTrack))), tui.RawSpan(" "))
		links = append(links, paintedLink{column: bodyIndent + col, width: width, target: talkRunTarget(card.id, action)})
		col += width + 1
	}
	if card.delivery != "" {
		width := clistyle.DisplayWidth(card.delivery)
		if col+width+1 > inner {
			flush()
		}
		if width > inner {
			paint.caption(card.delivery)
		} else {
			spans = append(spans, tui.StyledSpan(strings.Repeat(" ", max(inner-col-width, 0))+card.delivery, dim))
		}
	}
	flush()
}

// talkRunReader: the focused Talk conversation holds run cards.
func (a *boardApp) talkRunReader() bool {
	pane, ok := a.focusedPane()
	if !ok || pane != PaneReplies || a.rightTab != RightTalk {
		return false
	}
	target := a.conversationTarget()
	if target == nil {
		return false
	}
	member, _ := Str(a.targetRow(*target).Get("id"))
	session := a.conversation.sessions[keyOf(a.viewerID(), member)]
	return session != nil && len(session.talkRuns) > 0
}
