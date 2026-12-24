package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A press belongs to the displayed recipient and report. Switching targets
// between a key and the next paint must never retarget a delivery action.
type dispatchSelection struct {
	report                    *orchReport
	section                   orchSection
	deck                      orchDeckPage
	recipient                 OpsTarget
	sender, target, plan, job string
	header                    orchHeader
	scope                     *orchMatrixScope
	owner                     int
	live, ended, heat, usage  bool
	period                    DigestWindow
	trialMinutes              int
	order                     impactOrder
}

func (a *boardApp) dispatchSelection() dispatchSelection {
	s := &a.orch
	id := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}
	d := dispatchSelection{report: s.report, section: s.section, deck: s.deck, sender: id(s.selected), target: id(s.target), plan: id(s.planSelection), job: id(s.job), header: s.matrix.header, scope: s.matrix.scope, owner: s.ownerCard, live: s.followNow, ended: s.onEnded, heat: s.matrix.heat, usage: s.showUsage, period: a.reportWindow(), order: s.order, trialMinutes: s.trialMinutes}
	if selected := a.workspace.Selected; selected != nil {
		d.recipient = *selected
	}
	return d
}

func (a *boardApp) selectRecipient(target OpsTarget) bool {
	for i, row := range a.rows() {
		if row.Target == target {
			a.workspaceSelect(i)
			return true
		}
	}
	return false
}

// Activity has one row per identity, even for a member of several
// squads. Require an explicit link for a room-scoped action in that case.
func (a *boardApp) activityRoom(id, title string, choose func(*boardApp, OpsTarget)) {
	snap := a.snapshot()
	if snap == nil {
		return
	}
	vis := a.workspace.Visibility
	vis.RevealHidden = true
	eligible := func(s *OpsWorkspaceSnapshot, squad *OpsSquad) bool {
		return s != nil && squad != nil && vis.shows(squad.RoomID, s.Preferences) && slices.Contains(squad.Members, id)
	}
	selection := a.dispatchSelection()
	menu := &boardMenu{title: title + "  /  Squad"}
	if person := snap.Roster.Members[id]; person != nil {
		menu.title = title + "  /  " + singleLine(person.Name)
	}
	for i := range snap.Roster.Squads {
		sq := &snap.Roster.Squads[i]
		if !eligible(snap, sq) {
			continue
		}
		name, room := sq.Name, sq.RoomID
		menu.entries = append(menu.entries, boardMenuEntry{label: singleLine(name), kind: choiceAction, discover: func(app *boardApp) {
			current := app.rosterSquad(room)
			d := app.dispatchSelection()
			// A refreshed policy report is fine if the recipient, page,
			// operation and actual squad membership are unchanged.
			d.report = selection.report
			if app.tab != TabActivity || !app.orch.followNow || selection != d || !eligible(app.snapshot(), current) || current.Name != name {
				app.say("Membership or selection changed. Choose the squad again.")
				return
			}
			choose(app, memberTarget(&room, id))
		}})
	}
	switch len(menu.entries) {
	case 0:
		a.say("Select an agent in a squad.")
	case 1:
		a.menuChoose(menu.entries[0])
	default:
		a.menu = menu
	}
}

func (a *boardApp) focusActivity(section orchSection) {
	if !activitySectionShown(a.digestPanels(), section) {
		return
	}
	s := &a.orch
	s.routeBack = nil
	prev := s.section
	s.section = section
	s.showUsage = false
	s.trialMinutes = 0
	s.matrix.heat = false
	if section == sectionAgents {
		s.deck = deckRules
		a.follow = true
	}
	if section == sectionDeck && s.deck == deckJobs && s.selectedJob() == nil {
		if snap := s.snapshot(); snap != nil && snap.jobs.listed != nil && len(snap.jobs.listed.rows) > 0 {
			s.job = ptr(snap.jobs.listed.rows[0].jobID)
		}
	}
	if section == sectionDeck && s.deck == deckRules && s.selectedRuleRow() == nil {
		if rows := s.ruleRows(); len(rows) > 0 {
			s.onEnded = rows[0].isEnded
			if !s.onEnded {
				s.planSelection = ptr(s.snapshot().planRows[rows[0].plan].id)
			}
		}
	}
	if section != sectionMatrix || prev == sectionMatrix {
		return
	}
	current := a.selectedMember()
	snap := s.snapshot()
	if current == nil {
		s.matrix.scope = &orchMatrixScope{all: true}
		return
	}
	if snap == nil {
		return
	}
	prior := s.matrix.scope
	s.matrix.scope = &orchMatrixScope{all: true}
	if current.HasRoom {
		s.matrix.scope = &orchMatrixScope{room: current.Room}
	}
	members := a.matrixMembers(snap)
	at := slices.IndexFunc(members, func(m *orchMember) bool { return m.identityID == current.Identity })
	if at < 0 {
		s.matrix.scope = prior
		a.say("Recipient outside this route view. Use / to choose a squad.")
		return
	}
	from := 0
	for i, m := range members {
		if i == at {
			continue
		}
		from = i
		if s.selected == nil || *s.selected == m.identityID {
			break
		}
	}
	a.matrixSelect(from, at, matrixHeaderNone)
}

