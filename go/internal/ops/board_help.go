package ops

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Help and Settings share navigation but keep independent scroll positions.
const (
	helpFile          = "squad.help.xml"
	helpMarkup        = `<tmt-view version="1"><tmt-modal id="help" title="help" placement="body"><tmt-scroll id="help-body"><tmt-key-help id="help-keys" bind="$.help" heading-token="text" heading-bold="true" section-gap="1"/></tmt-scroll><tmt-text slot="footer" token="muted" bind="$.footer"/></tmt-modal></tmt-view>`
	helpFooter        = "↑↓ scroll · PgUp/PgDn page · Esc close"
	helpReadingFooter = "↑↓ scroll · PgUp/PgDn page · Tab settings · Esc close"
)

var helpTemplate = sync.OnceValue(func() *tui.SurfaceTemplate[struct{}] {
	schema := pickerSchema(nil, nil)
	schema.Fields["help"] = tui.KeyHelpSchema()
	return compilePicker(helpFile, helpMarkup, schema)
})

// boardHelp is the open panel: reading the keys, or choosing a settings row.
type boardHelp struct {
	ui, choices *pickerState
	settings    bool
	hosts       *hostsPanel
}

func newBoardHelp(settings bool) *boardHelp {
	return &boardHelp{ui: newPickerState(nil), choices: newPickerState(nil), settings: settings}
}

// shortKeys prints a list of keys as Help does: control chords short.
func shortKeys(keys string) string {
	parts := strings.Split(keys, ", ")
	for index, key := range parts {
		if label, ok := ctrlLabel(key); ok {
			parts[index] = label
		} else if key == "backtab" {
			parts[index] = "Shift+Tab"
		}
	}
	return strings.Join(parts, ", ")
}

func ctrlLabel(event string) (string, bool) {
	label, ok := map[string]string{"ctrl-l": "^L", "ctrl-k": "^K", "ctrl-g": "^G", "ctrl-r": "^R"}[event]
	return label, ok
}

func helpEntry(id, keys, description string) tui.KeyHelpEntry {
	return tui.KeyHelpEntry{ID: id, Keys: shortKeys(keys), Description: description}
}

func helpSection(id, title string, rows [][2]string) tui.KeyHelpSection {
	section := tui.KeyHelpSection{ID: id, Title: title}
	for index, row := range rows {
		section.Entries = append(section.Entries, helpEntry("row-"+strconv.Itoa(index), row[0], row[1]))
	}
	return section
}

// workspaceDescription is how the workspace describes an action.
func workspaceDescription(action *Action) string {
	switch {
	case action.Verb == "jump" && len(action.Args) == 0:
		return "focus the member's pane"
	case action.Verb == "run":
		program := "program"
		if len(action.Args) > 0 {
			if literal, ok := action.Args[0].Literal(); ok {
				program = literal
			}
		}
		return "run " + program + " for this member"
	}
	return action.Description()
}

// composerFocusHint names how to start writing.
func (a *boardApp) composerFocusHint() string {
	bindings := a.bindings()
	if action := bindings["enter"]; action != nil && action.Verb == "talk" {
		return "⏎ write"
	}
	keys := make([]string, 0, len(bindings))
	for key := range bindings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if bindings[key].Verb == "talk" {
			return key + " write"
		}
	}
	return "click to write"
}

