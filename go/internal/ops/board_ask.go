package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A member without a terminal asks here and nowhere else: its open form is
// the card's menu, in the place of the menu that a terminal would show. The
// answer goes to Core as forms.answer.
//
// Nothing is chosen when a form appears, and no letter or digit chooses: they
// may be meant for the message field. What an approval does stands there whole
// before it can be chosen.

// askView is how far the person has read the form that the card shows.
type askView struct {
	top  int
	area tui.Rect
	page int // rows of one page; 0 when all of it fits
	end  int // the last top
	// open is the form whose choices the last frame showed.
	open string
	// The wrapped text, kept while the form and the width stay.
	form  string
	width int
	rows  []formRow
}

// chatOnly: the member's agent has no terminal.
func (a *boardApp) chatOnly(identity string) bool {
	agent, ok := a.references.agents[identity]
	return ok && Path(agent.parameters, "headless") == true
}

// decides: the form takes yes or no, and not one of its own options.
func (f *providerForm) decides() bool { return f.kind != "question" }

// word is the form in the member's row.
func (f *providerForm) word() string {
	switch f.kind {
	case "permission":
		return "permission"
	case "planApproval":
		return "plan"
	}
	return "question"
}

// askMenu is the oldest open form of a member without a terminal, nil when it
// has none or when the form needs the answer dialog.
func (a *boardApp) askMenu(identity string) *glanceMenu {
	snapshot := a.snapshot()
	if snapshot == nil || !a.chatOnly(identity) {
		return nil
	}
	forms := a.openForms(snapshot, identity)
	if len(forms) == 0 {
		return a.stateMenu(identity)
	}
	form := &forms[0]
	menu := &glanceMenu{id: form.formID, state: form.formID, ask: form, waiting: len(forms)}
	add := func(options ...glanceOption) { menu.options = append(menu.options, options...) }
	refuse := glanceOption{label: "Refuse"}
	why := glanceOption{label: "Refuse and say why", text: true}
	switch form.kind {
	case "question":
		if len(form.questions) != 1 || form.questions[0].choice != "single" {
			return nil
		}
		question := form.questions[0]
		for _, option := range question.options {
			row := glanceOption{label: option.label}
			if option.description != nil {
				row.description = *option.description
			}
			add(row)
		}
		if question.freeText {
			add(glanceOption{label: "Your own answer", text: true})
		}
	case "permission":
		if !form.truncated {
			add(glanceOption{label: "Allow once"})
		}
		add(refuse, why)
	case "planApproval":
		if !form.truncated {
			add(glanceOption{label: "Go on with this plan"})
		}
		add(refuse, why)
	default:
		add(refuse)
	}
	if len(menu.options) == 0 {
		return nil
	}
	return menu
}

// answerOf is what forms.answer takes for the chosen option.
func (m *glanceMenu) answerOf(choice int, text string) *Object {
	option := m.options[choice]
	switch {
	case !m.ask.decides() && option.text:
		return Obj("choices", []any{[]any{}}, "other", []any{text})
	case !m.ask.decides():
		return Obj("choices", []any{[]any{Num(uint64(choice))}}, "other", []any{nil})
	case option.text:
		return Obj("decision", "deny", "reason", text)
	case option.label == "Refuse":
		return Obj("decision", "deny")
	}
	return Obj("decision", "allow")
}

// askRefusal is why this form takes no answer here now, or empty.
func (a *boardApp) askRefusal(form *providerForm) string {
	if held, ok := a.providerAnswer.outcomes[form.formID]; ok && held.outcome.blocksSend() {
		if held.outcome.kind == formSending {
			return "Sending…"
		}
		if held.outcome.kind == formUncertain {
			return "Sent, but the agent did not confirm it. It is not sent twice."
		}
		return held.outcome.message()
	}
	if !form.answerable && !form.truncated {
		return "Only a person answers this, on a board that no agent started."
	}
	return ""
}