func (a *boardApp) dispatchCommand(cmd string) {
	s := &a.orch
	switch cmd {
	case "periods":
		a.showRulePeriods()
	case "pairs":
		a.togglePairs()
	case "People":
		a.focusActivity(sectionAgents)
	case "Routes":
		a.focusActivity(sectionMatrix)
	case "Savings", "Usage":
		a.focusActivity(sectionChart)
		s.showUsage = cmd == "Usage"
		a.follow = true
	case "route-trial":
		a.startRouteTrial()
	case "what-if":
		if a.showImpact() && s.trialMinutes != 0 && s.routeBack != nil {
			a.leaveTrial()
		} else if a.showImpact() {
			if s.trialMinutes == 0 {
				s.trialMinutes = 15
			} else {
				s.trialMinutes = 0
			}
		}
	case "draft-trial":
		a.trialDraft()
	case "1d", "7d", "30d":
		if a.showImpact() {
			w, _ := parseDigestWindow(cmd)
			s.impactPeriod = &w
			if s.routeBack == nil {
				s.trialMinutes = 0
			}
		}
	case "Rules", "Jobs", "Owner":
		for _, page := range orchDeckOrder {
			if cmd == page.title() {
				s.deck = page
				a.focusActivity(sectionDeck)
				return
			}
		}
	case "edit-delivery":
		if a.liveRules() && a.selectedMember() != nil {
			if m := a.orchSelectedMember(s.snapshot()); m != nil && m.effective.receiving.source.planID != nil {
				s.planSelection = ptr(*m.effective.receiving.source.planID)
				s.onEnded = false
				a.activityPlanOpen(false)
			}
		}
	case "recipient":
		a.recipientMenu()
	case "choose-owner":
		a.ownerControl(orchControl{kind: controlOwnerChoose})
	case "total-estimate":
		a.showEstimateBasis(true)
	case "estimate-basis":
		a.openEstimateBasis()
	case "range":
		a.openDigestWindow()
	case "order":
		a.chooseImpactOrder()
	case "inspect":
		a.inspectReach()
	case "pick-job":
		a.newJobPicker()
	case "restrictions":
		a.routeRestrictions()
	case "find-route":
		a.routeFinder("", nil)
	case "route-options":
		a.routeOptions()
	case "scope":
		a.matrixScopeMenu()
	case "base":
		if !s.followNow {
			a.say("Return to Now before changing delivery.")
			return
		}
		if target := a.selectedMember(); target != nil {
			a.activityRoom(target.Identity, "Base delivery", func(app *boardApp, chosen OpsTarget) {
				app.workspace.Selected = &chosen
				app.openDigest(&chosen)
			})
		}
	case "tokens", "cost":
		a.activityData.cost = cmd == "cost"
	case "quiet", "batch", "office":
		a.startPattern(cmd)
	case "new":
		a.recipientRule("new")
	default:
		if a.showImpact() && s.trialMinutes != 0 {
			for _, minutes := range trialIntervals() {
				if cmd == trialLabel(minutes) {
					s.trialMinutes = minutes
					return
				}
			}
		}
		for i, option := range impactOrders {
			if cmd == option.command {
				a.setImpactOrder(impactOrder(i))
				return
			}
		}
		a.orchBound(cmd, false)
	}
}