// parameterObservations is the selected occurrence's held public
// observations for binding templates.
func (a *boardApp) parameterObservations(row *Object) *Object {
	ops := &Object{}
	if id, ok := Str(row.Get("id")); ok {
		if agent, ok := a.references.agents[id]; ok && agent.parameters != nil {
			ops = agent.parameters.Clone()
		}
	}
	target := a.workspace.Selected
	var room *string
	if target != nil && (target.Kind == TargetSquad || target.Kind == TargetMember && target.HasRoom) {
		room = &target.Room
	}
	if room != nil {
		squad := Obj("roomId", *room)
		for _, each := range a.snapshot().Roster.Squads {
			if each.RoomID == *room {
				squad.Set("name", each.Name)
			}
		}
		ops.Set("squad", squad)
	}
	roomID := ""
	if room != nil {
		roomID = *room
	}
	var scope *cronCountScope
	if target != nil {
		switch target.Kind {
		case TargetSquad:
			scope = &cronCountScope{room: roomID, byRoom: true}
		case TargetMember:
			if id, ok := Str(row.Get("id")); ok {
				scope = &cronCountScope{owner: id, room: roomID, byOwner: true}
			}
		case TargetPool, TargetDigestAll:
			scope = &cronCountScope{}
		}
	}
	if scope != nil {
		if count, ok := a.cron.counts.count(*scope); ok {
			ops.Set("timers", Obj("active", Number(strconv.FormatUint(uint64(count.active), 10)), "total", Number(strconv.FormatUint(uint64(count.total), 10))))
		}
	}
	return ops
}

// parameterInventory lists every parameter a binding could read, resolved
// as execution would, with unavailable values visible.
func parameterInventory(p TemplateParameters) []string {
	caller := "unavailable (resolved at dispatch)"
	if p.BoardPane != nil {
		caller = rustDebugString(*p.BoardPane)
	}
	out := []string{"{board_pane} · string · public whoami sample · " + caller}
	var visit func(namespace string, value any, path string)
	visit = func(namespace string, value any, path string) {
		switch typed := value.(type) {
		case *Object:
			for _, key := range typed.Keys() {
				next := path + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
				if parameterPath(next) {
					visit(namespace, typed.Get(key), next)
				}
			}
		case []any:
			for index, item := range typed {
				visit(namespace, item, path+"/"+strconv.Itoa(index))
			}
		default:
			field := namespace + ":" + path
			kind := "absent"
			switch value.(type) {
			case string:
				kind = "string"
			case Number:
				kind = "number"
			case bool:
				kind = "boolean"
			}
			text := "unavailable"
			if resolved, err := p.Resolve(field); err == "" {
				text = resolved
				if _, ok := value.(string); ok {
					text = rustDebugString(resolved)
				}
			}
			source := "Ops selected scope"
			if namespace == "row" {
				source = "public Ops row"
			} else if parts := strings.Split(path, "/"); len(parts) > 1 {
				switch parts[1] {
				case "runningDriver", "driverSupport", "resume", "location":
					source = "Core ls observation"
				}
			}
			out = append(out, "{"+field+"} · "+kind+" · "+source+" · "+text)
		}
	}
	visit("row", p.Row, "")
	if p.Ops != nil {
		visit("ops", p.Ops, "")
	}
	return out
}

