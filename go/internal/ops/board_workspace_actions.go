package ops

import (
	"maps"
	"slices"
	"strings"
)

// Keep setup commands readable even when the normal half-width chip
// would hide the last argument. The extension still owns the action.
func (a *boardApp) submitBrowser(progress string, open func(*Core) (string, *SquadError)) {
	a.submit(progress, func(core *Core) func(*boardApp) {
		message, err := open(core)
		return func(a *boardApp) {
			if err != nil {
				message = err.Message
			}
			a.say(message)
			a.notice.failed, a.notice.wide = err != nil, true
		}
	})
}

// Remote owns browser launch and reports its URL in human mode.
func openWeb(core *Core) (string, *SquadError) {
	text, err := core.Text("remote", "open", "--open")
	if err != nil {
		switch {
		case strings.Contains(err.Message, "official extension") && strings.Contains(err.Message, "not installed"):
			return "", newError(err.Code, "Run tmt extension install remote")
		case strings.Contains(err.Message, "Remote is not running"):
			return "", newError(err.Code, "Stopped · tmt remote serve")
		}
		return "", err
	}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return singleLine(line), nil
		}
	}
	return "", newError("COMMAND_FAILED", "tmt remote open printed nothing.")
}

func wheelEscapes(listing string) bool {
	for line := range strings.SplitSeq(listing, "\n") {
		if strings.Contains(line, "WheelUpPane") && strings.Contains(line, "copy-mode") && !strings.Contains(line, "alternate_on") && !strings.Contains(line, "mouse_any_flag") {
			return true
		}
	}
	return false
}

type managementChoice struct {
	target OpsTarget
	form   workspaceKind
	action string
	// pick answers the form's first field: an identity, or "" for no lead.
	pick *string
}

func (a *boardApp) manageSquad() {
	selected := a.workspace.Selected
	if a.tab != TabAgents || selected == nil || !a.selectionVisible() {
		a.say("Select a visible squad explicitly.")
		return
	}
	if selected.Kind == TargetMember {
		a.beginMembershipMove()
		return
	}
	menu := &boardMenu{title: "Workspace"}
	add := func(label, action string, kind workspaceKind) {
		menu.entries = append(menu.entries, boardMenuEntry{label: label, manage: &managementChoice{target: *selected, form: kind, action: action}})
	}
	if squad := a.workspaceSquad(); squad != nil {
		menu.title = singleLine(squad.Name)
		if a.snapshot().Preferences.Hidden[squad.RoomID] {
			add("Show squad", "ShowSquad", 0)
		} else {
			add("Hide squad", "HideSquad", 0)
		}
		add("Add member", "", kindAdd)
		add("Set/clear lead", "", kindLead)
		add("Rename squad", "", kindRenameSquad)
		add("Timers", "Timers", 0)
	} else if selected.Kind != TargetPool {
		a.say("Select a visible squad explicitly.")
		return
	}
	add("Create squad", "", kindCreate)
	for _, act := range a.bindings() {
		if uiIs(act, "DiscoverAgents") {
			add("Add an agent already running", "DiscoverAgents", 0)
			break
		}
	}
	a.menu = menu
}

func (a *boardApp) chooseManagement(c managementChoice) {
	if a.tab != TabAgents || a.loading || a.workspace.Selected == nil || *a.workspace.Selected != c.target || !a.selectionVisible() {
		a.say("The row changed. Open Manage again.")
		return
	}
	if c.action != "" {
		a.workspaceAction(c.action)
		return
	}
	kept := a.form != nil && a.form.kind == c.form && a.form.stage != stageResult
	if c.pick == nil && !kept && (c.form == kindAdd || c.form == kindLead) {
		a.pickAgent(c)
		return
	}
	a.workspaceBegin(c.form)
	if c.pick != nil && a.form != nil && a.form.kind == c.form && a.form.stage == stageFields {
		a.workspaceSubmitField(*c.pick)
	}
}

