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
	delivery   string
	actions    []talkRunAction
	expanded   bool
}

func (c talkRunCard) equal(other talkRunCard) bool {
	return c.id == other.id && c.startedMS == other.startedMS && c.command == other.command && c.visibility == other.visibility &&
		c.status == other.status && (c.mark == nil) == (other.mark == nil) && (c.mark == nil || *c.mark == *other.mark) &&
		slices.Equal(c.output, other.output) && c.delivery == other.delivery && slices.Equal(c.actions, other.actions) && c.expanded == other.expanded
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
	return recipient.draft.draftKey, &talkRunCard{id: s.runID, startedMS: recipient.startedMS, command: command,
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
			card.actions = slices.DeleteFunc(card.actions, func(action talkRunAction) bool { return action != runCopy && action != runOutput })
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
	case runCopy:
		a.copyJob(card.command, copySelection)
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

// openTalkFence runs a transcript script; a clipped one is reviewed first.
func (a *boardApp) openTalkFence(command string, clipped bool) {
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
		if squad, okSquad := a.targetSquad(*target); okName && okID && okSquad {
			held := *target
			draft = &boardInput{compose: composeTalk, to: name, squad: squad, target: &held, text: tui.NewEditor("! " + script),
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
	a.retainTalkRun(*draft.draftKey, talkRunCard{id: id, startedMS: nowMS(), visibility: runPublic, status: "Review this script",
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

// timelineRun paints one run card.
func (s *convSession) timelineRun(paint *convPaint, card talkRunCard) {
	visibility := "! run"
	if card.visibility == runPrivate {
		visibility = "!! run · only you"
	}
	context := s.context
	paint.separate()
	paint.header(exchangeSender{name: context.reader, you: true}, context.name, paint.clock.stamp(visibility, &card.startedMS), false, 0, "run "+itoa(int(card.id)))
	lines := rustLines(card.command)
	first := ""
	if len(lines) > 0 {
		first = lines[0]
	}
	title := singleLine(first)
	if more := len(lines) - 1; more > 0 {
		title += "  +" + itoa(more) + " lines"
	}
	outline := newRunOutline(paint, title, card.status, card.mark)
	if outline == nil {
		paint.caption(title + " · " + card.status)
		return
	}
	outline.line(paint, outline.top, nil)
	paint.chrome()
	start := 0
	if !card.expanded {
		start = max(len(card.output)-3, 0)
	}
	look := paint.look
	style := look.role(clistyle.RoleCode).Patch(look.role(clistyle.RoleTrack))
	for _, line := range card.output[start:] {
		for _, row := range wrapStyled(tui.StyledLine(sanitize(line), style), outline.inner) {
			outline.body(paint, row, nil, style)
		}
	}
	if card.delivery != "" {
		role := clistyle.RoleMuted
		if strings.HasPrefix(card.delivery, "✓ ") {
			role = clistyle.RoleWorking
		}
		for _, row := range wrapStyled(tui.StyledLine(card.delivery, look.role(role)), outline.inner) {
			outline.body(paint, row, nil, tui.Style{})
		}
	}
	if !paint.readOnly {
		var spans []tui.Span
		var links []paintedLink
		column := 0
		for _, action := range card.actions {
			hint := action.hint(card.expanded)
			width := clistyle.DisplayWidth(hint)
			if column+width > outline.inner && len(spans) > 0 {
				outline.actions(paint, &spans, &links)
				column = 0
			}
			if width > outline.inner {
				continue
			}
			spans = append(spans, tui.StyledSpan(hint, look.role(clistyle.RoleKeycap)), tui.RawSpan("  "))
			links = append(links, paintedLink{column: column + runOutlineContentStart, width: width, target: talkRunTarget(card.id, action)})
			column += width + 2
		}
		outline.actions(paint, &spans, &links)
	}
	outline.line(paint, outline.bottom, nil)
	paint.chrome()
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
