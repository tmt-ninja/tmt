package ops

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// A member's terminals through the lane (member_terminals/mod.rs offer,
// complete and finished): what the person asked for first, then one list
// of every bound member, then the selected member's list when it is old.

const (
	terminalSelectedForMS    = 2_000
	terminalUnavailableForMS = 60_000
	terminalListWithin       = 3 * time.Second
	terminalActWithin        = 10 * time.Second
	// terminalStreamWithin is past the 3 s that Core gives a silent supervisor,
	// so that Core's answer about it arrives.
	terminalStreamWithin = 6 * time.Second
)

type terminalTaskKind int

const (
	terminalTaskList terminalTaskKind = iota
	terminalTaskOpen
	terminalTaskClose
	terminalTaskRename
)

type terminalTask struct {
	kind       terminalTaskKind
	identities []string // List
	identity   string   // Open, Close, Rename
	terminal   string   // Close, Rename
	name       *string  // Rename
	force      bool
}

func (t terminalTask) progress() string {
	switch t.kind {
	case terminalTaskOpen:
		return "Opening a terminal; it takes your typing…"
	case terminalTaskRename:
		return "Renaming the terminal…"
	case terminalTaskClose:
		return "Closing the terminal…"
	}
	return ""
}

// open asks for a new terminal, which has the keys from now on.
func (m *memberTerminals) open(identity string) {
	m.opening = &identity
	m.queued = append(m.queued, terminalTask{kind: terminalTaskOpen, identity: identity})
}

func (m *memberTerminals) close(identity, terminal string, force bool) {
	m.queued = append(m.queued, terminalTask{kind: terminalTaskClose, identity: identity, terminal: terminal, force: force})
}

// forget drops an ended row; Core is never asked about it.
func (m *memberTerminals) forget(identity, terminal string) {
	if member := m.members[identity]; member != nil {
		rows := member.rows[:0]
		for _, row := range member.rows {
			if !row.ended || row.id != terminal {
				rows = append(rows, row)
			}
		}
		member.rows = rows
	}
}

// expire asks the member's list again on the next pass.
func (m *memberTerminals) expire(identity string) {
	if member := m.members[identity]; member != nil {
		member.listedMS = nil
	}
}

// offer is the next terminal call for the lane, if one is due.
func (m *memberTerminals) offer(members []string, selected *string, nowMS uint64) (terminalTask, bool) {
	if m.out {
		return terminalTask{}, false
	}
	var task terminalTask
	switch {
	case len(m.queued) > 0:
		task, m.queued = m.queued[0], m.queued[1:]
	case !m.automatic:
		return task, false
	case !m.swept && len(members) > 0:
		m.swept = true
		task = terminalTask{kind: terminalTaskList, identities: append([]string(nil), members...)}
	case selected != nil:
		member := m.members[*selected]
		unavailable := member != nil && member.unavailableMS != nil && nowMS < *member.unavailableMS+terminalUnavailableForMS
		fresh := member != nil && member.listedMS != nil && nowMS < *member.listedMS+terminalSelectedForMS
		if unavailable || fresh {
			return task, false
		}
		task = terminalTask{kind: terminalTaskList, identities: []string{*selected}}
	default:
		return task, false
	}
	m.out = true
	return task, true
}

// boundMembers are the members with a pane on any host, as the board last read them.
func (a *boardApp) boundMembers() []string {
	snapshot := a.snapshot()
	if snapshot == nil {
		return nil
	}
	var members []string
	for target, row := range snapshot.Rows {
		if _, ok := Path(row, "pane", "location", "host").(string); ok && target.Kind == TargetMember && !slices.Contains(members, target.Identity) {
			members = append(members, target.Identity)
		}
	}
	slices.Sort(members)
	return members
}

// terminalsOwner is the selected member, or the member of the selected terminal.
func (a *boardApp) terminalsOwner() *string {
	if target := a.workspace.Selected; target != nil && (target.Kind == TargetMember || target.Kind == TargetTerminal) {
		return &target.Identity
	}
	return nil
}

// noTerminals says why a member without a pane has no extra terminals, and how
// it gets a pane again.
func (a *boardApp) noTerminals(identity string) string {
	name := "This agent"
	if agent, known := a.references.agents[identity]; known {
		name = singleLine(agent.name)
	}
	open := "Open its Actions"
	if key := a.uiKey("Actions", ":"); key != "" {
		open = "Press " + key
	}
	return name + " has no terminal now. " + open + ", choose Resume, then press " + a.uiKey("TerminalNew", "t") + "."
}

// offerTerminals hands the due terminal call to the lane.
func (a *boardApp) offerTerminals() {
	if a.loading {
		return
	}
	members := a.boundMembers()
	var selected *string
	if owner := a.terminalsOwner(); owner != nil {
		for _, member := range members {
			if member == *owner {
				selected = owner
			}
		}
	}
	task, ok := a.terminals.offer(members, selected, a.nowMS)
	if !ok {
		return
	}
	a.submit(task.progress(), func(core *Core) func(a *boardApp) {
		done := completeTerminalTask(core, task)
		return func(a *boardApp) { done(a) }
	})
}