// helpModel is the panel's key help.
func (a *boardApp) helpModel() tui.KeyHelp {
	if a.reminders != nil && a.reminders.other.open {
		return tui.KeyHelp{Sections: []tui.KeyHelpSection{helpSection("others", "Other rules · Read only", [][2]string{
			{"↑↓ / j k", "Select a rule, or click or scroll in the list."},
			{"Home / End", "Select the first or last rule."},
			{"PgUp / PgDn", "Read details. The wheel scrolls under the pointer."},
			{"[ ] / r", "Switch teams or refresh."},
			{"Queued", "Accepted for delivery. Last run uses the scheduled UTC minute."},
			{"—", "No measurement available."},
			{"Esc / o", "Return to Reminders."},
		})}}
	}
	if a.reminders != nil {
		return tui.KeyHelp{Sections: []tui.KeyHelpSection{helpSection("reminders", "Reminders", [][2]string{
			{"↑↓ / j k", "Select a rule, or click or scroll in the list."},
			{"Home / End", "Select the first or last rule."},
			{"/", "Find by name, recipient, ID, trigger or is:on / is:off. Enter jumps. Esc cancels."},
			{"PgUp / PgDn", "Read details. The wheel scrolls under the pointer."},
			{"[ ] / r", "Switch teams or refresh the current team."},
			{"o", "View Other rules when this team has timers."},
			{"CLI", "tmt digest rules list|show|set|delete --team <team>"},
			{"Esc / q", "Leave Reminders or quit the board."},
		})}}
	}
	if a.flow.open {
		return tui.KeyHelp{Sections: []tui.KeyHelpSection{helpSection("flow", "Flow", [][2]string{
			{"Space / [ ]", "Switch Lines and Globe."},
			{"v", "Choose the view from a list."},
			{"← / →", "Page the routes."},
			{"↑ / ↓", "Turn the Globe."},
			{"H", "Switch live and history order."},
			{"W", "Change the time window."},
			{"c", "Show or hide message previews on the Globe."},
			{"h", "Open the held messages."},
			{"Click", "Talk to an agent."},
			{"1 / 2 / Esc", "Go to Agents, go to Activity, or leave Flow."},
			{"q", "Quit the board."},
		})}}
	}
	bindings := a.bindings()
	keys := make([]string, 0, len(bindings))
	for key := range bindings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	workspace := a.view != nil && a.view.home != nil
	var entries []tui.KeyHelpEntry
	for _, key := range keys {
		action := bindings[key]
		description := action.Description()
		if workspace {
			description = workspaceDescription(action)
			if action.Verb == "annotate" {
				literal, _ := "", false
				if len(action.Args) > 0 {
					literal, _ = action.Args[0].Literal()
				}
				if literal != "member" {
					description = "write a note to the selected agent's lead"
					if selected := a.workspace.Selected; selected != nil && selected.Kind == TargetSquad {
						description = "write a note to the selected squad's lead"
					}
				}
			}
		}
		entries = append(entries, helpEntry("binding-"+key, key, description))
	}
	sections := []tui.KeyHelpSection{{ID: "bindings", Title: "keys that work here", Entries: entries}}
	if a.tab == TabActivity || a.tab == TabAgents {
		guide := tui.KeyHelpSection{ID: "local-shortcuts", Title: "On this page"}
		add := func(key, desc string) {
			if bindings[key] == nil {
				guide.Entries = append(guide.Entries, helpEntry("shortcut-"+key, key, desc))
			}
		}
		if a.liveBoard() {
			add("5", "Activity / Reminders · team and agent rules")
		}
		if a.tab == TabActivity {
			for _, page := range a.activityFocusable() {
				add(page.key, page.title)
			}
			if a.digestPanels().SideShown() {
				add("X", "Inspect blocked routes and approvals")
				add("v", "Hot pairs · both directions, last hour")
				add("0", "Return to live rules")
				if a.orch.section != sectionMatrix && a.orch.section != sectionChart && a.liveRules() {
					for _, p := range shiftPatterns {
						add(p.key, p.title+" · "+p.when+" · draft only")
					}
				}
			}
			if a.showImpact() {
				add("t", "Compare batching intervals with actual history")
			}
		} else {
			if a.driverKeys != nil {
				add("i", "Terminal setup")
			}
			if a.workspace.Selected != nil {
				add("p", "Palette")
			}
			if len(a.kept.items) > 0 {
				add("B", "Browse kept messages")
			}
		}
		if len(guide.Entries) > 0 {
			sections = append([]tui.KeyHelpSection{guide}, sections...)
		}
	}
	sections = append(sections, helpStaticSections[0], helpStaticSections[1])
	if a.tab == TabAgents || a.tab == TabActivity {
		sections = append(sections, helpUsageChart)
		if a.limitsEnabled() && (a.limits == nil || len(a.limits) > 0) {
			sections = append(sections, helpProviderLimits)
		}
	}
	if s := a.snapshot(); s != nil && len(s.notices) > 0 {
		section := tui.KeyHelpSection{ID: "migration-notices", Title: "configuration migration (file preserved)"}
		for i, text := range s.notices {
			section.Entries = append(section.Entries, helpEntry("notice-"+strconv.Itoa(i), "", text))
		}
		sections = append(sections, section)
	}
	sections = append(sections, tui.KeyHelpSection{ID: "composer-focus", Title: "message composer focus", Entries: []tui.KeyHelpEntry{
		helpEntry("focus-message", "", a.composerFocusHint()+"; opening keeps the draft and sends nothing; double-click still inspects content")}})
	// Member links and provider forms join with Talk; neither hint shows here.
	sections = append(sections, helpDigestEstimate, helpLiveBoard, helpActivityTab)
	if snap := a.orch.snapshot(); snap != nil && snap.jobs.listed != nil && slices.ContainsFunc(snap.jobs.listed.rows, func(job cronJobRow) bool { return job.approved != nil }) {
		sections = append(sections, helpCheckJobs)
	}
	sections = append(sections, helpChatDelivery, helpEditor)
	if row := a.selectedRow(); row != nil {
		ops := a.parameterObservations(row)
		section := tui.KeyHelpSection{ID: "binding-parameters", Title: "binding parameters · held row sample"}
		for index, text := range parameterInventory(TemplateParameters{Row: row, Ops: ops}) {
			section.Entries = append(section.Entries, helpEntry("parameter-"+strconv.Itoa(index), "", text))
		}
		sections = append(sections, section)
	}
	if a.scope() == ScopeReader {
		section := tui.KeyHelpSection{ID: "strip-keys", Title: "tab strip shortcuts (disabled in this scope)"}
		for _, name := range []string{"PaneTalk", "PaneMeasure"} {
			bound := false
			for _, action := range bindings {
				bound = bound || uiIs(action, name)
			}
			if bound {
				continue
			}
			if key := a.uiKey(name, ""); key != "" {
				spec := uiSpecByAction(name)
				section.Entries = append(section.Entries, helpEntry(spec.name, key, spec.description))
			}
		}
		if len(section.Entries) > 0 {
			sections = append(sections, section)
		}
	}
	if a.versions != nil {
		sections = append(sections, helpSection("versions", "versions", [][2]string{{"tmt", a.versions.cli}, {"ops", a.versions.ops}}))
	}
	if a.snapshot() != nil {
		sections = append(sections, helpSection("settings", "settings", [][2]string{{"Tab", "open workspace settings"}}))
	}
	return tui.KeyHelp{Sections: sections}
}