// pickAgent lists who can join or lead the selected squad; typing filters.
func (a *boardApp) pickAgent(c managementChoice) {
	squad := a.workspaceSquad()
	if squad == nil || a.snapshot() == nil {
		a.say("Select a visible squad explicitly.")
		return
	}
	name := singleLine(squad.Name)
	menu := &boardMenu{title: "Add to " + name}
	if c.form == kindLead {
		menu.title = "Lead of " + name
	}
	members := slices.Collect(maps.Values(a.snapshot().Roster.Members))
	joined := func(m *OpsMember) bool { return slices.Contains(squad.Members, m.ID) }
	slices.SortFunc(members, func(x, y *OpsMember) int {
		if c.form == kindLead && joined(x) != joined(y) {
			if joined(x) {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Name, y.Name)
	})
	add := func(id, label string) {
		choice := c
		choice.pick = &id
		menu.entries = append(menu.entries, boardMenuEntry{id: "agent:" + id, label: label, manage: &choice})
	}
	for _, member := range members {
		label := singleLine(member.Name)
		switch {
		case c.form == kindAdd && joined(member):
			continue
		case c.form == kindLead && squad.Lead != nil && *squad.Lead == member.ID:
			label += pickNote + "leads now"
		case c.form == kindLead && !joined(member):
			label += pickNote + "joins the squad"
		}
		add(member.ID, label)
	}
	if c.form == kindLead && squad.Lead != nil {
		add("", "No lead")
	}
	if len(menu.entries) == 0 {
		a.say("Every agent is already in " + name + ".")
		return
	}
	menu.allowFilter(nil)
	a.menu = menu
}

// pickNote parts an agent's name from what choosing it means.
const pickNote = "  ·  "

func (a *boardApp) setSquadHidden(hide bool) {
	squad := a.workspaceSquad()
	if squad == nil || a.workspace.Selected.Kind != TargetSquad || !a.selectionVisible() {
		a.say("Select a visible squad explicitly.")
		return
	}
	room := squad.RoomID
	save := func(a *boardApp) {
		if a.workspace.Selected == nil || *a.workspace.Selected != squadTarget(room) || !a.selectionVisible() {
			a.say("The selected squad changed.")
			return
		}
		next := a.snapshot().Preferences
		next.Hidden = maps.Clone(next.Hidden)
		if hide {
			if next.Hidden == nil {
				next.Hidden = map[string]bool{}
			}
			next.Hidden[room] = true
		} else {
			delete(next.Hidden, room)
		}
		a.workspaceSave(next, "")
	}
	if hide {
		a.confirmWith("Hide squad", []string{singleLine(squad.Name) + " will be hidden from Agents."}, "Hide", false, save)
	} else {
		save(a)
	}
}

// Report obsolete settings from the held document. Help never rewrites it.
func (c *Config) workspaceNotices() []string {
	var notices []string
	warn := func(path, reason string) { notices = append(notices, "`"+singleLine(path)+"` "+reason) }
	board := func(path string, item any) {
		table, _ := TableLike(item)
		for _, key := range table.Keys() {
			switch key {
			case "mode", "direction", "panes", "sizes", "layout", "collapsed", "fold_below", "view", "hidden_columns":
				warn(path+"."+key, "belongs to the retired pane layout. Choose workspace.layout = auto, side or stack.")
			case "ask_lead":
				warn(path+".ask_lead", "is retired. Select an agent explicitly in Talk.")
			case "home_replies":
				warn(path+".home_replies", "is retired. Open the selected agent's conversation explicitly.")
			}
		}
	}
	board("board", c.configItem("board"))
	squads, _ := TableLike(c.configItem("squad"))
	for _, name := range squads.Keys() {
		prefix := "squad." + name + "."
		board(prefix+"board", c.configItem("squad", name, "board"))
		for _, key := range []string{"layout", "rows", "columns", "sections"} {
			if c.configItem("squad", name, key) != nil {
				warn(prefix+key, "still applies to CLI listings. The workspace uses its squad tree and agent details.")
			}
		}
		if c.configItem("squad", name, "notes", "render") != nil {
			warn(prefix+"notes.render", "belongs to the retired notebook pane. The workspace reads agent responses.")
		}
	}
	for _, group := range []string{"tabs", "links"} {
		table, _ := TableLike(c.configItem(group))
		for _, key := range table.Keys() {
			if group == "tabs" {
				warn("tabs."+key, "still applies to CLI listings. Use workspace pins and sorting on the board.")
			} else {
				warn("links."+key, "belongs to retired notebook links. Configure an explicit workspace binding or opener.")
			}
		}
	}
	for _, key := range []string{"overview_panels", "digest_panels"} {
		item := c.configItem("workspace", key)
		if item == nil {
			continue
		}
		kind := overviewPanelKind
		if key == "digest_panels" {
			kind = digestPanelKind
		}
		for _, field := range []string{"order", "hidden"} {
			raw := c.configItem("workspace", key, field)
			values, _ := raw.([]any)
			for _, value := range values {
				if id, ok := value.(string); ok && slices.Contains(kind.retired, id) {
					warn("workspace."+key+"."+field, "contains retired panel "+id+".")
				}
			}
			if kind == digestPanelKind && field == "order" && raw != nil {
				warn("workspace.digest_panels.order", "is retired. Digest sections have fixed positions.")
			}
		}
		if problem := observePanels(kind, item).Error(); problem != "" {
			warn("workspace."+key, problem)
		}
	}
	return notices
}

func (a *boardApp) probeWheel(socket string, read func(string, ...string) (string, bool)) {
	a.submit("", func(*Core) func(*boardApp) {
		listing, ok := read("tmux", "-S", socket, "list-keys", "-T", "root", "WheelUpPane")
		return func(a *boardApp) {
			if ok && wheelEscapes(listing) && a.notice == nil {
				a.say("Wheel-up may scroll tmux, not the board · see tmt-ops skill: tmux wheel")
			}
		}
	})
}
