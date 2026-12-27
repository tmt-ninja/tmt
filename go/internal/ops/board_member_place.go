package ops

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Edit's Runs in: a member's agent in a terminal, or without one. The move is
// a restart of its own (contracts/headless-agents-v1.md).

const (
	placeHeadless = "headless"
	placeTerminal = "pty"
)

// placeCheckWithin bounds the question to Core, which starts the provider for
// its answer.
const placeCheckWithin = 20 * time.Second

// placeEdit is the place in an Edit.
type placeEdit struct {
	goal string // where Save moves the member; empty when it stays
	// checked: Core said whether this member can run without a terminal.
	checking, checked bool
	refused           []string
	reviewer          string // who reviews its approvals there
	// asks: the member waited for an answer when Edit opened.
	asks bool
}

// placeWord names a place as the person knows it.
func placeWord(host string) string {
	if host == placeHeadless {
		return "chat only"
	}
	return "a terminal"
}

func (e *memberEdit) place() string {
	if Path(e.target.observation, "headless") == true {
		return placeHeadless
	}
	return placeTerminal
}

// offersPlace: only while the experiment is on, or for a member that is there.
func (e *memberEdit) offersPlace(loaded *launchLoaded) bool {
	return loaded != nil && e.target.squad == nil && e.initial[slotTool] != "" && e.initial[slotTool] != plainTool &&
		(e.place() == placeHeadless || loaded.config.headless)
}

func (e *memberEdit) canMove() bool {
	return e.place() == placeHeadless || e.checked && e.refused == nil
}

func (e *memberEdit) cyclePlace() {
	switch {
	case e.goal != "":
		e.goal = ""
	case !e.canMove():
	case e.place() == placeHeadless:
		e.goal = placeTerminal
	default:
		e.goal = placeHeadless
	}
}

func (e *memberEdit) placeText() string {
	switch {
	case e.goal != "":
		return placeWord(e.goal)
	case e.place() == placeHeadless:
		return "chat only, no terminal"
	case e.checking:
		return "a terminal · checking if chat only is possible…"
	case e.refused != nil:
		return "a terminal · chat only is not possible now"
	}
	return "a terminal"
}

// placeRefusal says why the member cannot move, while its row has the focus.
func (e *memberEdit) placeRefusal(fields []editRow) []string {
	focus := e.dialog.Focus
	if e.refused == nil || focus.Kind != tui.FocusField || focus.Index >= len(fields) || fields[focus.Index].kind != "place" {
		return nil
	}
	return e.refused
}

// move is the restart that takes the member to its new place, nil when it
// stays.
func (e *memberEdit) move(draft *memberDraft) (*restartRequest, string) {
	if e.goal == "" {
		return nil, ""
	}
	for _, slot := range []memberSlot{slotTool, slotModel, slotEffort} {
		if text := draft.text(slot); e.fresh || text != e.initial[slot] && text != "" {
			return nil, "The move keeps the tool, model, effort and conversation. Move it first, then change them."
		}
	}
	if conflict := readMemberConflict(e.target.observation); conflict != nil {
		return nil, conflict.refusal()
	}
	return &restartRequest{identity: e.target.id, host: e.goal}, ""
}

// reviewerWord names in few words who reviews the approvals of a member.
func reviewerWord(reviewer string) string {
	if reviewer == "user" {
		return "you approve"
	}
	return "Codex reviews"
}

// approvalsThere says who approves in the chat. With an automatic review the
// provider alone decides what it still asks, so nothing is promised.
func approvalsThere(reviewer string) string {
	switch reviewer {
	case "":
		return "Its questions come here, into the chat, and so does each approval that it asks you for."
	case "user":
		return "You approve: its questions and approvals come here, into the chat. An approval counts once."
	}
	return "Codex reviews its approvals itself, and may still ask you. What it asks comes here, into the chat."
}

// nextMove says what the move does and what will be missing.
func (e *memberEdit) nextMove(steps []string, goal string) []string {
	row, tool := e.target.observation, e.initial[slotTool]
	switch {
	case e.asks:
		steps = append(steps, "waits: it asks you something now, and moves after your answer and the end of its turn")
	case Path(row, "runningDriver") != nil && inTurn(row):
		steps = append(steps, "waits until this turn ends")
	}
	host, _ := Str(Path(row, "location", "host"))
	pane := "To have it in a pane instead: stop it, then run tmt resume --move -- " + e.target.name + " in that pane."
	if goal == placeTerminal {
		steps = append(steps, tool+" ends here and starts in TMT's own terminal, with this conversation")
		return append(numbered(steps), pane, "Name, squad, notes and open requests stay.")
	}
	steps = append(steps, tool+" ends in its terminal and goes on in this chat, with this conversation")
	lines := append(numbered(steps),
		"You will miss: its live screen, and its own commands such as /model, /fast and /mcp.",
		approvalsThere(e.reviewer),
		"If the start fails, it starts again where it was. A workspace restore keeps it chat only.")
	back := "The way back is this field: it then starts in TMT's own terminal"
	if host != "" && host != builtInHost {
		return append(lines, back+", not in "+hostLabel(host)+".", pane)
	}
	return append(lines, back+".")
}