func uiSpecByAction(action string) uiSpec {
	for _, spec := range uiSpecs {
		if spec.action == action {
			return spec
		}
	}
	return uiSpec{}
}

func (a *boardApp) renderHelp(buffer *tui.Buffer, body tui.Rect) {
	h := a.help
	if h == nil || a.themePicker != nil || a.terminalKeys != nil {
		return
	}
	if h.settings {
		// Keep the calling row, but give the active dialog the only cursor and footer.
		if a.menu != nil || a.settings != nil || a.coreSettings != nil || a.roomChecklistShown() || a.newMember != nil && a.newMember.shown {
			return
		}
		if h.hosts != nil {
			a.renderHosts(buffer, body, h.hosts)
			return
		}
		a.renderWorkspaceSettings(buffer, body)
		return
	}
	footer := helpFooter
	if a.snapshot() != nil {
		footer = helpReadingFooter
	}
	value := map[string]any{"help": a.helpModel().Value(), "rows": []any{}, "query": "", "status": "", "notes": []any{}, "footer": footer}
	h.ui.renderModal(helpFile, helpTemplate(), value, buffer, a.look, body)
	if position, ok := h.ui.list.Scroll.OverflowPosition(); ok {
		tui.PaintLeft(buffer, h.ui.frame.Areas.Position, tui.StyledLine(position, a.role(clistyle.RoleMuted)))
	}
}
