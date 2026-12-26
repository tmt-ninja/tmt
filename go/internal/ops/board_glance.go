package ops

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A glance is what an agent's own terminal shows now, read by Core through
// pane.glance: the status line above its prompt and an open choice menu. It
// is the same for every provider, so the board can show and answer any
// agent's form without knowing which agent drew it.

const (
	glanceEvery = time.Second
	// glanceOthers bounds how many other busy agents one round looks at.
	glanceOthers = 2
	// glanceArmMS keeps a key meant for the list from answering a form that
	// just appeared under it.
	glanceArmMS = 500
)

type glanceOption struct {
	label, description, check string
	cursor, text              bool
}

type glanceMenu struct {
	scope                        string
	id, state, title, tabs, hint string
	body                         []string
	options                      []glanceOption
	// ask is the form of a member without a terminal, the first of waiting.
	ask     *providerForm
	waiting int
	// cut: Core could not read the whole request.
	cut bool
}

type memberGlance struct {
	phase, status, mark string
	answerable          bool
	asks                string
	menu                *glanceMenu
}

type glanceState struct {
	views       map[string]*memberGlance
	reading     bool
	next        time.Time
	turn        int
	unsupported bool
	// member and menu own the choice below; a new question starts it again.
	member, menu string
	choice       int
	armedMS      uint64
	// drawn names the card that the last frames showed. The time in which
	// Enter is not taken starts with the frame that first draws it.
	drawn   string
	editing bool
	// tight: this frame's form does not fit, so the message field has no
	// padding.
	tight   bool
	text    tui.Editor
	sending string
	// answered: this board sent the menu an answer, so what shows next is a
	// new question, also when it looks the same.
	answered bool
	// unsure: Core could not see whether the typed answer arrived.
	unsure bool
	hits   []glanceHit
	// asking: Esc asked to cancel the form, and waits for the answer.
	asking       bool
	confirming   bool
	visibleScope string
	// unread is the menu whose request does not fit above its choices: until
	// the person has opened all of it (read), the card shows the request alone.
	unread, read string
	// from is the first request row shown while reading, more whether rows
	// follow the shown ones, and page how many are shown at once.
	from, page int
	more       bool
	// shown is the menu whose request and choice the last frame had room for.
	// Nothing else takes an answer.
	shown string
	// done are recorded forms that this board answered or cancelled. Their
	// record goes a few seconds after the form itself.
	done map[string]bool
	// moved is when each working screen last showed something new.
	moved map[string]screenMove
	ask   askView
	// stopHit is Stop this turn in the row above the message field.
	stopHit tui.Rect
	// leaveHit is Go on in a terminal in that row.
	leaveHit tui.Rect
	// stopped is when the person stopped the turn of a member that still runs.
	stopped    map[string]uint64
	askedAgain map[string]bool // members asked to repeat a lost question
}

type glanceHit struct {
	area   tui.Rect
	option int // or one of the buttons below
}

const (
	glanceAnswer = -1 - iota
	glanceCancel
	glanceKeep
	glanceRead
)

const glanceCutNote = "Only a part of this request can be read here · t answers in the terminal"

// unreadable: Core did not get the whole request, so no choice may allow it.
// Only a question takes free text or marks; that one asks for no permission.
func (m *glanceMenu) unreadable() bool {
	return m.cut && !(glanceKind(m) == "QUESTION" && slices.ContainsFunc(m.options, func(option glanceOption) bool { return option.text || option.check != "" }))
}

// cancels: the form's own key line offers Escape.
func (m *glanceMenu) cancels() bool { return strings.Contains(strings.ToLower(m.hint), "esc") }

func parseGlance(document any) *memberGlance {
	phase, ok := Str(Path(document, "phase"))
	if !ok {
		return nil
	}
	view := &memberGlance{phase: phase}
	view.status, _ = Str(Path(document, "status"))
	view.mark, _ = Str(Path(document, "mark"))
	view.answerable, _ = Path(document, "answerable").(bool)
	if asks, _ := Str(Path(document, "asks")); asks == "sign-in" || asks == "trust" {
		view.asks = asks
	}
	raw := Path(document, "menu")
	if raw == nil {
		return view
	}
	menu := &glanceMenu{}
	menu.scope, _ = Str(Path(raw, "scope"))
	menu.id, _ = Str(Path(raw, "id"))
	menu.state, _ = Str(Path(raw, "state"))
	menu.title, _ = Str(Path(raw, "title"))
	menu.tabs, _ = Str(Path(raw, "tabs"))
	menu.hint, _ = Str(Path(raw, "hint"))
	menu.cut, _ = Path(raw, "cut").(bool)
	body, _ := Arr(Path(raw, "body"))
	for _, line := range body {
		text, _ := Str(line)
		menu.body = append(menu.body, sanitize(text))
	}
	options, _ := Arr(Path(raw, "options"))
	for _, row := range options {
		var option glanceOption
		option.label, _ = Str(Path(row, "label"))
		option.description, _ = Str(Path(row, "description"))
		option.check, _ = Str(Path(row, "check"))
		option.cursor, _ = Path(row, "cursor").(bool)
		option.text, _ = Path(row, "text").(bool)
		menu.options = append(menu.options, option)
	}
	if menu.state == "" || len(menu.options) == 0 {
		return nil
	}
	view.menu = menu
	return view
}

func (g *memberGlance) equal(other *memberGlance) bool {
	if g == nil || other == nil {
		return g == other
	}
	if g.phase != other.phase || g.status != other.status || g.answerable != other.answerable || g.asks != other.asks || (g.menu == nil) != (other.menu == nil) {
		return false
	}
	return g.menu == nil || g.menu.state == other.menu.state
}

func (a *boardApp) glanceOf(id string) *memberGlance { return a.glance.views[id] }

func (a *boardApp) menuOf(id string) *glanceMenu {
	if a.chatOnly(id) {
		return a.askMenu(id)
	}
	if view := a.glance.views[id]; view != nil {
		return view.menu
	}
	return nil
}