// completeTerminalTask runs one terminal call on the lane.
func completeTerminalTask(core *Core, task terminalTask) func(a *boardApp) {
	switch task.kind {
	case terminalTaskOpen:
		answer, err := core.APIWithin("terminal.open", Obj("identityId", task.identity), terminalActWithin)
		var opened *listedTerminal
		var failed string
		switch {
		case err != nil && err.Code == "TERMINAL_LIMIT":
			failed = "This member already has 8 terminals."
		case err != nil:
			failed = singleLine(err.Message)
		default:
			if opened = listedFrom(answer); opened == nil {
				failed = "Core's answer named no terminal."
			}
		}
		return func(a *boardApp) { a.terminalOpened(task.identity, opened, failed) }
	case terminalTaskRename:
		return renameTerminal(core, task)
	case terminalTaskClose:
		_, err := core.APIWithin("terminal.close", Obj("terminalId", task.terminal, "force", task.force), terminalActWithin)
		if err != nil && err.Code == terminalBusy && !task.force {
			return func(a *boardApp) {
				a.terminals.out = false
				a.askTerminalClose(task.identity, task.terminal)
			}
		}
		failed := ""
		// Already gone: closing it is done.
		if err != nil && err.Code != "TERMINAL_NOT_FOUND" {
			failed = singleLine(err.Message)
		}
		return func(a *boardApp) { a.terminalClosed(task.identity, task.terminal, failed) }
	}
	ids := make([]any, len(task.identities))
	for index, id := range task.identities {
		ids[index] = id
	}
	lists := map[string]terminalList{}
	answer, err := core.APIWithin("terminal.list", Obj("identityIds", ids), terminalListWithin)
	for _, identity := range task.identities {
		switch {
		case err != nil:
			failed := singleLine(err.Message)
			lists[identity] = terminalList{failed: &failed}
		default:
			list := terminalList{unavailable: true}
			entries, _ := Arr(Path(answer, "lists"))
			for _, entry := range entries {
				if Path(entry, "identityId") != identity {
					continue
				}
				list = terminalList{}
				terminals, _ := Arr(Path(entry, "terminals"))
				for _, value := range terminals {
					if listed := listedFrom(value); listed != nil {
						list.terminals = append(list.terminals, *listed)
					}
				}
			}
			lists[identity] = list
		}
	}
	return func(a *boardApp) { a.terminalsListed(task.identities, lists) }
}

// listedFrom is one terminal from Core's answer; its id must have Core's shape.
func listedFrom(value any) *listedTerminal {
	id, _ := Path(value, "terminalId").(string)
	socket, _ := Path(value, "socket").(string)
	hex, shaped := strings.CutPrefix(id, "term_")
	shaped = shaped && len(hex) == 32 && strings.Trim(hex, "0123456789abcdef") == ""
	if !shaped || !strings.HasPrefix(socket, "/") {
		return nil
	}
	busy, _ := Path(value, "busy").(bool)
	created, _ := U64(Path(value, "createdMs"))
	listed := &listedTerminal{id: id, socket: socket, busy: busy, createdMS: created,
		shell: coreName(Path(value, "shell"))}
	if busy {
		listed.program = coreName(Path(value, "program"))
	}
	if raw, ok := Path(value, "name").(string); ok {
		if name, ok := ptyprotocol.DisplayName(raw); ok {
			listed.name = &name
		}
	}
	return listed
}

// coreName is a shell or program name from Core: display text only.
func coreName(value any) *string {
	raw, ok := value.(string)
	if !ok {
		return nil
	}
	var kept []rune
	for _, c := range raw {
		if !unicode.IsControl(c) && len(kept) < 64 {
			kept = append(kept, c)
		}
	}
	name := strings.TrimSpace(string(kept))
	if name == "" {
		return nil
	}
	return &name
}

func (a *boardApp) terminalsListed(identities []string, lists map[string]terminalList) {
	a.terminals.out = false
	for _, identity := range identities {
		a.terminals.listed(identity, lists[identity], a.nowMS)
		defer a.syncTerminalLinks()
	}
}

// terminalOpened selects the new terminal under the member row the person was on.
func (a *boardApp) terminalOpened(identity string, opened *listedTerminal, failed string) {
	a.terminals.out = false
	wanted := a.terminals.opening != nil && *a.terminals.opening == identity
	if opened == nil {
		a.terminals.expire(identity)
		if a.say(failed); wanted {
			a.loseTyping("No terminal opened: " + failed)
		}
		return
	}
	a.terminals.add(identity, *opened)
	if !wanted {
		// The person went on elsewhere: the selection stays there.
		return
	}
	var member *OpsTarget
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetMember && selected.Identity == identity {
		member = selected
	} else {
		for _, row := range a.rows() {
			if row.Target.Kind == TargetMember && row.Target.Identity == identity {
				member = &row.Target
				break
			}
		}
	}
	if member == nil {
		a.loseTyping("The new terminal's member has left the list.")
		return
	}
	target, _ := terminalTarget(*member, opened.id)
	delete(a.workspace.FoldedMembers, *member)
	a.workspace.Selected = &target
	if held := a.terminal.held; held != nil && held.identity == openingTerminal(identity) {
		held.identity = opened.id
		a.terminal.setNotice(opened.id, ptr(noticeWaiting))
	}
	a.terminals.opening, a.terminals.typing, a.focus, a.notice = nil, &opened.id, 1, nil
}

func (a *boardApp) terminalClosed(identity, terminal, failed string) {
	a.terminals.out = false
	if member := a.terminals.members[identity]; member != nil && failed == "" {
		rows := member.rows[:0]
		for _, row := range member.rows {
			if row.id != terminal {
				rows = append(rows, row)
			}
		}
		member.rows = rows
	}
	a.terminals.expire(identity)
	if failed != "" {
		a.say(failed)
	}
}

// selectMemberOf goes back to the member row after its terminal row went away.
func (a *boardApp) selectMemberOf(identity string) {
	if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetTerminal {
		member := *selected
		member.Kind, member.Terminal, member.Identity = TargetMember, "", identity
		a.workspace.Selected = &member
	}
}