func (a *boardApp) liveRules() bool {
	s := &a.orch
	snap := s.snapshot()
	return snap != nil && s.followNow && s.failure == nil && !s.unavailable && snap.writes
}

func (a *boardApp) recipientMenu() {
	target := a.selectedMember()
	if target == nil || a.snapshot() == nil {
		return
	}
	saved := *target
	person := a.snapshot().Roster.Members[saved.Identity]
	if person == nil {
		return
	}
	menu := &boardMenu{title: "Delivery  /  " + singleLine(person.Name)}
	var reviewedPlan string
	add := func(label, cmd string) {
		menu.entries = append(menu.entries, boardMenuEntry{key: fmt.Sprint(len(menu.entries) + 1), label: label, kind: choiceAction, discover: func(app *boardApp) {
			if now := app.selectedMember(); now == nil || *now != saved || app.tab != TabActivity {
				app.say("Selection changed. Choose the recipient again.")
				return
			}
			switch cmd {
			case "edit-delivery":
				if app.liveRules() {
					m := app.orchSelectedMember(app.orch.snapshot())
					if m != nil && m.effective.receiving.source.planID != nil && *m.effective.receiving.source.planID == reviewedPlan {
						app.dispatchCommand(cmd)
						return
					}
				}
				app.say("Delivery changed. Review the current rule again.")
			case "new", "quiet", "batch":
				app.recipientRule(cmd)
			default:
				app.dispatchCommand(cmd)
			}
		}})
	}
	if a.digestPanels().SideShown() && saved.HasRoom {
		add("Routes · Who can send", "Routes")
	}
	add("Why this delivery?", "Why")
	if a.liveRules() {
		if m := a.orchSelectedMember(a.orch.snapshot()); m != nil && !a.digestOff() && m.effective.receiving.source.planID != nil {
			reviewedPlan = *m.effective.receiving.source.planID
			add("Edit current rule  ·  "+a.orch.snapshot().document.planName(reviewedPlan), "edit-delivery")
		}
		add("Quiet 22:00–08:00 urgent only", "quiet")
		add("Batch messages · every 15 min", "batch")
		add("New rule for this agent", "new")
	}
	if saved.HasRoom && a.orch.followNow {
		add("Base delivery mode", "base")
	}
	a.menu = menu
}

func (a *boardApp) resumeRuleDraft() bool {
	if old := a.orch.form; old != nil {
		old.shown = true
		a.say("Resumed your previous rule draft. Check its targets.")
		return true
	}
	return false
}

// Presets only prepare the form. Core still previews the complete mutation,
// and the normal confirmation is the only path that can apply it.
func (a *boardApp) recipientRule(preset string) {
	selected := a.selectedMember()
	if !a.liveRules() || selected == nil {
		a.say("Choose a recipient in the live view.")
		return
	}
	member := a.orchSelectedMember(a.orch.snapshot())
	if member == nil || member.identityID != selected.Identity {
		a.say("Refresh the recipient list before editing.")
		return
	}
	if a.resumeRuleDraft() {
		return
	}
	f := newOrchPlanForm(nil)
	f.values[1] = tui.NewEditor("@" + selected.Identity)
	switch preset {
	case "office":
		f.values[0] = tui.NewEditor("Day shift · " + member.name)
		f.values[2] = tui.NewEditor("daily 09:00 18:00")
		f.values[5] = tui.NewEditor("direct")
		f.state.Focus.Index = 2
	case "quiet":
		f.values[0] = tui.NewEditor("Quiet hours · " + member.name)
		f.values[2] = tui.NewEditor("daily 22:00 08:00")
		f.values[5] = tui.NewEditor("urgent")
		f.state.Focus.Index = 2
	case "batch", "draft-trial":
		minutes := 15
		if preset == "draft-trial" {
			minutes = a.orch.trialMinutes
		}
		f.values[0] = tui.NewEditor("Batch · " + member.name)
		f.values[5] = tui.NewEditor("batch")
		f.values[6] = tui.NewEditor(fmt.Sprint(minutes))
		f.state.Focus.Index = 6
	}
	f.nameTargets(a.orch.snapshot().document.members)
	a.orch.form = f
}