func (a *boardApp) answerAsk(member string, menu *glanceMenu) {
	g := &a.glance
	if g.sending != "" || a.askRefusal(menu.ask) != "" || g.ask.open != menu.id {
		return
	}
	if g.choice < 0 || g.choice >= len(menu.options) {
		a.say("Choose with ↑↓ first.")
		return
	}
	option, text := menu.options[g.choice], ""
	if menu.ask.kind == stateForm {
		a.actOnState(member, option.label)
		return
	}
	if option.text {
		if !g.editing {
			g.editing = true
			return
		}
		if text = strings.TrimSpace(g.text.String()); text == "" {
			return
		}
	}
	answer, formID := menu.answerOf(g.choice, text), menu.id
	done := "✓ " + map[bool]string{true: "Refused", false: "Allowed this once"}[Path(answer, "decision") == "deny"]
	switch {
	case menu.ask.kind == "question" && text != "":
		done = "✓ Answered · " + singleLine(text)
	case menu.ask.kind == "question":
		done = "✓ Answered · " + singleLine(option.label)
	case menu.ask.kind == "planApproval" && Path(answer, "decision") == "allow":
		done = "✓ The agent goes on with its plan"
	}
	g.sending = member
	a.submit("", func(core *Core) func(*boardApp) {
		outcome := sendFormAnswer(core, formID, answer)
		return func(a *boardApp) { a.askAnswered(member, formID, done, outcome) }
	})
}

func (a *boardApp) askAnswered(member, formID, done string, outcome formOutcome) {
	g := &a.glance
	g.sending, g.next = "", time.Time{}
	a.providerAnswer.completed(formID, member, outcome)
	switch outcome.kind {
	case formDelivered:
		if g.member == member && g.menu == formID {
			g.menu, g.editing, g.text = "", false, tui.NewEditor("")
		}
		if g.done == nil {
			g.done = map[string]bool{}
		}
		g.done[formID] = true
		a.notice = &boardNotice{text: done}
	case formUncertain:
		g.unsure = g.member == member && g.menu == formID
		a.notice = &boardNotice{text: "Answer sent, but the agent did not confirm it. It is not sent twice.", failed: true}
	default:
		a.notice = &boardNotice{text: outcome.text, failed: true}
	}
}

// askGone tells the person that the form in front of them closed without them:
// its turn ended, or somebody answered it elsewhere.
func (a *boardApp) askGone(forms []providerForm) {
	g := &a.glance
	if g.menu == "" || strings.HasPrefix(g.menu, stateFormID) || !a.chatOnly(g.member) || g.done[g.menu] || g.sending == g.member ||
		slices.ContainsFunc(forms, func(form providerForm) bool { return form.formID == g.menu }) {
		return
	}
	member, typing := g.member, g.editing || !g.text.IsEmpty()
	shown, _ := a.glanceMember()
	a.glanceClosed(member)
	if !typing && shown == member {
		a.say("The question closed: its turn ended, or it was answered elsewhere. Nothing was sent.")
	}
}

