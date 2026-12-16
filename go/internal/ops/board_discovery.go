package ops

import (
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The observation, including Core's expectation, stays frozen from scan to add.
type discoveredPane struct {
	host, socket, pane, expect, title, known string
}

func tmuxPaneKey(p string) bool {
	return len(p) > 1 && p[0] == '%' && strings.Trim(p[1:], "0123456789") == ""
}

type discoveryState struct {
	menu    *boardMenu
	draft   *boardNamePrompt
	binding bool
	recent  []string
}

func (a *boardApp) discoverAgents() {
	d := &a.discovery
	switch {
	case d.binding:
		a.say("Binding in progress.")
	case d.draft != nil:
		a.namePrompt, d.draft = d.draft, nil
	case d.menu != nil:
		a.menu, d.menu = d.menu, nil
	default:
		a.menu = &boardMenu{title: "Add agent", entries: []boardMenuEntry{
			{label: "Scan for running agents", discover: (*boardApp).scanAgents},
			{label: "Close"},
		}}
		for _, outcome := range d.recent {
			a.menu.entries = append(a.menu.entries, boardMenuEntry{label: outcome, discover: func(a *boardApp) { a.say(outcome) }})
		}
	}
}

func (a *boardApp) scanAgents() {
	pending := &boardMenu{title: "Discover agents", entries: []boardMenuEntry{{kind: choiceInfo, label: "Scanning… · Esc cancels"}}}
	a.menu = pending
	socket := tmuxSocket()
	if tmuxPaneKey(invoke.Getenv("TMUX_PANE")) {
		socket = ""
	}
	a.submit("", func(core *Core) func(*boardApp) {
		args := []string{"discover"}
		if socket != "" {
			args = append(args, "--socket", socket)
		}
		result, err := core.JSONWithin(args, 15*time.Second)
		var menu *boardMenu
		if err == nil {
			menu, err = discoveryMenu(result, socket)
		}
		return func(a *boardApp) {
			if a.menu != pending {
				return
			}
			a.menu = menu
			if err != nil {
				a.say(singleLine(err.Message))
			}
		}
	})
}

func discoveryMenu(value any, scope string) (*boardMenu, *SquadError) {
	invalid := func() (*boardMenu, *SquadError) { return nil, unavailable("Invalid discovery result. Scan again.") }
	version, _ := U64(Path(value, "version"))
	sources, ok := Arr(Path(value, "sources"))
	rows, listed := Arr(Path(value, "candidates"))
	truncated, complete := Bool(Path(value, "truncated"))
	_, observed := U64(Path(value, "observedAtMs"))
	if version != 1 || !ok || len(sources) == 0 || !listed || len(rows) > 256 || !complete || !observed {
		return invalid()
	}
	menu := &boardMenu{title: "Discover agents", discovery: true}
	type endpoint struct{ host, socket string }
	ready := map[endpoint]bool{}
	for _, src := range sources {
		host, _ := Str(Path(src, "host"))
		socket, _ := Str(Path(src, "socket"))
		status, _ := Str(Path(src, "status"))
		if host == "" || status == "" || scope != "" && socket != scope {
			return invalid()
		}
		if status == "ok" {
			ready[endpoint{host, socket}] = true
		} else {
			if host == "herdr" && status == "permission_denied" {
				status += " · tmt driver install herdr"
			}
			menu.entries = append(menu.entries, boardMenuEntry{kind: choiceInfo, label: singleLine(host + " · " + status)})
		}
	}
	seen := map[[3]string]bool{}
	for _, row := range rows {
		get := func(k string) string { v, _ := Str(Path(row, k)); return v }
		p := discoveredPane{host: get("host"), socket: get("socket"), pane: get("pane"), expect: get("expect")}
		p.title, _ = Str(Path(row, "display", "title"))
		p.known, _ = Str(Path(row, "identity", "id"))
		if p.known != "" && !uuidLike(p.known) {
			return invalid()
		}
		if len(p.title) > 1024 {
			return invalid()
		}
		if p.title == "" {
			p.title, _ = Str(Path(row, "display", "command"))
		}
		key := [3]string{p.host, p.socket, p.pane}
		adopt, ok := Bool(Path(row, "adoptable"))
		if !ok || seen[key] || p.host == "" || p.pane == "" || len(p.pane) > 81 || p.host == "tmux" && !tmuxPaneKey(p.pane) || strings.IndexFunc(p.pane, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return invalid()
		}
		seen[key] = true
		entry := boardMenuEntry{label: singleLine(p.host + " " + p.pane + " · " + p.title)}
		if !adopt || truncated {
			entry.kind = choiceInfo
			entry.label = singleLine(get("state") + " · " + entry.label)
		} else {
			if p.socket == "" || !ready[endpoint{p.host, p.socket}] || !validDigest(p.expect) || Path(row, "reason") != nil {
				return invalid()
			}
			for _, k := range []string{"server", "native"} {
				pid, _ := U64(Path(row, k, "pid"))
				start, _ := Str(Path(row, k, "start"))
				if pid == 0 || start == "" {
					return invalid()
				}
			}
			entry.discover = func(a *boardApp) { p.choose(a, menu) }
		}
		menu.entries = append(menu.entries, entry)
	}
	label := "Rescan"
	if truncated {
		label = "Incomplete scan · rescan"
	} else if len(rows) == 0 {
		label = "No candidates · rescan"
	}
	menu.entries = append(menu.entries, boardMenuEntry{key: "r", label: label, discover: (*boardApp).scanAgents})
	for menu.entries[menu.selected].kind == choiceInfo {
		menu.selected++
	}
	return menu, nil
}

func (p discoveredPane) choose(a *boardApp, parent *boardMenu) {
	menu := &boardMenu{title: "Bind " + p.pane, discovery: true, selected: 1}
	menu.entries = []boardMenuEntry{{key: "b", label: "Back", discover: func(a *boardApp) { a.menu = parent }}}
	for _, save := range []bool{false, true} {
		for _, existing := range []bool{false, true} {
			label, hint, initial := "New name", "Choose an agent name", ""
			if existing {
				label, hint, initial = "Existing identity", "Existing identity UUID", p.known
			}
			lifetime := "temporary"
			if save {
				lifetime = "saved"
			}
			menu.entries = append(menu.entries, boardMenuEntry{label: label + " · " + lifetime, discover: func(a *boardApp) {
				var draft *boardNamePrompt
				a.promptName(label, hint, initial, func(a *boardApp, value string) {
					if value == "" || existing && (!uuidLike(value) || strings.ToLower(value) != value) {
						a.namePrompt = draft
						draft.dialog.Hints = "Enter a name or a valid existing identity UUID."
						return
					}
					lines := []string{singleLine(p.host + " " + p.pane + " · " + fit(p.title, 64)), singleLine(p.socket), label + ": " + singleLine(value), "Binding: " + lifetime}
					a.confirmReviewed("Bind agent", lines, "Bind", func(a *boardApp) { p.submit(a, value, existing, save) })
					a.confirm.cancel = func(a *boardApp) { a.namePrompt = draft }
				})
				draft = a.namePrompt
				draft.back = menu
				draft.dialog.Buttons[1] = tui.SecondaryButton("Back")
			}})
		}
	}
	a.menu = menu
}

func (p discoveredPane) submit(a *boardApp, value string, existing, save bool) {
	selection := OpsTarget{}
	if a.workspace.Selected != nil {
		selection = *a.workspace.Selected
	}
	a.discovery.binding = true
	a.submit("Binding agent…", func(core *Core) func(*boardApp) {
		id, message := p.bind(core, value, existing, save)
		message = singleLine(message)
		return func(a *boardApp) {
			a.discovery.binding = false
			a.refreshWanted = true
			a.discovery.recent = append([]string{message}, a.discovery.recent[:min(15, len(a.discovery.recent))]...)
			if id != "" && a.workspace.Selected != nil && *a.workspace.Selected == selection && a.tab == TabAgents && a.stripEnabled() {
				if target := a.memberLinkTarget(id); target != nil {
					a.revealWorkspaceTarget(*target)
				} else if a.snapshot() != nil && a.snapshot().Roster.Members[id] == nil {
					a.workspace.PoolExpanded = true
					a.workspace.Selected = ptr(memberTarget(nil, id))
					a.follow = true
				}
			}
			a.say(message)
		}
	})
}

func (p discoveredPane) bind(core *Core, value string, existing, save bool) (string, string) {
	args := []string{"add", "--expect", p.expect, "--socket", p.socket}
	if existing {
		args = append(args, "--identity", value)
	}
	if save {
		args = append(args, "--save")
	}
	args = append(args, "--json", "--", p.pane)
	if !existing {
		args = append(args, value)
	}
	result, success, err := core.finishedDocument(args, 15*time.Second)
	if err != nil {
		return "", err.Message
	}
	status, _ := Str(Path(result, "status"))
	if Path(result, "pane") == p.pane {
		if !success && (status == "refused" || status == "partial") {
			message, _ := Str(Path(result, "error", "message"))
			return "", "Binding " + status + ": " + message
		}
		version, _ := U64(Path(result, "version"))
		id, _ := Str(Path(result, "id"))
		name, _ := Str(Path(result, "name"))
		lifetime, _ := Str(Path(result, "lifetime"))
		if success && version == 1 && (status == "bound" || status == "already_bound") && Path(result, "bound") == true && uuidLike(id) && (!existing || value == id) && name != "" && (lifetime == "saved" || !save && lifetime == "temporary") {
			message := name + " bound to " + p.pane + " · " + lifetime
			if status == "already_bound" {
				message = name + " already bound to " + p.pane + " · " + lifetime
			}
			agent, _ := Str(Path(result, "agentName", "name"))
			switch Path(result, "agentName", "status") {
			case "set":
				message += " · host name " + agent
			case "not_linked":
				message += " · host name not linked"
			case "refused":
				reason, _ := Str(Path(result, "agentName", "message"))
				message += " · host name refused: " + reason
			}
			return id, message
		}
	}
	return "", "Binding unconfirmed. Rescan before retrying."
}