// glanceJob looks at the open conversation's terminal each round, and takes
// turns over the other agents that are in a turn.
func (a *boardApp) glanceJob(now time.Time) (LaneJob, bool) {
	g := &a.glance
	snapshot := a.snapshot()
	if g.unsupported || g.reading || now.Before(g.next) || snapshot == nil {
		return LaneJob{}, false
	}
	var ids, others []string
	asks := false
	if id, ok := a.conversationMemberID(); ok && a.chatOnly(id) {
		asks = true
	} else if ok && canonicalIdentity(id) {
		if m := snapshot.Roster.Members[id]; m != nil && (m.Presence == nil || *m.Presence) {
			ids = append(ids, id)
		}
	}
	for _, id := range snapshot.Roster.memberIDs() {
		m := snapshot.Roster.Members[id]
		if m == nil || m.Presence != nil && !*m.Presence || slices.Contains(ids, id) || !canonicalIdentity(id) || a.chatOnly(id) {
			continue
		}
		if held := g.views[id]; m.Activity.Phase == PhaseWorking || m.Activity.Phase == PhaseUnknown || held != nil && held.phase != "" {
			others = append(others, id)
		}
	}
	for i := 0; i < min(glanceOthers, len(others)); i++ {
		ids = append(ids, others[(g.turn+i)%len(others)])
	}
	g.turn += glanceOthers
	if len(ids) == 0 && !asks {
		return LaneJob{}, false
	}
	g.reading = true
	return LaneJob{result: func(core *Core) BoardEvent {
		read := map[string]*memberGlance{}
		unsupported := false
		var forms []providerForm
		formsRead := false
		if asks {
			forms, formsRead = readProviderForms(core)
		}
		for _, id := range ids {
			value, err := core.APIWithin("pane.glance", Obj("identityId", id), 2*time.Second)
			switch {
			case err == nil:
				read[id] = parseGlance(value)
			case err.Code == "API_INPUT_INVALID" || err.Code == "API_OPERATION_UNSUPPORTED":
				unsupported = true
			case err.Code == "PANE_NOT_FOUND" || err.Code == "NAME_NOT_FOUND":
				read[id] = nil
			}
		}
		return BoardEvent{unchanged: true, apply: func(a *boardApp) {
			g := &a.glance
			g.reading, g.next, g.unsupported = false, time.Now().Add(glanceEvery), unsupported
			for id, view := range read {
				a.setGlance(id, view)
			}
			if formsRead {
				a.takeForms(forms)
			}
		}}
	}}, true
}

const (
	// quietAfterMS without anything new on its screen makes a working agent
	// quiet. Only the screen says so: it may still think or wait on a tool.
	quietAfterMS = 3 * 60 * 1000
	// quietSeenMS is how old the last look at that screen may be.
	quietSeenMS = 60 * 1000
)

type screenMove struct {
	mark         string
	atMS, seenMS uint64
}

func (g *glanceState) look(id string, view *memberGlance, now uint64) {
	if view == nil || view.mark == "" || view.phase != "working" {
		delete(g.moved, id)
		return
	}
	if g.moved == nil {
		g.moved = map[string]screenMove{}
	}
	move := g.moved[id]
	if move.mark != view.mark {
		move = screenMove{mark: view.mark, atMS: now}
	}
	move.seenMS = now
	g.moved[id] = move
}

// quiet is how long a working agent's screen has shown nothing new, once that
// is long enough to say.
func (g *glanceState) quiet(id string, now uint64) (uint64, bool) {
	move, ok := g.moved[id]
	if !ok || now < move.seenMS || now-move.seenMS > quietSeenMS || now-move.atMS < quietAfterMS {
		return 0, false
	}
	return now - move.atMS, true
}

func (a *boardApp) setGlance(id string, view *memberGlance) {
	g := &a.glance
	g.look(id, view, nowMS())
	if g.views[id].equal(view) {
		return
	}
	if g.member == id && (view == nil || view.menu == nil || view.menu.id != g.menu) {
		a.glanceClosed(id)
	}
	if g.views == nil {
		g.views = map[string]*memberGlance{}
	}
	g.views[id] = view
	a.clock.changesAt(nowMS())
}

// glanceClosed: the menu that the choice belongs to is gone from the agent's
// screen. The same menu may come back, and is a new question then. sendGlance
// holds the text of an answer that is on its way.
func (a *boardApp) glanceClosed(id string) {
	g := &a.glance
	g.menu, g.confirming, g.visibleScope = "", false, ""
	g.unread, g.read, g.from = "", "", 0
	if text := strings.TrimSpace(g.text.String()); g.sending != id && (text != "" || g.editing) {
		a.keepTypedAnswer(id, text, g.unsure)
	}
	g.editing, g.unsure, g.text = false, false, tui.NewEditor("")
}

// keepTypedAnswer puts the text of a form that closed into the message to its
// agent, after a draft that is there. The person may still be typing: the rest
// of that run is for nothing else on the board (#9009).
func (a *boardApp) keepTypedAnswer(id, text string, unsure bool) {
	said := "Question closed, answer not sent."
	if unsure {
		said = "Question closed, answer maybe sent."
	}
	switch {
	case text == "":
	case a.addToMessage(id, text):
		name := "the agent"
		if snapshot := a.snapshot(); snapshot != nil && snapshot.Roster.Members[id] != nil {
			name = singleLine(snapshot.Roster.Members[id].Name)
		}
		said += " Your text is in " + name + "'s message field."
	default:
		said += " Your text: " + text
	}
	a.say(said)
	if shown, _ := a.glanceMember(); shown == id && a.glance.editing && a.focused() == PaneReplies && a.input == nil && !a.searching && !a.modalOpen() && a.menu == nil {
		a.typed = typedRun{at: time.Now(), closed: said}
	}
}

// addToMessage adds text to the message for an agent, open or kept.
func (a *boardApp) addToMessage(id, text string) bool {
	if a.view.meID == nil {
		return false
	}
	key := draftKey{sender: *a.view.meID, recipient: id}
	if input := a.input; input != nil && input.draftKey != nil && *input.draftKey == key {
		if !input.text.IsEmpty() {
			// The person may be writing in it: the cursor stays.
			return input.text.Append("\n\n"+text, messageLimit)
		}
		return input.text.Insert(text, messageLimit)
	}
	draft := a.composer.drafts[key]
	draft.text = draft.text.Clone()
	if end := draft.text.Len(); end > 0 {
		text = "\n\n" + text
		if !draft.text.ReplaceRange(tui.ByteRange{Start: end, End: end}, text, messageLimit) {
			return false
		}
	} else if !draft.text.Insert(text, messageLimit) {
		return false
	}
	if a.composer.drafts == nil {
		a.composer.drafts = map[draftKey]composerDraft{}
	}
	a.composer.drafts[key] = draft
	return true
}