// visibleText shows what would hide in a command: control and format
// characters stand there by their number.
func visibleText(text string) string {
	if !strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) }) {
		return text
	}
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)):
			b.WriteString(fmt.Sprintf("‹U+%04X›", r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func changedFiles(files []providerFile) string {
	if len(files) == 1 {
		return files[0].title()
	}
	return itoa(len(files)) + " files"
}

func (f providerFile) title() string {
	verb := map[string]string{"add": "New file ", "update": "Change ", "delete": "Delete "}[f.change]
	if verb == "" {
		verb = f.change + " "
	}
	if f.to != "" {
		return "Move " + f.path + " to " + f.to
	}
	return verb + f.path
}

// askQuestion is the line above the choices.
func (f *providerForm) askQuestion() string {
	switch {
	case f.kind == stateForm:
		return ""
	case f.kind == "question":
		return f.questions[0].text
	case f.kind == "planApproval":
		return "Go on with this plan?"
	case f.kind == "form":
		return "This form needs values, and the board cannot send them yet. You can refuse it."
	case f.truncated:
		return "This is too large to show whole, so it can only be refused."
	case f.tool != nil && f.tool.command != nil:
		return "Run this command?"
	case f.tool != nil && len(f.tool.files) > 0:
		return "Write " + map[bool]string{true: "this change", false: "these " + itoa(len(f.tool.files)) + " changes"}[len(f.tool.files) == 1] + "?"
	case f.tool != nil:
		return "Allow " + f.tool.name + "?"
	}
	return "Allow this?"
}

// askRows is what the form does, whole and wrapped to width.
func (a *boardApp) askRows(form *providerForm, width int) []formRow {
	v := &a.glance.ask
	if v.form == form.formID && v.width == width {
		return v.rows
	}
	look := a.look
	var rows []formRow
	add := func(text string, role clistyle.Role, bold bool) {
		style := look.role(role)
		if bold {
			style = style.WithModifier(tui.ModifierBold)
		}
		for _, part := range noteWrap(visibleText(text), width) {
			rows = append(rows, formRow{line: tui.StyledLine(part, style), option: -1})
		}
	}
	if form.message != nil {
		add(*form.message, clistyle.RoleText, false)
	}
	for _, field := range form.fields {
		add("· "+field.title, clistyle.RoleMuted, false)
	}
	if form.plan != nil {
		add(*form.plan, clistyle.RoleText, false)
	}
	if tool := form.tool; tool != nil {
		switch {
		case tool.command != nil:
			add("$ "+*tool.command, clistyle.RoleAccent, false)
		case len(tool.files) == 0:
			add(tool.summary, clistyle.RoleText, false)
		}
		if tool.folder != nil {
			add("in "+*tool.folder, clistyle.RoleMuted, false)
		}
		if tool.reason != nil {
			add("The agent's reason: "+*tool.reason, clistyle.RoleMuted, false)
		}
		for _, file := range tool.files {
			if len(rows) > 0 {
				rows = append(rows, formRow{option: -1})
			}
			add(file.title(), clistyle.RoleText, true)
			for _, line := range strings.Split(strings.TrimSuffix(file.diff, "\n"), "\n") {
				role := clistyle.RoleMuted
				switch {
				case strings.HasPrefix(line, "+"):
					role = clistyle.RoleWorking
				case strings.HasPrefix(line, "-"):
					role = clistyle.RoleBlocked
				}
				add(line, role, false)
			}
		}
	}
	v.form, v.width, v.rows, v.top = form.formID, width, rows, 0
	return rows
}

// askCard is the open form of a member without a terminal.
func (a *boardApp) askCard(identity string, menu *glanceMenu) *formCard {
	g := &a.glance
	g.follow(identity, menu, nowMS())
	form := menu.ask
	card := &formCard{kind: map[string]string{"question": "QUESTION", "permission": "PERMISSION", "planApproval": "PLAN"}[form.kind],
		question: form.askQuestion(), options: menu.options, choice: g.choice, live: true, ask: form}
	switch {
	case form.kind == stateForm:
		card.kind = strings.ToUpper(a.stateOf(identity).word())
		if now := nowMS(); form.openedMS > 0 && now > form.openedMS {
			card.tabs = "for " + workingElapsed((now-form.openedMS)/1000)
		}
	case card.kind == "":
		card.kind = "FORM"
	}
	if menu.waiting > 1 {
		card.tabs = "1 of " + itoa(menu.waiting) + " waiting"
	}
	if form.kind == "question" && form.questions[0].header != nil {
		card.tabs = strings.TrimSpace(*form.questions[0].header + "   " + card.tabs)
	}
	if refusal := a.askRefusal(form); refusal != "" {
		card.note, card.live, card.options, card.foot = refusal, false, nil, []keyHint{{"t", "go on in a terminal"}}
		return card
	}
	card.unkeyed = a.focused() != PaneReplies || a.input != nil
	if g.choice >= 0 {
		card.button = "Answer"
		if form.decides() {
			card.button = menu.options[g.choice].label
		}
		if menu.options[g.choice].text && form.decides() {
			card.button = "Refuse"
		}
	}
	switch {
	case a.input != nil:
		card.foot = []keyHint{{"↑↓", "answer it"}}
		if !a.input.text.IsEmpty() {
			card.foot = []keyHint{{"Esc", "leave the message, it is kept"}}
		}
	case card.unkeyed:
		card.foot = []keyHint{{"⏎", "go to the question"}}
	case g.editing:
		card.foot = []keyHint{{"↑↓", "choose"}, {"Esc", "stop typing"}}
	default:
		card.foot = []keyHint{{"↑↓", "choose"}, {"←", "list"}, {"t", "go on in a terminal"}}
	}
	return card
}

// askPageRows is how much of a text one page should show at least.
const askPageRows = 6

// askFits: all that the form does shows above its choices.
func (a *boardApp) askFits(card *formCard, area tui.Rect) bool {
	inner := int(area.Width) - 4
	head, options, foot, _ := a.formRows(card, inner)
	return len(a.askRows(card.ask, inner))+len(head)+len(options)+len(foot)+2 <= formLimit(area.Height)
}

// fitAsk puts what the form does above its choices. What does not fit is read
// page by page, and the choices come with its last page.
func (a *boardApp) fitAsk(card *formCard, area tui.Rect) {
	v := &a.glance.ask
	was := v.open
	// Who types an answer has read the text: a field that grows takes its rows
	// from the text and never brings the reading back.
	typing := a.glance.editing && was == card.ask.formID && v.top >= v.end
	v.page, v.open = 0, ""
	inner := int(area.Width) - 4
	if inner < 20 {
		card.lines, card.options, card.live, card.button = nil, nil, false, ""
		card.note = "Make the window wider."
		return
	}
	rows := a.askRows(card.ask, inner)
	limit := formLimit(area.Height)
	a.fitField(card, inner, limit, len(rows))
	head, options, foot, _ := a.formRows(card, inner)
	room := limit - 1 - len(head) - len(options) - len(foot) - 1
	// Without blank rows and text, the choices need only this much.
	bare := len(dropBlankRows(slices.Clone(head))) + len(dropBlankRows(slices.Clone(options))) + len(foot) + 1
	switch {
	case len(rows) <= room:
		card.lines, v.top, v.end = rows, 0, 0
	case !card.live:
		card.lines = rows[:min(len(rows), max(0, room))]
	case room < 4 && bare > limit || limit < 4:
		card.options, card.live, card.button = nil, false, ""
		card.note, card.foot = "Make the window larger to answer this.", []keyHint{{"t", "go on in a terminal"}}
		return
	default:
		// The last page has the choices, and as much of the text as fits.
		page := 0
		if room >= 4 {
			page = room - 1 // One row says where the reader is.
		}
		muted := a.look.role(clistyle.RoleMuted)
		v.end = len(rows) - page
		if typing {
			v.top = v.end
		}
		v.top = min(max(v.top, 0), v.end)
		if v.top < v.end {
			// A small card has only the text, its place and the keys.
			full := limit - 3
			if full < askPageRows {
				full, card.compact = int(area.Height)-2, true
			}
			page = min(len(rows)-v.top, full)
			left := len(rows) - v.top - page
			said := itoa(left) + " more " + plural(left, "line", "lines") + " · PgDn read on"
			if left == 0 {
				said = "PgDn shows the choices"
			}
			// The last page is a full one too.
			card.lines = slices.Clone(rows[max(0, min(v.top, len(rows)-full)) : v.top+page])
			if card.compact {
				card.tabs = said
			} else {
				card.lines = append(card.lines, formRow{line: tui.StyledLine(said, muted), option: -1})
			}
			card.question, card.options, card.button = "", nil, ""
			card.foot = slices.DeleteFunc(card.foot, func(hint keyHint) bool { return hint.key == "↑↓" })
			if !card.unkeyed {
				card.foot = append([]keyHint{{"PgDn", "read on"}}, card.foot...)
			}
			v.page = page
			a.glance.choice, a.glance.editing = -1, false
			return
		}
		v.page = max(1, page)
		card.lines = append([]formRow{{line: tui.StyledLine("… "+itoa(v.top)+" "+plural(v.top, "line", "lines")+" above · PgUp", muted), option: -1}}, rows[v.top:]...)
	}
	if card.live {
		if v.open = card.ask.formID; was != v.open {
			a.glance.armedMS = max(a.glance.armedMS, nowMS()+glanceArmMS)
		}
	}
}

// fitField gives the typed answer the rows that the card can spare. In the
// least it has one, like the choice before the typing, and scrolls in it.
func (a *boardApp) fitField(card *formCard, inner, limit, text int) {
	card.field = 0
	if !a.glance.editing {
		return
	}
	_, whole, _, _ := a.formRows(card, inner)
	card.field = 1
	head, options, foot, _ := a.formRows(card, inner)
	typed := len(whole) - len(options) + 1
	spare := limit - 2 - len(head) - len(options) - len(foot) - min(text, 4)
	if spare < 0 {
		// A small card: without blank rows, and one row says what stands above.
		spare = limit - 1 - len(dropBlankRows(head)) - len(dropBlankRows(options)) - len(foot)
	}
	card.field = min(typed, 1+max(spare, 0))
}

// askScroll reads on in a form that does not fit.
func (a *boardApp) askScroll(delta int) bool {
	_, menu := a.glanceMember()
	v := &a.glance.ask
	if menu == nil || menu.ask == nil || v.page == 0 {
		return false
	}
	v.top = min(max(v.top+delta, 0), v.end)
	return true
}
