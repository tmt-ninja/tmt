package ops

import (
	"cmp"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// What Core is doing to a member, as `tmt ls` reports it (its operation):
// one State cell on the member's row for every kind of operation, the
// selected row's reason line, and the requests a restart sends.

// operationShownMS is how long a finished operation stays on its row.
const operationShownMS = 30_000

type memberOperation struct {
	id, kind, state, driver, from, model, effort, reason string
	// host is where the member goes, and fromHost where it came from; empty
	// when it stays.
	host, fromHost string
	fresh          bool
	sinceMS        uint64
}

// verb is the operation's word: restart, restarting, restarted.
func (o *memberOperation) verb(ending string) string {
	if ending == "s" {
		return o.kind + ending
	}
	return strings.TrimSuffix(o.kind, "e") + ending
}

func readMemberOperation(row any) *memberOperation {
	text := func(key string) string { value, _ := Str(Path(row, "operation", key)); return value }
	o := &memberOperation{id: text("id"), kind: text("kind"), state: text("state"), driver: text("driver"), from: text("from"),
		model: text("model"), effort: text("effort"), reason: text("reason"), host: text("host"), fromHost: text("fromHost")}
	if o.id == "" || o.kind == "" || o.state == "" {
		return nil
	}
	o.fresh, _ = Path(row, "operation", "fresh").(bool)
	o.sinceMS, _ = U64(Path(row, "operation", "sinceMs"))
	return o
}

// operationOf is the member's operation while its row shows it.
func (a *boardApp) operationOf(identity string) *memberOperation {
	if deletion := a.deletionShown(identity); deletion != nil {
		return deletion
	}
	if refused := a.restartRefusedOf(identity); refused != nil {
		return refused.operation()
	}
	agent, ok := a.references.agents[identity]
	if !ok {
		return nil
	}
	o := readMemberOperation(agent.parameters)
	if o != nil && o.state == "done" {
		if a.nowMS >= o.sinceMS+operationShownMS {
			return nil
		}
		a.clock.changesAt(o.sinceMS + operationShownMS)
	}
	return o
}

// operationState is the State cell: a mark, then the longest words that fit.
func (a *boardApp) operationState(o *memberOperation, width int) (tui.Line, bool) {
	mark, role := "", clistyle.RoleWaiting
	var words []string
	glyph := cardGlyph{a.asciiGlyphs}
	switch o.state {
	case "waiting":
		mark, words = glyph.pick("◷", "~"), []string{o.verb("s") + " when done", o.verb("s") + " later", "later"}
	case "queued":
		mark, words = glyph.pick("◷", "~"), []string{o.kind + " queued", "queued"}
	case "handoff":
		mark, words = glyph.pick("⠋", "*"), []string{"writing handoff", "handoff"}
	case "starting":
		mark, words = glyph.pick("⠋", "*"), []string{o.verb("ing")}
		if o.driver != "" && o.driver != o.from {
			words = append([]string{o.verb("ing") + " as " + o.driver}, words...)
		}
		if o.fromHost != "" {
			words = append([]string{"moving to " + placeWord(o.host)}, words...)
		}
	case "stopping":
		mark, words = glyph.pick("⠋", "*"), []string{"stopping…"}
	case "needs_you":
		mark, words = glyph.pick("◆", "*"), []string{"needs you"}
	case "done":
		mark, words, role = clistyle.MarkDone.Symbol(), []string{o.verb("ed"), "done"}, clistyle.RoleWorking
	case "failed":
		mark, words, role = clistyle.MarkFailed.Symbol(), []string{o.kind + " failed", "failed"}, clistyle.RoleBlocked
	default:
		return tui.Line{}, false
	}
	text := words[len(words)-1]
	for _, candidate := range words {
		if clistyle.DisplayWidth(mark+" "+candidate) <= width {
			text = candidate
			break
		}
	}
	return tui.StyledLine(mark+" "+text, a.role(role)), true
}

// paintOperationNote is the selected row's reason and next key, on the
// list's last line, while its operation needs the user.
func (a *boardApp) paintOperationNote(buffer *tui.Buffer, line tui.Rect) bool {
	selected := a.workspace.Selected
	if selected == nil || selected.Kind != TargetMember || !a.selectionVisible() || line.Width < 24 {
		return false
	}
	o, conflict := a.operationOf(selected.Identity), a.conflictOf(selected.Identity)
	if conflict != nil {
		o = &memberOperation{state: "conflict", reason: conflict.line(int(line.Width) - 3)}
	}
	if o == nil {
		return false
	}
	mark, role, key, next := "", clistyle.RoleWaiting, "", ""
	switch o.state {
	case "conflict":
		mark = cardGlyph{a.asciiGlyphs}.pick("◆", "*")
	case "failed":
		mark, role, next = clistyle.MarkFailed.Symbol(), clistyle.RoleBlocked, "open and try again"
		key = a.shortcut(func(action *Action) bool { return uiIs(action, "Rename") })
		if o.kind == "restart" && o.id == "" {
			next = "read what to do"
		}
		if o.kind == "delete" {
			next, key = "choose what to do", a.shortcut(func(action *Action) bool { return uiIs(action, "RemoveMember") })
		}
	case "needs_you":
		mark, next = cardGlyph{a.asciiGlyphs}.pick("◆", "*"), "go to its pane"
		key = a.shortcut(func(action *Action) bool { return action.Verb == "jump" })
	default:
		return false
	}
	var tail []tui.Span
	width := 0
	if key != "" {
		tail = []tui.Span{tui.StyledSpan("  "+key, a.role(clistyle.RoleAccent)), tui.StyledSpan(" "+next+" ", a.role(clistyle.RoleMuted))}
		width = tail[0].Width() + tail[1].Width()
	}
	room := int(line.Width) - width - 3
	if room < 12 {
		tail, room = nil, int(line.Width)-3
	}
	spans := append([]tui.Span{tui.StyledSpan(" "+mark+" ", a.role(role)),
		tui.StyledSpan(strings.TrimRight(fit(singleLine(o.reason), room), " "), a.role(clistyle.RoleText))}, tail...)
	buffer.Clear(line)
	tui.PaintLeft(buffer, line, tui.LineFromSpans(spans...))
	return true
}

// shortcut is the key an action has here, if any.
func (a *boardApp) shortcut(is func(*Action) bool) string {
	found := ""
	for key, action := range a.bindings() {
		if is(action) && (found == "" || len(key) < len(found) || len(key) == len(found) && key < found) {
			found = key
		}
	}
	return found
}

// restartRequest is one `tmt restart`; Core records and carries it out.
type restartRequest struct {
	identity, driver, model, effort string
	fresh, whenIdle, cancel         bool
	// accepted: the person read which start options are not known, and said yes.
	accepted bool
	// host moves the member there, and takes nothing else with it.
	host string
	// agreed is what the person saw in the terminal and said yes to end.
	agreed *terminalCheck
}

func (r restartRequest) args() []string {
	args := []string{"restart"}
	if r.cancel {
		return append(args, "--cancel")
	}
	if r.accepted {
		args = append(args, "--accept-missing-options")
	}
	if r.host != "" {
		return append(args, "--host="+r.host)
	}
	for _, option := range [][2]string{{"--driver=", r.driver}, {"--model=", r.model}, {"--effort=", r.effort}} {
		if option[1] != "" {
			args = append(args, option[0]+option[1])
		}
	}
	if r.fresh {
		args = append(args, "--new")
	}
	if r.whenIdle {
		args = append(args, "--when-idle")
	}
	return args
}

// send answers the id of the recorded operation.
func (r restartRequest) send(core *Core) (string, *SquadError) {
	if r.agreed != nil {
		if _, err := core.APIWithin("terminal.reset", r.agreed.input(r.identity), terminalResetWithin); err != nil {
			return "", err
		}
		// The yes does not count for an agent that somebody started since.
		if ended, err := stillEnded(core, r.identity); err != nil || !ended {
			return "", cmp.Or(err, newError("SQUAD_EDIT_CONFLICT", "Something else was started in the terminal meanwhile; it was left alone."))
		}
	}
	answer, err := core.JSONWithOperands(r.args(), []string{r.identity})
	if err == nil && Path(answer, "identity", "id") != r.identity {
		err = newError("SQUAD_CORE_INVALID", "Core's restart answer named another member.")
	}
	id, _ := Str(Path(answer, "operation", "id"))
	return id, err
}

// attempt is send that also reads what holds the terminal, when only a
// person's yes frees it.
func (r restartRequest) attempt(core *Core) (id string, held *terminalCheck, err *SquadError) {
	if id, err = r.send(core); !holdsTerminal(err) {
		return id, nil, err
	}
	if held, unread := checkTerminal(core, r.identity); unread != nil {
		return "", nil, unread
	} else if !held.ended {
		return "", held, nil
	}
	return "", nil, err
}

// again repeats a recorded restart.
func (o *memberOperation) again(identity string, whenIdle bool) restartRequest {
	if o.fromHost != "" {
		return restartRequest{identity: identity, host: o.host}
	}
	return restartRequest{identity: identity, driver: o.driver, model: o.model, effort: o.effort, fresh: o.fresh, whenIdle: whenIdle}
}

// operationChoices are the Actions a member's operation offers.
func (a *boardApp) operationChoices(identity string) []boardMenuEntry {
	o := a.operationOf(identity)
	if o == nil || o.kind != "restart" {
		return nil
	}
	entry := func(label string, request restartRequest) boardMenuEntry {
		return boardMenuEntry{label: label, rowAction: &rowAction{target: *a.workspace.Selected, operation: o.id, restart: &request}}
	}
	switch o.state {
	case "waiting":
		if o.fromHost != "" {
			return []boardMenuEntry{entry("Cancel restart", restartRequest{identity: identity, cancel: true})}
		}
		return []boardMenuEntry{entry("Restart now", o.again(identity, false)), entry("Cancel restart", restartRequest{identity: identity, cancel: true})}
	case "failed":
		return []boardMenuEntry{entry("Retry restart", o.again(identity, true))}
	}
	return nil
}

// startChoices are the Actions that start or restart the member's agent, and
// the way out of its terminal. Edit has the restart of an agent that runs.
func (a *boardApp) startChoices(target OpsTarget) []boardMenuEntry {
	agent, ok := a.references.agents[target.Identity]
	if !ok || a.references.err != nil || readMemberConflict(agent.parameters) != nil {
		return nil
	}
	var choices []boardMenuEntry
	add := func(label string, item rowAction) {
		item.target = target
		choices = append(choices, boardMenuEntry{label: label, rowAction: &item})
	}
	o := a.operationOf(target.Identity)
	if o == nil || o.state == "done" || o.state == "failed" {
		choices = append(choices, a.chatOnlyChoices(target)...)
	}
	free := o == nil || o.state == "done" || o.state == "failed"
	if tool := agent.lastTool(); free && tool != "" && tool != plainTool {
		if a.agentGone(target, agent.parameters) {
			add("Resume", rowAction{restart: &restartRequest{identity: target.Identity, driver: tool}})
			add("New conversation", rowAction{restart: &restartRequest{identity: target.Identity, driver: tool, fresh: true}})
		} else {
			add("Restart…", rowAction{edit: true})
		}
	}
	if Path(agent.parameters, "location", "host") == builtInHost && !a.chatOnly(target.Identity) {
		add("Reset terminal…", rowAction{reset: true})
	}
	return choices
}

// agentGone: the member's agent ended, and its terminal is closed or shows a
// shell or its last screen.
func (a *boardApp) agentGone(target OpsTarget, observed any) bool {
	if Path(observed, "presence") == "offline" {
		return true
	}
	row := a.snapshot().Roster.memberTargetRow(target)
	return row != nil && row.Activity != nil && !a.activityStale() &&
		(row.Activity.Activity.Phase == PhaseEnded || row.Activity.Activity.Phase == PhaseShell)
}

func (a *boardApp) runOperationChoice(item *rowAction) {
	request := *item.restart
	if o := a.operationOf(request.identity); item.operation != "" && (o == nil || o.id != item.operation) {
		a.say("Nothing changed: the restart has moved on since this menu opened. Open Actions again.")
		return
	}
	name := a.memberName(request.identity)
	delete(a.refusedRestarts, request.identity)
	a.submit("", func(core *Core) func(a *boardApp) {
		_, held, err := request.attempt(core)
		return func(a *boardApp) {
			switch {
			case held != nil && !a.isFramed() && !a.modalOpen():
				// The question stands over the terminal that it is about.
				a.openMemberFrame(request.identity)
				a.askRestart(request, held)
			case held != nil:
				a.say(a.heldText(request.identity, held) + " Nothing was ended.")
			case err != nil && request.cancel:
				a.say(err.advised())
			case err != nil:
				a.restartsRefused([]refusedRestart{{request: request, name: name, err: err}}, err.Message)
			}
			a.refreshWanted = true
		}
	})
}