// One geometry calculation paints each action, bounds its hit and leaves
// the remaining cells for the next action.
func (a *boardApp) dispatchChip(b *tui.Buffer, area *tui.Rect, label, cmd string, active bool) {
	text := " " + label + " "
	w := uint16(clistyle.DisplayWidth(text))
	if w > area.Width || area.IsEmpty() {
		return
	}
	r := tui.NewRect(area.X, area.Y, w, 1)
	style := a.role(clistyle.RoleText).Patch(a.look.wash(clistyle.RoleAccent, 6))
	if active {
		style = a.look.focusStyle()
		if !a.activityUsageOpen() {
			a.pulse.activity.tab = r
		}
	}
	if r == a.pointerCue {
		style = a.look.selection().WithModifier(tui.ModifierBold)
	}
	tui.PaintLeft(b, r, tui.StyledLine(text, style))
	a.orch.addHit(r, orchControl{kind: controlDispatch, command: cmd})
	used := min(w+1, area.Width)
	area.X += used
	area.Width -= used
}

func (a *boardApp) paintDispatchNav(b *tui.Buffer, r tui.Rect) {
	pages := a.activityFocusable()
	keys := a.bindings()
	compact := int(r.Width) < len(pages)*11
	wide := r.Width >= 112
	for _, p := range pages {
		label := p.title
		if compact {
			switch label {
			case "Routes":
				label = "Map"
			case "Savings":
				label = "Net"
			}
		}
		if keys[p.key] == nil {
			label = p.key + " " + label
		}
		if snap := a.orch.snapshot(); wide && snap != nil {
			n := 0
			if p.title == "Rules" {
				n = len(snap.planRows)
			} else if p.title == "Jobs" && snap.jobs.listed != nil {
				n = len(snap.jobs.listed.rows)
			}
			if n > 0 {
				label += " " + itoa(n)
			}
		}
		if wide {
			label = " " + label + " "
		}
		a.dispatchChip(b, &r, label, p.title, p.current(&a.orch))
	}
	// Keep the global range reachable from the routing pages without
	// displacing the page keys. Savings uses its own reporting period.
	if a.orch.section != sectionChart && r.Width >= 26 {
		a.dispatchChip(b, &r, "Range  "+a.liveWindowLabel()+" ▾", "range", false)
	}
	if blocked := a.blockedRoutes(); blocked > 0 && r.Width >= 40 {
		label := orchPlural(blocked, "blocked route")
		if keys["X"] == nil {
			label = "X  " + label
		}
		a.dispatchChip(b, &r, label, "restrictions", false)
	}
	if r.Width >= 3 && keys["["] != nil && keys["]"] != nil && uiIs(keys["["], "DeckPrevious") && uiIs(keys["]"], "DeckNext") {
		label := "[ ]"
		if r.Width >= 10 {
			label += " pages"
		}
		tui.PaintRight(b, r, tui.StyledLine(label, a.role(clistyle.RoleAccent)))
	}
}

// blockedRoutes counts the ordered pairs that may not talk now.
func (a *boardApp) blockedRoutes() int {
	snap := a.orch.snapshot()
	if snap == nil || a.orch.failure != nil || a.orch.unavailable || !a.digestPanels().SideShown() {
		return 0
	}
	group := map[string]bool{}
	for _, m := range a.scopedMembers(snap, a.senderScope()) {
		group[m.identityID] = true
	}
	count := 0
	for pair, route := range snap.sending.routes {
		if pair.from != pair.to && group[pair.from] && group[pair.to] && (route.verdict == verdictBlocked || route.verdict == verdictNeedsPerson) {
			count++
		}
	}
	return count
}

