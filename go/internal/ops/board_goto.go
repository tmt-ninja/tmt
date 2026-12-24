package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Go to only navigates. It never sends, executes a command or mutates a
// delivery policy. Editors, framed programs and user bindings take priority.
func (a *boardApp) goToAvailable() bool {
	return a.input == nil && !a.searching && !a.modalOpen() && !a.loading && a.moving == nil && a.saved.moving == nil && a.terminals.typing == nil && !a.isFramed() && a.kept.picker == nil && a.bindings()["ctrl-p"] == nil && a.snapshot() != nil
}

func (a *boardApp) paintGoTo(b *tui.Buffer, area tui.Rect, used uint16) {
	if area.IsEmpty() || !a.goToAvailable() {
		return
	}
	available := satSub16(area.Width, used)
	if !a.flow.open && a.tab == TabAgents && a.workspace.Selected != nil {
		available = satSub16(available, 16)
	}
	if available < 12 {
		return
	}
	label := " ^P Go to "
	if available >= 26 {
		label = " ^P Go to agent or page "
	}
	a.goToHit = tui.NewRect(area.X+used+1, area.Y, uint16(len(label)), 1)
	style := a.role(clistyle.RoleAccent).Patch(a.look.wash(clistyle.RoleAccent, 6))
	if a.goToHit == a.pointerCue {
		style = a.look.focusStyle()
	}
	tui.PaintLeft(b, a.goToHit, tui.StyledLine(label, style))
}

func (a *boardApp) openGoTo() {
	if !a.goToAvailable() {
		return
	}
	menu := &boardMenu{title: "Go to  /  Pages and agents"}
	search := map[string]string{}
	add := func(glyph string, ink clistyle.Role, name, terms string, visit func(*boardApp)) {
		id := "goto-" + itoa(len(menu.entries))
		search[id] = name + " " + terms
		menu.entries = append(menu.entries, boardMenuEntry{kind: choiceAction, id: id, chip: &menuChip{glyph, ink}, label: name, discover: visit})
	}
	jump := func(tab OpsTab, app *boardApp) {
		app.closeActivityView()
		app.flow.open = false
		app.flow.echo = nil
		app.flow.heat.hovered = flowRoute{}
		app.selectTab(tab)
	}
	add("A", clistyle.RoleWaiting, "Agents   /  Needs attention", "focus held blocked waiting unread", func(app *boardApp) { jump(TabAgents, app); app.openAttention() })
	add("1", clistyle.RoleAccent, "Agents   /  Roster", "members squads", func(app *boardApp) { jump(TabAgents, app); app.focus = 0 })
	for _, page := range a.activityFocusable() {
		terms := map[string]string{"People": "delivery receiving digest recipients", "Routes": "matrix who can talk permissions", "Rules": "shifts schedule", "Jobs": "cron timers", "Savings": "cost digest wakes batching", "Owner": "permissions admin"}
		add(page.key, clistyle.RoleWorking, "Activity /  "+page.title, terms[page.title], func(app *boardApp) { jump(TabActivity, app); app.dispatchCommand(page.title) })
		if page.section == sectionMatrix {
			add("v", clistyle.RoleWaiting, "Activity /  Hot pairs", "traffic heat talk", func(app *boardApp) {
				jump(TabActivity, app)
				app.dispatchCommand("Routes")
				if !app.orch.matrix.heat {
					app.togglePairs()
				}
			})
		}
	}
	if a.liveBoard() {
		for i, title := range flowViewNames {
			add("3", clistyle.RoleReview, "Flow     /  "+title, "network", func(app *boardApp) {
				if app.liveBoard() {
					app.closeActivityView()
					app.flow.chooseView(flowView(i))
					app.flow.open = true
				}
			})
		}
		add("5", clistyle.RoleReview, "Activity /  Reminders", "team agent rules digest discipline scheduled reminders timer compaction", (*boardApp).openReminders)
		add("W", clistyle.RoleReview, "Board    /  Time window", "range charts", (*boardApp).openDigestWindow)
	}
	add("p", clistyle.RoleReview, "Board    /  Palette", "appearance themes colors", func(app *boardApp) { jump(TabAgents, app); app.openPalette() })
	if a.driverKeys != nil {
		add("i", clistyle.RoleReview, "Board    /  Terminal keys", "setup tmux return key", func(app *boardApp) {
			jump(TabAgents, app)
			app.openDriverKeys(tui.Rect{})
			if app.menu != nil {
				app.menu.anchor = nil
			}
		})
	}
	if a.reload.pending() {
		add("r", clistyle.RoleWaiting, "Board    /  Reload now", "new version upgrade restart", (*boardApp).reloadNow)
	}
	add("?", clistyle.RoleMuted, "Board    /  Help", "keyboard shortcuts settings", func(app *boardApp) {
		if !app.activityViewOpen() {
			jump(app.tab, app)
		}
		app.openHelp(false)
	})
	snap := a.snapshot()
	rooms := map[string]string{}
	for _, sq := range snap.Roster.Squads {
		rooms[sq.RoomID] = singleLine(sq.Name)
	}
	for _, row := range a.focusRows(a.workspace.Query) {
		target := row.Target
		if target.Kind != TargetMember || row.Observation == ObservationUnavailable {
			continue
		}
		member := snap.Roster.Members[target.Identity]
		if member == nil || snap.Rows[target] == nil {
			continue
		}
		name := singleLine(member.Name)
		room := rooms[target.Room]
		if !target.HasRoom {
			room = "Common pool"
		}
		_, plain := Str(snap.Rows[target].Get("plainProgram"))
		action := "Talk"
		if plain {
			action = "View"
		}
		add("@", clistyle.RoleAccent, action+"  "+name+"  /  "+room, "@"+name, func(app *boardApp) {
			app.closeActivityView()
			if !app.focusAgent(target, name, !plain) {
				app.say("Agent changed. Reopen Go to.")
			}
		})
	}
	menu.allowFilter(nil)
	menu.find.search = search
	a.menu = menu
}