// glanceMember is the agent whose open menu the right pane shows.
func (a *boardApp) glanceMember() (string, *glanceMenu) {
	if a.tab != TabAgents || a.rightTab != RightTalk || a.flow.open || a.conversation.screenMode {
		return "", nil
	}
	selected := a.workspace.Selected
	if selected == nil || selected.Kind != TargetMember {
		return "", nil
	}
	return selected.Identity, a.menuOf(selected.Identity)
}

func (g *glanceState) follow(member string, menu *glanceMenu, now uint64) {
	same := g.member == member && g.menu == menu.id
	if !same {
		g.ask = askView{}
	}
	if same && !g.answered {
		g.choice = min(g.choice, len(menu.options)-1)
		return
	}
	if !same {
		g.text, g.unsure = tui.NewEditor(""), false
	}
	g.confirming, g.visibleScope, g.answered = false, "", false
	g.unread, g.read, g.drawn, g.from = "", "", "", 0
	g.member, g.menu, g.armedMS, g.editing, g.asking = member, menu.id, now+glanceArmMS, false, false
	if menu.ask != nil {
		g.choice = -1
		return
	}
	g.choice = max(0, slices.IndexFunc(menu.options, func(option glanceOption) bool { return option.cursor }))
}

func (a *boardApp) glanceKey(key tui.KeyEvent) bool {
	member, menu := a.glanceMember()
	if menu != nil && a.input != nil && a.input.draftKey != nil && a.input.text.IsEmpty() && !a.modalOpen() && key.Modifiers == 0 &&
		(key.Code.Kind == tui.KeyUp || key.Code.Kind == tui.KeyDown) && key.Kind != tui.KeyRelease {
		// An empty message box gives way to the form above it.
		a.input = nil
		a.focus = 1
		a.glance.armedMS = nowMS() + glanceArmMS
	}
	if menu == nil && a.input == nil && !a.searching && !a.modalOpen() && a.menu == nil && key.Kind == tui.KeyPress && key.Modifiers == 0 && a.focused() == PaneReplies {
		if id, ok := a.conversationMemberID(); ok && a.chatOnly(id) {
			switch state := a.stateOf(id); {
			case key.Code == tui.CharKey('t'):
				a.leaveChatOnly(id)
				a.confirm.typed = true
				return true
			case key.Code == tui.CharKey('s') && state != nil && state.busy:
				a.confirmWith("Stop this turn of "+a.memberName(id)+"?", []string{"What it has done so far stays, and so does its conversation."}, stateStop, false, func(a *boardApp) { a.stopTurn(id) })
				a.confirm.typed = true
				return true
			}
		}
	}
	if menu == nil || a.input != nil || a.searching || a.modalOpen() || a.menu != nil || key.Kind == tui.KeyRelease {
		return false
	}
	g := &a.glance
	g.follow(member, menu, nowMS())
	if a.focused() != PaneReplies {
		// From the list, Enter goes to the open form and answers nothing.
		if key.Code.Kind == tui.KeyEnter && key.Modifiers == 0 && a.focused() == PaneRows {
			a.focus, g.armedMS = 1, nowMS()+glanceArmMS
			return true
		}
		return false
	}
	if g.unread == menu.id && !g.asking && g.readKey(key) {
		return true
	}
	if g.confirming {
		switch key.Code {
		case tui.CharKey('y'):
			if key.Kind == tui.KeyPress && key.Modifiers == 0 {
				a.answerGlance(member, menu)
			}
		case tui.KeyCode{Kind: tui.KeyEsc}, tui.CharKey('n'):
			g.confirming = false
		}
		return true
	}
	if g.asking {
		switch code := key.Code; {
		case code == tui.CharKey('y') || code.Kind == tui.KeyEnter:
			if key.Kind == tui.KeyPress {
				a.cancelGlance(member, menu)
			}
		case code.Kind == tui.KeyEsc || code == tui.CharKey('n'):
			g.asking = false
		}
		return true
	}
	if g.editing {
		switch {
		case key.Code.Kind == tui.KeyEsc:
			g.editing = false
		case key.Code.Kind == tui.KeyUp || key.Code.Kind == tui.KeyDown:
			// The typed text stays for when the choice comes back.
			g.choose(menu, g.choice+map[bool]int{true: -1, false: 1}[key.Code.Kind == tui.KeyUp])
		case key.Code.Kind == tui.KeyEnter:
			a.answerGlance(member, menu)
		case key.Code.Kind == tui.KeyChar && unicode.IsControl(key.Code.Char):
		default:
			g.text.Key(key, 64, formOtherLimit)
		}
		return true
	}
	if key.Modifiers != 0 {
		return false
	}
	if menu.ask != nil && key.Code.Kind == tui.KeyChar {
		if key.Code == tui.CharKey('t') && key.Kind == tui.KeyPress {
			a.leaveChatOnly(member)
			a.confirm.typed = true
			return true
		}
		return false
	}
	switch code := key.Code; {
	case code.Kind == tui.KeyPageDown && a.askScroll(g.ask.page), code.Kind == tui.KeyPageUp && a.askScroll(-g.ask.page):
	case menu.ask != nil && g.ask.open != menu.id && code.Kind == tui.KeyDown && a.askScroll(1),
		menu.ask != nil && g.ask.open != menu.id && code.Kind == tui.KeyUp && a.askScroll(-1):
	case menu.ask != nil && g.ask.open != menu.id && code.Kind == tui.KeyEnter && g.ask.page > 0:
		a.say("Read on with PgDn; the choices come after the last line.")
	case menu.ask != nil && g.ask.open != menu.id && code.Kind != tui.KeyLeft:
		return false
	case code.Kind == tui.KeyUp || code == tui.CharKey('k'):
		g.choose(menu, g.choice-1)
	case code.Kind == tui.KeyDown || code == tui.CharKey('j'):
		g.choose(menu, g.choice+1)
	case code.Kind == tui.KeyChar && code.Char >= '1' && code.Char <= '9':
		if at := int(code.Char - '1'); at < len(menu.options) {
			g.choose(menu, at)
		}
	case code.Kind == tui.KeyEnter || code == tui.CharKey(' ') && menu.options[g.choice].check != "":
		if key.Kind == tui.KeyPress && nowMS() >= g.armedMS {
			a.answerGlance(member, menu)
		}
	case code.Kind == tui.KeyEsc && menu.cancels() && g.sending == "":
		g.asking = true
	case code.Kind == tui.KeyLeft:
		a.leaveReplies()
	default:
		return false
	}
	return true
}