func (a *boardApp) paintPolicyClock(b *tui.Buffer, r tui.Rect) {
	if r.IsEmpty() {
		return
	}
	line := takeTop(&r, 1)
	s := &a.orch
	snap := s.snapshot()
	mode, detail, role := "LOADING", "Reading delivery rules…", clistyle.RoleMuted
	switch {
	case s.failure != nil:
		mode, detail, role = "STALE", singleLine(*s.failure), clistyle.RoleBlocked
	case s.unavailable:
		mode, detail, role = "OFFLINE", "Delivery rules unavailable", clistyle.RoleWaiting
	case snap != nil:
		d := snap.document
		mode, role = "LIVE", clistyle.RoleWorking
		if !s.followNow {
			mode, role = "PREVIEW", clistyle.RoleWaiting
		} else if !snap.writes {
			mode, role = "READ ONLY", clistyle.RoleMuted
		}
		at := snap.shortTime(d.atMS)
		if s.followNow && a.nowMS > d.atMS {
			// The rules are read again only when one of them changes; the clock runs on.
			at = time.UnixMilli(int64(a.nowMS)).In(snap.zone).Format("Mon 15:04")
			a.clock.changesEvery(a.nowMS, 0, 60_000)
		}
		detail = at + "  " + d.timeZone
		if a.digestOff() {
			detail = "Digest off  ·  " + detail
		}
		if line.Width >= 90 {
			detail += fmt.Sprintf("    %d rules", len(snap.planRows))
		}
		if s.note != nil {
			detail += "   " + *s.note
		}
	}
	if line.Width >= 50 && (snap != nil || !s.followNow) {
		now := "Now"
		if a.bindings()["0"] == nil {
			now = "0 Now"
		}
		right := tui.NewRect(line.Right()-26, line.Y, 26, 1)
		line.Width -= 27
		a.dispatchChip(b, &right, "‹ Prev", "OrchestrationEarlier", false)
		a.dispatchChip(b, &right, now, "OrchestrationNow", !s.followNow)
		a.dispatchChip(b, &right, "Next ›", "OrchestrationLater", false)
		if line.Width >= 110 && s.section != sectionMatrix {
			tui.PaintRight(b, line, tui.StyledLine("← →  rule change    Alt+← →  hour   ", a.role(clistyle.RoleMuted)))
			line.Width -= 37
		}
	}
	tui.PaintLeft(b, line, tui.LineFromSpans(tui.StyledSpan(" "+mode+"  ", a.role(role).WithModifier(tui.ModifierBold)), tui.StyledSpan(deckCell(detail, int(satSub16(line.Width, uint16(len(mode)+3)))), a.role(clistyle.RoleMuted))))
	if !r.IsEmpty() {
		tui.PaintLeft(b, r, tui.StyledLine(plainRule("", int(r.Width)), a.role(clistyle.RoleDim)))
	}
}

func (a *boardApp) paintDispatchTools(b *tui.Buffer, r tui.Rect) {
	if r.IsEmpty() {
		return
	}
	s := &a.orch
	button := func(title, cmd string) {
		if key, label, ok := strings.Cut(title, " "); ok && (key == "t" || key == "X" || key == "v" || key == "I" || key == "N" || key == "V") && a.bindings()[key] != nil {
			title = label
		}
		a.dispatchChip(b, &r, title, cmd, false)
	}
	switch {
	case s.section == sectionAgents:
		if a.selectedMember() != nil {
			button("Adjust", "recipient")
			if a.liveRules() {
				button("+ Rule", "new")
			}
			button("Why", "Why")
		}
		if a.digestPanels().SideShown() {
			button("Routes", "Routes")
			if s.followNow {
				button("v Hot pairs", "pairs")
			}
			button("Rules", "Rules")
		}
	case s.section == sectionMatrix:
		if s.matrix.heat {
			button("v Permissions", "pairs")
		} else if s.followNow {
			button("v Hot pairs", "pairs")
		}
		button("Find", "find-route")
		from, to := a.matrixSelected()
		if from != nil && from != to && s.matrix.header == matrixHeaderNone {
			button("Actions", "route-options")
			if a.routeTrialAvailable() {
				button("t What if", "route-trial")
			}
		}
		if restricted, held := a.matrixActions(); restricted {
			button("Allow once…", "AllowOnce")
		} else if held {
			button("Release", "ReleaseHeld")
		}
		button("X Restricted", "restrictions")
		button("Squad", "scope")
		if from, to := a.matrixSelected(); from == nil || from == to {
			break
		}
		button("Why", "Why")
		if a.liveRules() && (s.matrix.header != matrixHeaderNone || matrixDecidingPlan(s.snapshot(), from, to, a.digestOff()) != "") {
			button("Edit rule", "OrchestrationEdit")
		}
	case s.onPage(deckRules):
		if s.selectedPlan() != nil {
			button("I Inspect", "inspect")
			button("V Times", "periods")
		}
		if a.liveRules() {
			button("+ Rule", "JobNew")
			if s.selectedPlan() != nil {
				button("Edit", "OrchestrationEdit")
				button("Toggle…", "PlanToggle")
			}
		}
		if s.onEnded {
			button("Ended", "PlanOnly")
		}
	case s.onPage(deckJobs):
		if s.selectedJob() != nil {
			button("Message", "PlanOnly")
		}
		if s.followNow {
			label := "+ Job"
			if snap := s.snapshot(); snap != nil && r.Width >= 65 {
				if member := a.orchSelectedMember(snap); member != nil {
					label += " · " + strings.TrimSpace(deckCell(member.name, 17))
				}
			}
			button(label, "JobNew")
			if a.digestPanels().Shown(DigestList) {
				button("N Pick…", "pick-job")
			}
			if j := s.selectedJob(); j != nil && j.key != nil {
				if j.state != cronJobNoOwner {
					label := "Pause…"
					if j.state == cronJobPaused {
						label = "Resume…"
					}
					button(label, "PlanToggle")
					button("Run now…", "ReleaseHeld")
				}
				button("Edit", "OrchestrationEdit")
			}
		}
	case s.onPage(deckOwner) && s.followNow:
		if doc, err, ok := a.ownerDocument(); ok && err == nil && doc != nil {
			if doc.Owner != nil {
				button("Message", "PlanOnly")
				button("Change owner", "choose-owner")
				if len(a.ownerOpenCards()) > 0 {
					button("Preview…", "AllowOnce")
					button("Dismiss…", "DismissSuggestion")
				}
			} else {
				button("Choose owner", "choose-owner")
			}
		}
	}
	if s.section != sectionAgents && a.digestPanels().Shown(DigestList) {
		button("People", "People")
	}
}