// checkPlace asks Core once per opened Edit whether the member can move.
func (a *boardApp) checkPlace(owner *newMemberForm) {
	e := owner.edit
	if e == nil || !e.offersPlace(owner.loaded) || e.place() == placeHeadless || e.checking {
		return
	}
	e.checking = true
	id := e.target.id
	a.submit("", func(core *Core) func(*boardApp) {
		value, err := core.APIWithin("member.headlessCheck", Obj("identityId", id), placeCheckWithin)
		return func(a *boardApp) {
			e.checking, e.checked, e.refused = false, true, nil
			switch {
			case err != nil:
				e.refused = []string{"Chat only could not be checked: " + singleLine(err.Message)}
			case Path(value, "possible") == true:
				e.reviewer, _ = Str(Path(value, "approvalsReviewer"))
			default:
				reason, _ := Str(Path(value, "refusal", "reason"))
				next, _ := Str(Path(value, "refusal", "nextStep"))
				e.refused = []string{"Chat only is not possible: " + singleLine(reason)}
				if code, _ := Str(Path(value, "refusal", "code")); next != "" && code != "HEADLESS_UNSUPPORTED" {
					e.refused = append(e.refused, singleLine(next))
				}
			}
			if e.refused != nil && e.goal == placeHeadless {
				e.goal = ""
			}
		}
	})
}

// leaveChatOnly offers the way out of every state: the same conversation in a
// terminal, also in the middle of a turn or a question.
func (a *boardApp) leaveChatOnly(id string) {
	name, asks := a.memberName(id), a.asksNow(id)
	busy := asks || inTurn(a.references.agents[id].parameters)
	lines := []string{"It starts in TMT's own terminal and goes on with this conversation."}
	if busy {
		lines = append(lines, "This turn is stopped first. What it has done so far stays.")
	}
	if asks {
		lines = append(lines, "Its question closes without an answer; it can ask again there.")
	}
	a.confirmWith("Go on with "+name+" in a terminal?", lines, "Go on in a terminal", false, func(a *boardApp) {
		a.sendRestart(name, restartRequest{identity: id, host: placeTerminal}, busy)
	})
}

// sendRestart asks for one restart; stops ends the running turn for it. Core
// takes the restart first, which waits for the end of the turn: what it refuses
// has then stopped nothing.
func (a *boardApp) sendRestart(name string, request restartRequest, stops bool) {
	a.submit("", func(core *Core) func(*boardApp) {
		_, held, err := request.attempt(core)
		if err == nil && held == nil && stops {
			// A turn that ended meanwhile is no error. Without the runner's word
			// the end may not come, so the person gets Core's command for a
			// terminal instead, and the restart does not stay behind.
			if _, err = core.APIWithin("member.interrupt", Obj("identityId", request.identity), interruptWithin); err != nil {
				if err.Fix != "" {
					err.Suggestion = "Run there: " + err.Fix
				}
				if _, left := (restartRequest{identity: request.identity, cancel: true}).send(core); left != nil {
					err.Suggestion += " · Its restart may still wait for the end of the turn: " + singleLine(left.Message)
				}
			}
		}
		return func(a *boardApp) {
			a.refreshWanted = true
			switch {
			case held != nil && !a.isFramed() && !a.modalOpen():
				// The question stands over the terminal that it is about.
				a.openMemberFrame(request.identity)
				a.askRestart(request, held)
			case held != nil:
				a.say(a.heldText(request.identity, held) + " Nothing was ended.")
			case err == nil:
			case err.Code == "START_OPTIONS_MISSING" && !request.accepted && !a.modalOpen() && !a.isFramed() && a.newMember == nil:
				a.askMissingOptions(name, request, stops, err)
			default:
				a.restartsRefused([]refusedRestart{{request: request, name: name, err: err}}, err.Message)
			}
		}
	})
}

// askMissingOptions shows which options the start would miss. Only a person's
// yes goes on without them; Core refuses it from anybody else.
func (a *boardApp) askMissingOptions(name string, request restartRequest, stops bool, err *SquadError) {
	lines := []string{singleLine(err.Message), "An option can limit what it may do or give it a tool. Cancel leaves everything as it is.",
		"Your yes also counts for later starts that miss the same."}
	if stops {
		lines = append(lines, "If you go on, this turn is stopped.")
	}
	if err.Suggestion != "" {
		lines = append(lines, singleLine(err.Suggestion))
	}
	a.confirmWith("Start "+name+" without these options?", lines, "Start without them", false, func(a *boardApp) {
		request.accepted = true
		a.sendRestart(name, request, stops)
	})
	a.confirm.typed = true // it comes by itself, so no letter may agree
}

const interruptWithin = 8 * time.Second

// stopTurn ends the running turn of a member without a terminal.
func (a *boardApp) stopTurn(id string) {
	name := a.memberName(id)
	a.submit("", func(core *Core) func(*boardApp) {
		_, err := core.APIWithin("member.interrupt", Obj("identityId", id), interruptWithin)
		return func(a *boardApp) {
			a.refreshWanted = true
			if err != nil {
				a.notice = &boardNotice{text: "✕ Not stopped: " + singleLine(err.Message), failed: true}
				return
			}
			if a.glance.stopped == nil {
				a.glance.stopped = map[string]uint64{}
			}
			a.glance.stopped[id] = nowMS()
			a.notice = &boardNotice{text: "✓ " + name + " stopped. Its conversation stays; write to it to go on."}
		}
	})
}

// chatOnlyChoices are the Actions of a member without a terminal.
func (a *boardApp) chatOnlyChoices(target OpsTarget) []boardMenuEntry {
	if !a.chatOnly(target.Identity) || a.agentGone(target, a.references.agents[target.Identity].parameters) {
		return nil
	}
	var choices []boardMenuEntry
	if inTurn(a.references.agents[target.Identity].parameters) || a.asksNow(target.Identity) {
		choices = append(choices, boardMenuEntry{label: "Stop this turn", rowAction: &rowAction{target: target, stopTurn: true}})
	}
	return append(choices, boardMenuEntry{label: "Go on in a terminal…", rowAction: &rowAction{target: target, leave: true}})
}