// readKey moves through a request that does not fit. Only Enter goes on to the
// choices, and not before the last row was on the screen.
func (g *glanceState) readKey(key tui.KeyEvent) bool {
	if key.Modifiers != 0 {
		return false
	}
	switch code := key.Code; {
	case code.Kind == tui.KeyUp || code == tui.CharKey('k'):
		g.scrollRequest(-1)
	case code.Kind == tui.KeyDown || code == tui.CharKey('j'):
		g.scrollRequest(1)
	case code.Kind == tui.KeyPageUp:
		g.scrollRequest(-g.page)
	case code.Kind == tui.KeyPageDown:
		g.scrollRequest(g.page)
	case code.Kind == tui.KeyEnter:
		if key.Kind == tui.KeyPress && nowMS() >= g.armedMS {
			g.readOn()
		}
	case code.Kind == tui.KeyChar && code.Char >= '1' && code.Char <= '9' || code == tui.CharKey(' '):
	default:
		return false
	}
	return true
}

func (g *glanceState) arm(card string) {
	if g.drawn != card {
		g.drawn, g.armedMS = card, nowMS()+glanceArmMS
	}
}

func (g *glanceState) readLabel() string {
	if g.more {
		return "read on"
	}
	return "show the choices"
}

func (g *glanceState) scrollRequest(rows int) {
	if rows > 0 && !g.more {
		return
	}
	g.from = max(0, g.from+rows)
}

func (g *glanceState) readOn() {
	g.armedMS = nowMS() + glanceArmMS
	if g.more {
		g.scrollRequest(max(1, g.page))
		return
	}
	g.read, g.unread = g.unread, ""
}

// formOpen: the selected agent's form takes Enter, from the list too.
func (a *boardApp) formOpen() bool {
	_, menu := a.glanceMember()
	return menu != nil
}

// formFooter is the bottom line's part of the keys while a form has the
// keyboard: every key it takes for itself, and whether it takes them all.
func (a *boardApp) formFooter() (takes func(event string) bool, own []keyHint) {
	_, menu := a.glanceMember()
	if menu == nil || a.input != nil || a.focused() != PaneReplies {
		return nil, nil
	}
	g := &a.glance
	switch {
	case g.unread == menu.id && !g.asking:
		return nil, []keyHint{{"⏎", g.readLabel()}, {"↑↓", "scroll"}, {"←", "list"}, {"v", "screen"}, {"t", "terminal"}}
	case g.confirming:
		return nil, []keyHint{{"y", "confirm"}, {"Esc", "back"}}
	case g.asking:
		return nil, []keyHint{{"⏎", "cancel it"}, {"Esc", "keep it"}}
	case g.editing:
		return nil, []keyHint{{"↑↓", "choose"}, {"⏎", "answer"}, {"Esc", "stop typing"}}
	}
	return func(event string) bool {
		if menu.ask != nil {
			return event == "up" || event == "down" || event == "left" || event == "enter" || event == "t"
		}
		switch event {
		case "up", "down", "left", "enter", "j", "k":
			return true
		case "esc":
			return menu.cancels()
		case "space":
			return menu.options[min(g.choice, len(menu.options)-1)].check != ""
		}
		return len(event) == 1 && event[0] >= '1' && event[0] <= '9'
	}, nil
}

// choose moves the choice. An option that takes text is ready for typing at
// once, as in the agent's own terminal.
func (g *glanceState) choose(menu *glanceMenu, at int) {
	g.confirming = false
	g.choice = min(max(0, at), len(menu.options)-1)
	g.editing = menu.options[g.choice].text
}

// typed: the form that the typed answer belongs to is still open.
func (g *glanceState) typed() bool {
	view := g.views[g.member]
	return g.ask.form != "" && g.ask.form == g.menu || view != nil && view.menu != nil && view.menu.id == g.menu
}

func (a *boardApp) glancePaste(text string) bool {
	if _, menu := a.glanceMember(); menu == nil || !a.glance.editing || a.input != nil {
		return false
	}
	a.glance.text.Insert(pastedLine(text), formOtherLimit)
	return true
}

func (a *boardApp) glanceMouse(event tui.MouseEvent) bool {
	member, menu := a.glanceMember()
	if (event.Kind == tui.MouseScrollUp || event.Kind == tui.MouseScrollDown) && !a.modalOpen() && a.menu == nil &&
		a.glance.ask.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		return a.askScroll(map[bool]int{true: -3, false: 3}[event.Kind == tui.MouseScrollUp])
	}
	if !a.modalOpen() && a.menu == nil && left(event, tui.MouseDown) && a.glance.stopHit.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		if id, ok := a.conversationMemberID(); ok {
			a.stopTurn(id)
			return true
		}
	}
	if !a.modalOpen() && a.menu == nil && left(event, tui.MouseDown) && a.glance.leaveHit.Contains(tui.Position{X: event.Column, Y: event.Row}) {
		if id, ok := a.conversationMemberID(); ok {
			a.leaveChatOnly(id)
			return true
		}
	}
	if menu == nil || a.modalOpen() || a.menu != nil || !left(event, tui.MouseDown) {
		return false
	}
	for _, hit := range a.glance.hits {
		if !hit.area.Contains(tui.Position{X: event.Column, Y: event.Row}) {
			continue
		}
		a.focus = 1
		a.glance.follow(member, menu, nowMS())
		switch g := &a.glance; {
		case hit.option == glanceCancel && g.asking:
			a.cancelGlance(member, menu)
		case hit.option == glanceCancel:
			g.asking = true
		case hit.option == glanceKeep:
			g.asking = false
		case hit.option == glanceRead:
			if nowMS() >= g.armedMS {
				g.readOn()
			}
		case hit.option == glanceAnswer:
			if nowMS() >= g.armedMS {
				a.answerGlance(member, menu)
			}
		default:
			g.asking = false
			g.choose(menu, hit.option)
		}
		return true
	}
	return false
}