func (a *boardApp) paintRecipients(b *tui.Buffer, r tui.Rect) {
	if r.IsEmpty() {
		return
	}
	rows := a.rows()
	indices := a.activityVisibleRows()
	paintSectionRule(b, takeTop(&r, 1), "Recipients", tui.RawLine(fmt.Sprintf("%d agents", max(0, len(indices)-1))), a.orch.section == sectionAgents, a.look)
	if r.IsEmpty() {
		return
	}
	snap := a.orch.snapshot()
	members := map[string]*orchMember{}
	if snap != nil {
		for i := range snap.document.members {
			m := &snap.document.members[i]
			members[m.identityID] = m
		}
	}
	header := takeTop(&r, 1)
	muted := a.role(clistyle.RoleMuted)
	// Reserve the last cell for the scrollbar at every width.
	width := int(satSub16(r.Width, 2))
	next, source := 0, 0
	if width >= 44 {
		next = 10
	}
	if width >= 62 {
		source = min(24, width-49)
	}
	held := min(6, max(0, width-22))
	receive := min(15, max(0, width-held-next-source-9))
	name := width - held - next - source - receive
	cols := []int{name, receive, held, next, source}
	cell := func(y uint16, i int) tui.Rect {
		x := r.X + 1
		for _, w := range cols[:i] {
			x += uint16(w)
		}
		return tui.NewRect(x, y, uint16(cols[i]), 1)
	}
	put := func(y uint16, i int, text string, style tui.Style) {
		rect := cell(y, i)
		if rect.Width > 0 {
			tui.PaintLeft(b, rect, tui.StyledLine(deckCell(text, int(rect.Width)-1), style))
		}
	}
	for i, label := range []string{"AGENT", "RECEIVES", "HELD", "NEXT", "SET BY"} {
		put(header.Y, i, label, muted)
	}
	if r.IsEmpty() {
		return
	}
	if pos := slices.Index(indices, a.selectedIndex()); pos >= 0 && a.follow {
		a.revealTableRange(PaneRows, pos, pos+1, r)
	}
	a.showTable(b, PaneRows, r, len(indices), func(body tui.Rect, offset int) {
		for y := body.Y; y < body.Bottom() && offset < len(indices); y++ {
			index := indices[offset]
			offset++
			row := rows[index]
			target := row.Target
			stripe := tui.NewRect(body.X, y, body.Width, 1)
			active := a.workspace.Selected != nil && target == *a.workspace.Selected
			who := []string{target.Identity}
			title := singleLine(row.Title)
			label, nextAt, owner := "—", "—", ""
			role := clistyle.RoleDim
			if target.Kind == TargetDigestAll {
				title = "All agents"
				who = a.activityData.projection.ids
				label = "Overview"
				role = clistyle.RoleAccent
				nextAt = ""
			} else if m := members[target.Identity]; m != nil {
				mode, mark, ink := orchReceivingOf(m, a.digestOff())
				label, role = mark+" "+mode, ink
				if a.asciiGlyphs {
					label = mode
				}
				owner = snap.document.sourceLabel(m.effective.receiving.source)
				if a.digestOff() {
					owner = "Digest off"
				}
				if m.nextChangeAtMS != nil {
					nextAt = snap.clockTime(*m.nextChangeAtMS)
				}
			}
			text := a.role(clistyle.RoleText)
			if active {
				fill := a.look.wash(clistyle.RoleAccent, 20)
				if !fill.HasBg {
					fill = a.look.selection()
				}
				b.SetString(body.X, y, strings.Repeat(" ", int(body.Width)), fill)
				b.SetString(body.X, y, "▌", a.role(clistyle.RoleAccent))
				text = text.WithModifier(tui.ModifierBold)
			}
			put(y, 0, title, text)
			put(y, 1, label, a.role(role))
			count := a.activityHeld(who)
			if count != "" {
				put(y, 2, count, a.role(clistyle.RoleWaiting).WithModifier(tui.ModifierBold))
				if target.Kind == TargetMember && held > 0 {
					a.digest.painting = append(a.digest.painting, heldCell{cell(y, 2), stripe, target, title})
				}
			}
			put(y, 3, nextAt, muted)
			put(y, 4, owner, muted)
			if active {
				a.look.tintRow(b, stripe, a.look.wash(clistyle.RoleAccent, 20))
			}
			if plan := a.orch.selectedPlan(); a.orch.onPage(deckRules) && plan != nil {
				if m := members[target.Identity]; m != nil && slices.Contains(m.activePlans, plan.id) {
					b.SetString(body.X, y, "▌", a.role(clistyle.RoleWorking))
				}
			}
			a.hits = append(a.hits, boardHit{area: stripe, kind: hitRow, row: index, target: target})
		}
	})
}