func (a *boardApp) answerGlance(member string, menu *glanceMenu) {
	if menu.ask != nil {
		a.answerAsk(member, menu)
		return
	}
	g := &a.glance
	view := g.views[member]
	if g.sending != "" || view == nil || g.choice >= len(menu.options) || g.unread == menu.id {
		return
	}
	if menu.unreadable() {
		a.notice = &boardNotice{text: glanceCutNote + ".", failed: true}
		return
	}
	if g.shown != "" && g.shown != menu.id {
		return // The frame that the person saw held another request.
	}
	if g.shown != menu.id && menu.scope == "" {
		a.notice = &boardNotice{text: "There is no room to show the whole request · make the window larger, or press t to answer in the terminal.", failed: true}
		return
	}
	if !view.answerable {
		a.notice = &boardNotice{text: "This terminal host takes no answer from here · press t to answer in the terminal.", failed: true}
		return
	}
	option := menu.options[g.choice]
	if menu.scope != "" {
		if menu.scope == "terminal" || g.visibleScope != menu.state {
			a.say("Press t to review the full permission in the terminal.")
			return
		}
		if option.label == "Allow" || option.label == "Always allow" {
			if !g.confirming {
				g.confirming = true
				g.armedMS = nowMS() + glanceArmMS
				return
			}
			g.confirming = false
		}
	}
	text := ""
	if option.text {
		if !g.editing {
			g.editing = true
			return
		}
		if text = strings.TrimSpace(g.text.String()); text == "" {
			return
		}
	}
	label := singleLine(option.label)
	done := "✓ Answered · " + label
	switch {
	case menu.scope == "picker":
		done = "Scope selected · review Allow or Reject"
	case menu.scope == "decision" && g.choice == 0:
		done = "Review the permission scope"
	case option.check == "on":
		done = "✓ Cleared · " + label
	case option.check == "off":
		done = "✓ Marked · " + label + " · choose Submit when done"
	case text != "":
		done = "✓ Answered · " + singleLine(text)
	}
	// A mark leaves the menu open, and the choice where it is.
	a.sendGlance(member, done, option.check == "", Obj("identityId", member, "state", menu.state, "option", Num(uint64(g.choice)), "text", text))
}

// cancelGlance closes the form with its own Escape key; the agent learns that
// the person gave no answer.
func (a *boardApp) cancelGlance(member string, menu *glanceMenu) {
	g := &a.glance
	g.asking = false
	view := g.views[member]
	if g.sending != "" || view == nil {
		return
	}
	if !view.answerable {
		a.notice = &boardNotice{text: "This terminal host takes no answer from here · press t to cancel it in the terminal.", failed: true}
		return
	}
	a.sendGlance(member, "✓ Cancelled · the agent got no answer", true, Obj("identityId", member, "state", menu.state, "cancel", true))
}

// openForms are the member's recorded forms without the ones that this board
// has just answered or cancelled.
func (a *boardApp) openForms(snapshot *OpsWorkspaceSnapshot, member string) []providerForm {
	return slices.DeleteFunc(snapshot.memberForms(member), func(form providerForm) bool { return a.glance.done[form.formID] })
}

// sendGlance sends an answer; closes says that the menu goes with it.
func (a *boardApp) sendGlance(member, done string, closes bool, input *Object) {
	a.glance.sending = member
	typed, answer := strings.TrimSpace(a.glance.text.String()), input.Get("text")
	menu := a.menuOf(member).id
	a.submit("", func(core *Core) func(*boardApp) {
		value, err := core.APIWithin("pane.choose", input, 9*time.Second)
		return func(a *boardApp) {
			g := &a.glance
			g.sending, g.next = "", time.Time{}
			unsure := false
			switch {
			case err == nil:
				if g.member == member {
					g.editing, g.text, g.answered = false, tui.NewEditor(""), closes
				}
				view := parseGlance(value)
				a.setGlance(member, view)
				if snapshot := a.snapshot(); snapshot != nil && (view == nil || view.menu == nil) {
					g.done = map[string]bool{}
					for _, form := range snapshot.memberForms(member) {
						g.done[form.formID] = true
					}
				}
				a.notice = &boardNotice{text: done}
			case err.Code == "FORM_CLOSED":
				a.notice = &boardNotice{text: "The question was already closed in the terminal. Nothing was sent."}
			case err.Code == "FORM_DELIVERY_UNCERTAIN" || err.Code == "SQUAD_CORE_UNAVAILABLE":
				unsure = answer != nil && answer != ""
				if g.member == member {
					g.answered, g.unsure = closes, unsure
				}
				a.notice = &boardNotice{text: "Answer sent, but the form did not change · press v to check its screen.", failed: true}
			default:
				a.notice = &boardNotice{text: "✕ " + singleLine(err.Message), failed: true}
			}
			if open := a.menuOf(member); err != nil && typed != "" && (open == nil || open.id != menu) {
				a.keepTypedAnswer(member, typed, unsure) // it closed meanwhile
			}
		}
	})
}

// formCard is one open form as the pane draws it, from a live menu or from
// what the provider's hook recorded.
type formCard struct {
	id                   string // the live menu's
	scopeState           string
	kind, tabs, question string
	body                 []string
	options              []glanceOption
	choice               int
	live                 bool
	foot                 []keyHint
	button               string
	note                 string
	cancels              bool
	// unkeyed: another part of the board has the keyboard, so the buttons
	// here take only the mouse.
	unkeyed bool
	// ask is the form of a member without a terminal, and lines the part of its
	// text that shows.
	ask   *providerForm
	lines []formRow
	// field is how many rows the typed answer may take; 0 is all of it.
	field int
	// compact: a page of the text alone, without blank rows.
	compact bool
}

func glanceKind(menu *glanceMenu) string {
	if menu.scope != "" {
		return "PERMISSION"
	}
	text := strings.ToLower(menu.title + " " + strings.Join(menu.body, " "))
	switch {
	case strings.Contains(text, "plan") && strings.Contains(text, "proceed"):
		return "PLAN"
	case strings.Contains(text, "proceed") || strings.Contains(text, "would you like to run") || strings.Contains(text, "allow") || strings.Contains(text, "make this edit"):
		return "PERMISSION"
	}
	return "QUESTION"
}

// glanceBrief is a menu in a few words for the list: a bare "Do you want to
// proceed?" says less than the command that it asks about.
func glanceBrief(menu *glanceMenu) string {
	if glanceKind(menu) == "PERMISSION" && strings.HasPrefix(strings.TrimSpace(menu.title), "Do you want") {
		seen := 0
		for _, line := range menu.body {
			if line = strings.TrimSpace(line); line != "" {
				if seen++; seen == 2 {
					return singleLine(line)
				}
			}
		}
	}
	return singleLine(strings.TrimSpace(menu.title))
}

// openForm is the selected agent's form, the live menu before the record.
func (a *boardApp) openForm(snapshot *OpsWorkspaceSnapshot, identity string) *formCard {
	g := &a.glance
	if menu := a.menuOf(identity); menu != nil && menu.ask != nil {
		return a.askCard(identity, menu)
	} else if menu != nil {
		g.follow(identity, menu, nowMS())
		card := &formCard{id: menu.id, kind: glanceKind(menu), tabs: menu.tabs, question: menu.title, body: menu.body, options: menu.options, choice: g.choice, live: true, button: "Answer"}
		if menu.options[g.choice].check != "" {
			card.button = "Mark"
		}
		card.foot = []keyHint{{"↑↓", "choose"}, {"←", "list"}, {"v", "screen"}, {"t", "terminal"}}
		card.cancels = menu.cancels()
		if menu.unreadable() {
			// Nobody allows what they cannot read whole. Refusing stays possible.
			card.live, card.options, card.button = false, nil, ""
			card.foot = []keyHint{{"t", "read all of it and answer there"}, {"v", "screen"}}
			card.note = glanceCutNote
		}
		if menu.scope != "" {
			card.scopeState = menu.state
			switch menu.scope {
			case "terminal":
				card.live = false
				card.button = ""
				card.options = nil
				card.foot = []keyHint{{"t", "review in terminal"}, {"v", "screen"}}
			case "picker":
				card.button = "Set scope"
				card.note = "Choose a scope, then review Allow or Reject."
			case "decision":
				card.button = "Open scope"
				if g.choice > 0 {
					card.button = menu.options[g.choice].label
				}
			}
			if g.confirming {
				card.button = "Confirm"
				card.note = "y confirm · Esc back"
				card.foot = nil
			}
		}
		card.unkeyed = a.focused() != PaneReplies || a.input != nil
		switch {
		case g.sending == identity:
			card.note, card.button, card.cancels = "Sending…", "", false
		case a.focused() != PaneReplies:
			g.asking = false
			card.cancels, card.foot = false, []keyHint{{"⏎", "go to the form"}, {"v", "screen"}}
		case g.asking:
			card.note = "Cancel this " + strings.ToLower(card.kind) + "? The agent gets no answer and stops or goes on without it."
		case g.editing:
			card.cancels, card.foot = false, []keyHint{{"↑↓", "choose"}, {"Esc", "stop typing"}}
		case a.input != nil:
			card.cancels, card.foot = false, []keyHint{{"↑↓", "answer the form"}}
		}
		return card
	}
	forms := a.openForms(snapshot, identity)
	if len(forms) == 0 {
		return nil
	}
	form := forms[0]
	card := &formCard{kind: "QUESTION", choice: -1}
	if len(forms) > 1 {
		card.tabs = "1 of " + itoa(len(forms)) + " open forms"
	}
	switch {
	case form.kind == "permission" && form.tool != nil:
		card.kind, card.question = "PERMISSION", "Allow "+form.tool.name+"?"
		card.body = strings.Split(toolRequest(form.tool.summary), "\n")
	case form.plan != nil:
		card.kind, card.question, card.body = "PLAN", "Approve this plan?", strings.Split(*form.plan, "\n")
	}
	for i, question := range form.questions {
		if i > 0 {
			card.options = append(card.options, glanceOption{label: question.text, check: "title"})
		} else {
			card.question = question.text
			if question.header != nil {
				card.tabs = *question.header
			}
		}
		for _, option := range question.options {
			row := glanceOption{label: option.label}
			if option.description != nil {
				row.description = *option.description
			}
			card.options = append(card.options, row)
		}
	}
	if message, ok := a.providerAnswer.message(form); ok {
		card.note = message
	}
	if a.providerAnswerHint() != "" {
		card.foot, card.button, card.unkeyed = []keyHint{{"f", "answer"}}, "Answer", true
	} else {
		card.foot = []keyHint{{"v", "screen"}, {"t", "answer in the terminal"}}
	}
	switch {
	case snapshot.FormsStale && form.truncated:
		card.note = "Stale and shortened · read it in the terminal."
	case snapshot.FormsStale:
		card.note = "Stale · its current state could not be read."
	case form.truncated:
		card.note = "Shortened · read all of it in the terminal."
	}
	return card
}

// toolRequest makes a tool's raw JSON input readable: the command or file
// first, then the reason.
func toolRequest(summary string) string {
	value, err := Decode([]byte(summary))
	object, ok := value.(*Object)
	if err != nil || !ok {
		return summary
	}
	var lines []string
	for _, key := range []string{"command", "cmd", "file_path", "notebook_path", "url", "query", "pattern"} {
		if text, ok := Str(object.Get(key)); ok && text != "" {
			if key == "command" || key == "cmd" {
				text = "$ " + text
			}
			lines = append(lines, text)
			break
		}
	}
	for _, key := range []string{"description", "justification", "prompt"} {
		if text, ok := Str(object.Get(key)); ok && text != "" {
			lines = append(lines, text)
			break
		}
	}
	if len(lines) == 0 {
		return summary
	}
	return strings.Join(lines, "\n")
}

type formRow struct {
	line   tui.Line
	option int // -1 for none
	picked bool
	caret  int // cells from the row's start; 0 for none
}