// Summarize only the identities in the visible roster, never the first
// sender left over from a route inspection.
func (a *boardApp) deliveryOverview(s *orchSnapshot, width int) (string, []cardRow) {
	type tally struct {
		name  string
		count int
		ink   clistyle.Role
	}
	groups := []tally{}
	ids := a.activityData.projection.ids
	totals := 0
	var change *uint64
	for i := range s.document.members {
		member := &s.document.members[i]
		if a.digestPanels().Shown(DigestList) && !slices.Contains(ids, member.identityID) {
			continue
		}
		totals++
		mode, _, ink := orchReceivingOf(member, a.digestOff())
		n := slices.IndexFunc(groups, func(d tally) bool { return d.name == mode })
		if n < 0 {
			n = len(groups)
			groups = append(groups, tally{name: mode, ink: ink})
		}
		groups[n].count++
		if t := member.nextChangeAtMS; t != nil && (change == nil || *t < *change) {
			change = t
		}
	}
	slices.SortStableFunc(groups, func(x, y tally) int { return y.count - x.count })
	var lines []cardRow
	if change != nil {
		lines = append(lines, labelledRow("Next", cardSpan{s.shortTime(*change), clistyle.RoleAccent, true}))
	}
	if totals == 0 {
		return "Delivery", []cardRow{plainRow("No matching recipients in this report.", clistyle.RoleMuted)}
	}
	for _, g := range groups {
		bars, meaning := min(26, max(1, width-23)), ""
		if width >= 86 {
			bars, meaning = 16, deliveryMeaning(g.name)
		}
		on := max(1, (bars*g.count+totals/2)/totals)
		glyph := cardGlyph{ascii: a.asciiGlyphs}
		lines = append(lines, cardRow{spans: []cardSpan{{deckCell(g.name, 15) + " ", g.ink, true}, {strings.Repeat(glyph.pick("━", "="), on), g.ink, false}, {strings.Repeat(glyph.pick("─", "-"), bars-on), clistyle.RoleDim, false}, {fmt.Sprintf("  %-4d", g.count), clistyle.RoleText, true}, {meaning, clistyle.RoleMuted, false}}})
	}
	return fmt.Sprintf("How messages arrive  /  %d agents", totals), lines
}