// formRows is the card's text: what is asked, the options and the note.
func (a *boardApp) formRows(card *formCard, inner int) (head, rows, foot []formRow, bodyRows int) {
	look := a.look
	text, muted := look.role(clistyle.RoleText), look.role(clistyle.RoleMuted)
	ink := look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
	add := func(to *[]formRow, option int, picked bool, spans ...tui.Span) {
		*to = append(*to, formRow{line: tui.LineFromSpans(spans...), option: option, picked: picked})
	}
	for _, line := range card.body {
		style := muted
		if strings.HasPrefix(strings.TrimSpace(line), "$ ") {
			style = look.role(clistyle.RoleAccent)
		}
		for _, part := range noteWrap(sanitize(line), inner) {
			add(&head, -1, false, tui.StyledSpan(part, style))
		}
	}
	if len(card.body) > 0 {
		add(&head, -1, false)
	}
	bodyRows = len(head)
	if head = append(head, card.lines...); len(card.lines) > 0 && (card.question != "" || len(card.options) > 0) {
		add(&head, -1, false)
	}
	if card.question != "" || card.ask == nil {
		for _, part := range noteWrap(sanitize(card.question), inner) {
			add(&head, -1, false, tui.StyledSpan(part, text.WithModifier(tui.ModifierBold)))
		}
		add(&head, -1, false)
	}
	number := 0
	for i, option := range card.options {
		if option.check == "title" {
			number = 0
			add(&rows, -1, false)
			for _, part := range noteWrap(sanitize(option.label), inner) {
				add(&rows, -1, false, tui.StyledSpan(part, text.WithModifier(tui.ModifierBold)))
			}
			continue
		}
		number++
		picked := card.live && i == card.choice
		cap := " " + itoa(number) + " "
		mark := ""
		glyph := cardGlyph{ascii: a.asciiGlyphs}
		if card.ask != nil {
			cap = " " + map[bool]string{true: glyph.pick("●", "*"), false: glyph.pick("○", "o")}[picked] + " "
		}
		switch option.check {
		case "on":
			mark = glyph.pick("☑ ", "[x] ")
		case "off":
			mark = glyph.pick("☐ ", "[ ] ")
		}
		capStyle, labelStyle := look.keycap(false), text
		if picked {
			capStyle, labelStyle = look.keycap(true).WithModifier(tui.ModifierBold), text.WithModifier(tui.ModifierBold)
		}
		label := mark + option.label
		indent := clistyle.DisplayWidth(cap) + 1
		if picked && a.glance.editing {
			// The real text cursor stands here, so an input method shows what
			// it composes in the field.
			editor := &a.glance.text
			layout := editor.Layout(uint16(max(1, inner-indent)))
			selected := editor.Selection()
			lines, first := *layout.Lines, 0
			if card.field > 0 && len(lines) > card.field {
				// The rows around the text cursor.
				first = min(max(layout.Cursor[0]-card.field+1, 0), len(lines)-card.field)
				lines = lines[first : first+card.field]
			}
			for j, line := range lines {
				lead := []tui.Span{tui.StyledSpan(cap, capStyle), tui.RawSpan(" ")}
				if j > 0 {
					lead = []tui.Span{tui.RawSpan(strings.Repeat(" ", indent))}
				}
				for _, cell := range line.Cells {
					style := look.role(clistyle.RoleAccent)
					if cell.Source.Start < selected.End && cell.Source.End > selected.Start {
						style = look.selection()
					}
					lead = append(lead, tui.StyledSpan(cell.Text, style))
				}
				if editor.IsEmpty() {
					prompt := "Type your answer"
					if card.ask != nil && card.ask.decides() {
						prompt = "Type why; the agent reads it"
					}
					lead = append(lead, tui.StyledSpan(prompt, muted))
				}
				add(&rows, i, true, lead...)
				if first+j == layout.Cursor[0] {
					rows[len(rows)-1].caret = indent + layout.Cursor[1]
				}
			}
			continue
		}
		for j, part := range noteWrap(sanitize(label), max(1, inner-indent)) {
			if j == 0 {
				add(&rows, i, picked, tui.StyledSpan(cap, capStyle), tui.RawSpan(" "), tui.StyledSpan(part, labelStyle))
			} else {
				add(&rows, i, picked, tui.RawSpan(strings.Repeat(" ", indent)), tui.StyledSpan(part, labelStyle))
			}
		}
		if option.description != "" {
			for _, part := range noteWrap(sanitize(option.description), max(1, inner-indent)) {
				add(&rows, i, picked, tui.RawSpan(strings.Repeat(" ", indent)), tui.StyledSpan(part, muted))
			}
		}
	}
	if card.note != "" {
		add(&foot, -1, false, tui.StyledSpan(fitCaption(card.note, inner), ink))
	}
	return head, rows, foot, bodyRows
}

// formLimit is how many text rows a form may take from an area.
func formLimit(height uint16) int {
	limit := int(height) - 2
	if limit > 16 {
		limit = max(16, limit*3/4)
	}
	return limit
}

// formFits: every option shows with the form's usual blank rows.
func (a *boardApp) formFits(card *formCard, area tui.Rect) bool {
	head, rows, foot, bodyRows := a.formRows(card, int(area.Width)-4)
	over := len(head) + len(rows) + len(foot) + 1 - formLimit(area.Height)
	return over <= 0 || over < bodyRows
}

// formFitsBare: every option shows once the blank rows are gone.
func (a *boardApp) formFitsBare(card *formCard, area tui.Rect) bool {
	head, rows, foot, bodyRows := a.formRows(card, int(area.Width)-4)
	kept := min(bodyRows, 1)
	return kept+len(dropBlankRows(head[bodyRows:]))+len(dropBlankRows(rows))+len(foot) <= formLimit(area.Height)
}

func dropBlankRows(rows []formRow) []formRow {
	return slices.DeleteFunc(rows, func(row formRow) bool { return row.option < 0 && row.line.Width() == 0 })
}

// paintFormCard docks the form above the composer and returns the space left
// for the chat.
func (a *boardApp) paintFormCard(b *tui.Buffer, area tui.Rect, card *formCard) tui.Rect {
	a.glance.hits = a.glance.hits[:0]
	a.glance.visibleScope, a.glance.shown = "", ""
	if area.Width < 24 || area.Height < 4 {
		return area
	}
	look := a.look
	focused := a.focused() == PaneReplies && a.input == nil
	inner := int(area.Width) - 4
	text, muted := look.role(clistyle.RoleText), look.role(clistyle.RoleMuted)
	ink := look.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold)
	head, rows, foot, bodyRows := a.formRows(card, inner)
	// The question, the choice and the keys outlive the context above them.
	limit := formLimit(area.Height)
	if card.scopeState != "" && card.live {
		if len(head)+len(rows)+len(foot)+1 <= limit && inner >= 24 {
			a.glance.visibleScope = card.scopeState
		} else {
			card.button = ""
			card.live = false
			card.foot = []keyHint{{"t", "review in terminal"}}
			head = []formRow{{line: tui.StyledLine("Permission required", ink), option: -1}}
			rows = nil
			foot = nil
		}
	}
	g := &a.glance
	if card.live {
		g.unread = ""
	}
	over := len(head) + len(rows) + len(foot) + 1 - limit
	if over > 0 && bodyRows > 0 && card.live && !g.asking && !g.editing && g.sending == "" && g.read != card.id {
		// Nobody answers what they cannot read: the request comes first, alone.
		g.unread = card.id
		g.arm(card.id + " request")
		request := head[:bodyRows-1]
		g.page = min(max(1, limit-1), len(request))
		g.from = min(g.from, len(request)-g.page)
		g.more = g.from+g.page < len(request)
		card.tabs = "lines " + itoa(g.from+1) + "–" + itoa(g.from+g.page) + " of " + itoa(len(request))
		head, rows, foot = request[g.from:g.from+g.page], nil, nil
		card.button, card.options = "", nil
		card.foot = []keyHint{{"↑↓", "scroll"}, {"v", "screen"}, {"t", "terminal"}}
		if !focused {
			card.foot = []keyHint{{"⏎", "go to the form"}, {"v", "screen"}}
		}
	} else if over > 0 && bodyRows > 0 {
		cut := min(over+1, bodyRows)
		head = append([]formRow{{line: tui.StyledLine("… "+itoa(cut)+" more lines · v shows the screen", muted), option: -1}}, head[cut:]...)
	}
	room, frame := max(1, limit-len(head)-len(foot)-1), 3
	if len(rows) > room {
		// The options come before the blank rows around them.
		head, rows = dropBlankRows(head), dropBlankRows(rows)
		room, frame = max(1, limit-len(head)-len(foot)), 2
	}
	cut := ""
	if len(rows) > room {
		at := slices.IndexFunc(rows, func(row formRow) bool { return row.caret > 0 })
		if at < 0 {
			at = max(0, slices.IndexFunc(rows, func(row formRow) bool { return row.picked }))
		}
		from := min(max(0, at-room/2), len(rows)-room)
		rows = rows[from : from+room]
		shown := map[int]bool{}
		for _, row := range rows {
			if row.option >= 0 {
				shown[row.option] = true
			}
		}
		total := 0
		for _, option := range card.options {
			if option.check != "title" {
				total++
			}
		}
		if len(shown) < total {
			cut = "   " + itoa(len(shown)) + " of " + itoa(total) + " options shown"
		}
	}
	all := append(append(head, rows...), foot...)
	if card.compact {
		frame = 2
	}
	height := min(uint16(len(all)+frame), area.Height)
	outer := tui.NewRect(area.X, area.Bottom()-height, area.Width, height)
	if card.ask != nil {
		a.glance.ask.area = outer
	}
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	edge := look.role(clistyle.RoleWaiting)
	if !focused {
		edge = look.role(clistyle.RoleMuted)
	}
	wash := look.wash(clistyle.RoleWaiting, 7)
	for y := outer.Y; y < outer.Bottom(); y++ {
		for x := outer.X; x < outer.Right(); x++ {
			cell := b.At(x, y)
			cell.Reset()
			cell.SetStyle(text.Patch(wash))
		}
		b.SetString(outer.X, y, glyph.pick("┃", "|"), edge.Patch(wash))
	}
	title := []tui.Span{roleChip("◆", clistyle.RoleWaiting, look), tui.StyledSpan("  "+card.kind, ink)}
	if cut != "" {
		title = append(title, tui.StyledSpan(cut, muted))
	}
	if card.tabs != "" {
		title = append(title, tui.StyledSpan("   "+singleLine(card.tabs), muted))
	}
	put := func(y uint16, line tui.Line) {
		for i := range line.Spans {
			if !line.Spans[i].Style.HasBg {
				line.Spans[i].Style = line.Spans[i].Style.Patch(wash)
			}
		}
		tui.PaintLeft(b, tui.NewRect(outer.X+2, y, outer.Width-3, 1), line)
	}
	put(outer.Y, tui.LineFromSpans(title...))
	for i, row := range all {
		y := outer.Y + 1 + uint16(i)
		if y >= outer.Bottom()-1 {
			break
		}
		if row.picked {
			g.shown = card.id
			g.arm(card.id)
			fill := look.wash(clistyle.RoleWaiting, 24)
			for x := outer.X + 1; x < outer.Right(); x++ {
				if fill.HasBg {
					b.At(x, y).SetStyle(fill)
				}
			}
			for j := range row.line.Spans {
				if fill.HasBg && !row.line.Spans[j].Style.HasBg {
					row.line.Spans[j].Style = row.line.Spans[j].Style.Patch(fill)
				}
			}
			if i == 0 || !all[i-1].picked {
				b.SetString(outer.X+1, y, glyph.pick("▸", ">"), ink.Patch(fill))
			}
		}
		put(y, row.line)
		if row.caret > 0 && focused && !a.modalOpen() && a.menu == nil {
			a.inputCaret = &tui.Position{X: min(outer.X+2+uint16(row.caret), outer.Right()-1), Y: y}
		}
		if row.option >= 0 && card.live {
			a.glance.hits = append(a.glance.hits, glanceHit{tui.NewRect(outer.X+1, y, outer.Width-1, 1), row.option})
		}
	}
	last := outer.Bottom() - 1
	x := outer.X + 2
	button := func(label string, kind tui.ChipKind, state tui.ChipState, option int) {
		b.SetString(x, last, label, tui.ScreenChip(look.Theme, kind, state, look.Depth).WithModifier(tui.ModifierBold))
		hit := tui.NewRect(x, last, uint16(clistyle.DisplayWidth(label)), 1).Intersect(outer)
		a.glance.hits = append(a.glance.hits, glanceHit{hit, option})
		x += hit.Width + 1
	}
	if card.live && a.glance.asking && card.button != "" {
		button(" ⏎ Cancel it ", tui.ChipKindSecondary, tui.ChipStateHot, glanceCancel)
		button(" Esc Keep it ", tui.ChipKindSecondary, tui.ChipStateIdle, glanceKeep)
		card.button, card.cancels, card.foot = "", false, nil
	}
	if card.live && g.unread != "" && g.unread == card.id {
		label := " " + strings.ToUpper(g.readLabel()[:1]) + g.readLabel()[1:] + " "
		if focused {
			label = " ⏎" + label
		}
		button(label, tui.ChipKindSecondary, tui.ChipStateHot, glanceRead)
	}
	if card.button != "" {
		label := " ⏎ " + card.button + " "
		if card.unkeyed {
			label = " " + card.button + " "
		} else if card.scopeState != "" && a.glance.confirming {
			label = " y Confirm "
		}
		style := tui.ScreenChip(look.Theme, tui.ChipKindSecondary, tui.ChipStateHot, look.Depth)
		b.SetString(x, last, label, style.WithModifier(tui.ModifierBold))
		hit := tui.NewRect(x, last, uint16(clistyle.DisplayWidth(label)), 1)
		if card.live {
			a.glance.hits = append(a.glance.hits, glanceHit{hit, glanceAnswer})
		} else if !a.modalOpen() {
			a.providerAnswer.actionHit = &hit
		}
		x += hit.Width + 1
	}
	if card.cancels && focused {
		button(" Esc Cancel ", tui.ChipKindSecondary, tui.ChipStateIdle, glanceCancel)
	}
	if x++; x < outer.Right() {
		tui.PaintLeft(b, tui.NewRect(x, last, outer.Right()-x, 1), tui.StyledLine(fitCaption(hintText(card.foot), int(outer.Right()-x)), muted.Patch(wash)))
	}
	left := area
	left.Height -= height
	if left.Height > 0 {
		left.Height--
	}
	return left
}
