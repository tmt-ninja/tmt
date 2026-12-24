package ops

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Measure deliveries from the same observation as the rules. A failed
// or missing route read must never look like zero restricted senders.
func (a *boardApp) paintRoutingMetrics(b *tui.Buffer, r tui.Rect) {
	compact := r.Height == 1
	if r.Width < 38 || !compact && (r.Height < 5 || r.Width < 84) {
		return
	}
	snap := a.orch.snapshot()
	if snap == nil || a.orch.failure != nil || a.orch.unavailable {
		if !compact {
			message := "Reading rules and routes…"
			if a.orch.failure != nil || a.orch.unavailable {
				message = "Rules unavailable · check the connection to Core."
			}
			if !a.orch.followNow {
				message = "Reading the schedule for the selected time…"
			}
			a.deckText(b, r, "  "+message, clistyle.RoleMuted)
		}
		return
	}
	doc := snap.document
	type tile struct {
		label, value, detail, page string
		role                       clistyle.Role
		part, total                int
	}
	var tiles []tile
	ids := map[string]bool{}
	for _, id := range a.activityData.projection.ids {
		ids[id] = true
	}
	direct, seen := 0, 0
	off := a.digestOff()
	for i := range doc.members {
		m := &doc.members[i]
		if !ids[m.identityID] && a.digestPanels().Shown(DigestList) {
			continue
		}
		seen++
		if mode, _, _ := orchReceivingOf(m, off); mode == "direct" {
			direct++
		}
	}
	if !compact && a.digestPanels().Shown(DigestList) {
		tiles = append(tiles, tile{"RECIPIENTS", fmt.Sprint(seen), fmt.Sprintf("%d direct delivery", direct), "People", clistyle.RoleWorking, direct, seen})
	}
	if a.digestPanels().SideShown() {
		scope := a.senderScope()
		group := a.scopedMembers(snap, scope)
		restricted, ask, count := 0, 0, 0
		participants := make(map[string]bool, len(group))
		for _, m := range group {
			participants[m.identityID] = true
		}
		for pair, route := range snap.sending.routes {
			if pair.from == pair.to || !participants[pair.from] || !participants[pair.to] {
				continue
			}
			count++
			switch route.verdict {
			case verdictBlocked:
				restricted++
			case verdictNeedsPerson:
				ask++
			}
		}
		badge := "ROUTES"
		if scope != nil {
			badge += " / " + singleLine(scope.title)
		}
		routes := tile{badge, fmt.Sprintf("%d blocked", restricted), fmt.Sprintf("%d ask · %d paths", ask, count), "Routes", clistyle.RoleWaiting, restricted + ask, count}
		if snap.sending.routes == nil {
			routes.value = "—"
			routes.detail = "Not reported"
		} else if count < len(group)*(len(group)-1) {
			routes.detail = fmt.Sprintf("%d ask · partial", ask)
		}
		if compact {
			if snap.sending.routes == nil {
				routes.value = "No route data"
			} else if count < len(group)*(len(group)-1) {
				routes.value = "≥" + routes.value
			}
		}
		if restricted+ask > 0 {
			routes.page = "restrictions"
			if ask > 0 && restricted == 0 {
				routes.value = strings.Replace(routes.value, "0 blocked", fmt.Sprintf("%d ask", ask), 1)
			}
			if a.bindings()["X"] == nil {
				routes.value = "X " + routes.value
			}
		}
		tiles = append(tiles, routes)
		if a.orch.followNow {
			activity := tile{"HOT PAIRS / 1h", "—", "No report", "pairs", clistyle.RoleAccent, 0, 0}
			if snap.sending.talksRead {
				group, pairs, _ := a.hotPairs()
				var talks uint64
				for _, pair := range pairs {
					talks += pair.talk.count
				}
				activity.value = fmt.Sprintf("%d talks", talks)
				activity.detail = "No recent talks"
				if len(pairs) > 0 {
					hottest := pairs[0]
					activity.detail = group[hottest.left].name + " ↔ " + group[hottest.right].name
					activity.total = len(pairs)
					for _, pair := range pairs {
						if pair.talk.held {
							activity.part++
						}
					}
					if activity.part > 0 {
						activity.role = clistyle.RoleWaiting
						activity.value += fmt.Sprintf(" · %d held", activity.part)
					} else {
						activity.part, activity.total = 0, 0
					}
				}
				if snap.sending.talksTruncated {
					activity.value = "≥" + activity.value
					activity.detail = "Partial report"
				}
				if compact {
					prefix := ""
					if a.bindings()["v"] == nil {
						prefix = "v "
					}
					activity.value = prefix + strings.Split(activity.value, " · ")[0] + " / 1h"
				}
			} else if compact {
				activity.value = "No talk data"
			}
			tiles = append(tiles, activity)
		}
		if !compact {
			active := 0
			for _, plan := range snap.planRows {
				if plan.enabled && slices.ContainsFunc(doc.timeline, func(i orchInterval) bool {
					return i.startMS <= doc.atMS && doc.atMS < i.endMS && slices.Contains(i.planIDs, plan.id)
				}) {
					active++
				}
			}
			tiles = append(tiles, tile{"RULES", fmt.Sprintf("%d active", active), fmt.Sprintf("%d configured", len(snap.planRows)), "Rules", clistyle.RoleAccent, active, len(snap.planRows)})
			if !snap.jobs.unavailable {
				jobs := tile{"JOBS", "—", "Not reported", "Jobs", clistyle.RoleLink, 0, 0}
				if j := snap.jobs.listed; j != nil && snap.jobs.failed == "" {
					jobs.total = len(j.rows)
					jobs.detail = "No next run"
					var next *uint64
					for _, row := range j.rows {
						if row.state != cronJobReady {
							continue
						}
						jobs.part++
						if n := row.nextMS(); n != nil && (next == nil || *n < *next) {
							next = n
						}
					}
					jobs.value = fmt.Sprintf("%d ready", jobs.part)
					if a.cron.idle() && jobs.part > 0 {
						jobs.value, jobs.role = fmt.Sprintf("%d waiting", jobs.part), clistyle.RoleWaiting
					}
					if a.cron.idle() && jobs.part > 0 {
						jobs.detail = capitalize(a.cron.idleText(a.nowMS, &a.clock))
					} else if next != nil {
						jobs.detail = "Next " + snap.shortTime(*next)
					}
					if jobs.total > 0 && next == nil {
						jobs.detail = a.jobNote(j)
					}
				}
				tiles = append(tiles, jobs)
			}
		}
	}
	if a.digestPanels().Shown(DigestChart) && a.digestPanels().Shown(DigestList) {
		report := a.activitySavings(a.activityData.projection.ids)
		value := activitySaved(report, SavingsTokens) + " TOK"
		info := "No estimate"
		if report.included > 0 {
			info = fmt.Sprintf("%d/%d agents", report.included, report.total)
		}
		if report.cost.value != nil {
			info = activitySaved(report, SavingsCost) + " list price"
		}
		if compact {
			value = activitySaved(report, SavingsTokens) + " TOK · " + a.reportWindow().label()
			if report.tokens == nil {
				value = "No estimate"
			} else if r.Width >= 66 {
				value = activitySaved(report, SavingsTokens) + " TOK saved · " + a.reportWindow().label()
			}
		}
		saved := tile{"SAVED / " + a.reportWindow().label(), value, info, "Savings", clistyle.RoleWorking, report.included, report.total}
		if obs, ok := a.labels.settledReport(a.reportWindow()).counts(a.activityData.projection.ids); ok && obs.measured > 0 && !compact {
			saved.label = "DIGEST / " + a.reportWindow().label()
			saved.value, saved.role = obs.wakeLabel()
			saved.detail = value
			if report.cost.value != nil {
				saved.detail += " · " + activitySaved(report, SavingsCost)
			}
			if report.tokens == nil {
				saved.detail = fmt.Sprintf("%d messages → %d", obs.messages, obs.batches)
			}
			saved.part, saved.total = int(obs.measured), int(obs.batches)
		}
		tiles = append(tiles, saved)
	}
	if compact && len(tiles) > 0 {
		b.SetString(r.X, r.Y, strings.Repeat(" ", int(r.Width)), tui.NewStyle())
		x := r.X
		for i, t := range tiles {
			w := (r.Right() - x) / uint16(len(tiles)-i)
			if i == 0 && len(tiles) == 3 && w > 12 {
				w -= 4
			}
			if i == 1 && len(tiles) == 3 && w > 16 {
				w -= 2
			}
			rect := tui.NewRect(x, r.Y, w-1, 1)
			style := a.role(t.role).Patch(a.look.wash(t.role, 8))
			if rect == a.pointerCue {
				style = a.look.focusStyle()
			}
			b.SetString(x, r.Y, deckCell(" "+t.value, int(rect.Width)), style)
			a.orch.addHit(rect, orchControl{kind: controlDispatch, command: t.page})
			x += w
		}
		return
	}
	for i, t := range tiles {
		x := r.X + uint16(i*int(r.Width)/len(tiles))
		w := r.X + uint16((i+1)*int(r.Width)/len(tiles)) - x - 1
		rect := tui.NewRect(x, r.Y, w, 4)
		ink := a.role(t.role)
		mix := 7
		if rect == a.pointerCue {
			mix = 19
		}
		bg := a.look.wash(t.role, mix)
		for j, v := range []string{t.label, t.value, t.detail} {
			style := a.role(clistyle.RoleMuted)
			if j == 1 {
				style = ink.WithModifier(tui.ModifierBold)
			}
			b.SetString(x, r.Y+uint16(j), deckCell("  "+v, int(w)), style.Patch(bg))
		}
		lit := 0
		if t.total > 0 && t.part > 0 {
			lit = min(int(w), max(1, t.part*int(w)/t.total))
		}
		glyph := cardGlyph{ascii: a.asciiGlyphs}
		b.SetString(x, r.Y+3, strings.Repeat(glyph.pick("━", "="), lit), ink)
		b.SetString(x+uint16(lit), r.Y+3, strings.Repeat(glyph.pick("─", "-"), int(w)-lit), a.role(clistyle.RoleDim))
		a.orch.addHit(rect, orchControl{kind: controlDispatch, command: t.page})
	}
}

func (a *boardApp) allRouteScope() *orchScopeChoice {
	title := "All squads"
	if len(a.workspace.Visibility.Scope) > 0 {
		title = "Visible squads"
	}
	return &orchScopeChoice{orchMatrixScope{all: true}, title}
}

func (a *boardApp) senderScope() *orchScopeChoice {
	if a.orch.section != sectionMatrix {
		if selected := a.selectedMember(); selected != nil && selected.HasRoom {
			if squad := a.rosterSquad(selected.Room); squad != nil {
				return &orchScopeChoice{orchMatrixScope{room: selected.Room}, squad.Name}
			}
		}
		return a.allRouteScope()
	}
	return a.matrixScope()
}

// The route lens shows both directions. Clicking a cell lands on its
// exact ordered pair in Routes. It cannot grant or revoke permission.
func (a *boardApp) paintSenderList(b *tui.Buffer, r tui.Rect) {
	s := a.orch.snapshot()
	if r.Height < 5 || r.Width < 36 || s == nil || s.sending.routes == nil {
		return
	}
	scope := a.senderScope()
	group := a.scopedMembers(s, scope)
	if len(group) < 2 {
		return
	}
	var target *orchMember
	if a.orch.section == sectionMatrix {
		_, target = a.matrixSelected()
	} else if a.selectedMember() != nil {
		target = a.orchSelectedMember(s)
	}
	id := slices.IndexFunc(group, func(m *orchMember) bool { return target != nil && m.identityID == target.identityID })
	title := "Sender policies"
	if id >= 0 {
		title = "Routes  /  " + singleLine(target.name)
	}
	sub := "All"
	if scope != nil {
		sub = singleLine(scope.title)
	}
	paintSectionRule(b, takeTop(&r, 1), title, tui.RawLine(sub), false, a.look)
	column := func(i int, y uint16) tui.Rect {
		w := min(uint16(20), r.Width*3/10)
		if i == 0 {
			return tui.NewRect(r.X+1, y, r.Width-w*2-1, 1)
		}
		return tui.NewRect(r.Right()-uint16(3-i)*w, y, w, 1)
	}
	headings := [...]string{"AGENT", "SENDING", "RECEIVES"}
	if id >= 0 {
		headings = [...]string{"AGENT", "INCOMING", "OUTGOING"}
	}
	for i, v := range headings {
		a.deckText(b, column(i, r.Y), v, clistyle.RoleMuted)
	}
	takeTop(&r, 1)
	order := []int{}
	for i := range group {
		if i != id {
			order = append(order, i)
		}
	}
	rank := func(i int) int {
		if id >= 0 {
			if p := s.sending.route(group[i].identityID, group[id].identityID); p != nil {
				switch p.verdict {
				case verdictBlocked:
					return 0
				case verdictNeedsPerson:
					return 1
				}
			}
		}
		return 2
	}
	slices.SortStableFunc(order, func(i, j int) int { return rank(i) - rank(j) })
	n := min(len(order), int(r.Height))
	if n < len(order) {
		n--
	}
	for j, i := range order[:n] {
		y := r.Y + uint16(j)
		m := group[i]
		a.deckText(b, column(0, y), singleLine(m.name), clistyle.RoleText)
		if id < 0 {
			label, _, color := orchReceivingOf(m, a.digestOff())
			a.deckText(b, column(1, y), sendingWord(m.effective.sending.value), clistyle.RoleMuted)
			a.deckText(b, column(2, y), label, color)
			continue
		}
		for k, pair := range [][2]int{{i, id}, {id, i}} {
			x, z := pair[0], pair[1]
			from, to := group[x].identityID, group[z].identityID
			text, color := routeVerdict(s, from, to)
			rect := column(k+1, y)
			a.deckText(b, rect, text, color)
			if rect == a.pointerCue || a.orch.section == sectionMatrix && a.orch.selected != nil && *a.orch.selected == from && a.orch.target != nil && *a.orch.target == to {
				a.look.tintRow(b, rect, a.look.selection())
			}
			a.orch.addHit(rect, orchControl{kind: controlInspectRoute, row: x, col: z, command: from + "/" + to})
		}
	}
	if n < len(order) {
		a.deckText(b, deckLine(r, r.Y+uint16(n)), fmt.Sprintf(" +%d more in Routes", len(order)-n), clistyle.RoleDim)
	}
}

// A time jump asks Core for a simulation. Nothing here modifies policy.
func (s *orchState) previewTime(at uint64) {
	if s.snapshot() == nil || at > orchSafeInteger {
		return
	}
	s.note, s.edge = nil, nil
	s.query.atMS, s.followNow = at, false
	s.matrix.heat = false
}

func (a *boardApp) paintShiftPreview(b *tui.Buffer, r tui.Rect) {
	snap := a.orch.snapshot()
	if r.Height < 5 || r.Width < 38 || snap == nil {
		return
	}
	doc := snap.document
	zone, err := time.LoadLocation(doc.timeZone)
	if err != nil {
		return
	}
	at := time.UnixMilli(int64(doc.atMS)).In(zone)
	start := at.Add(-time.Duration(at.Minute()) * time.Minute).Truncate(time.Minute)
	hour := uint64(time.Hour / time.Millisecond)
	bounds := doc.rangeBounds
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	note := "Alt+← →   1h"
	if r.Width >= 64 {
		note = "Click an hour to preview   ·   " + note
	}
	paintSectionRule(b, takeTop(&r, 1), "Shift preview", tui.RawLine(note), false, a.look)
	// Use absolute instants, not wall-clock arithmetic across DST changes.
	slots := min(24, int(r.Width-2)/5)
	for i := range slots {
		t := start.Add(time.Duration(i-slots/4) * time.Hour)
		if t.UnixMilli() < 0 {
			continue
		}
		ms := uint64(t.UnixMilli())
		x := r.X + 1 + uint16(i*int(r.Width-2)/slots)
		w := r.X + 1 + uint16((i+1)*int(r.Width-2)/slots) - x
		rect := tui.NewRect(x, r.Y, w, 2)
		now := ms <= doc.atMS && doc.atMS < ms+hour
		style := a.role(clistyle.RoleMuted)
		if t.Hour() == 0 {
			style = a.role(clistyle.RoleLink)
		}
		if now || rect == a.pointerCue {
			style = a.look.focusStyle()
		}
		label := t.Format("15h")
		if w >= 7 {
			label = t.Format("15:04")
		}
		b.SetString(x, r.Y, deckCell(" "+label, int(w)), style)
		tick, role := glyph.pick("·", "."), clistyle.RoleDim
		if ms+hour/2 >= bounds.startMS && ms+hour/2 < bounds.endMS {
			tick = glyph.pick("─", "-")
			for _, slot := range doc.timeline {
				if slot.startMS <= ms+hour/2 && ms+hour/2 < slot.endMS && len(slot.planIDs) > 0 {
					tick, role = glyph.pick("━", "="), clistyle.RoleAccent
					break
				}
			}
		}
		if now {
			tick, role = glyph.pick("▰", "="), clistyle.RoleWorking
		}
		b.SetString(x, r.Y+1, strings.Repeat(tick, int(w)-1), a.role(role))
		a.orch.addHit(rect, orchControl{kind: controlPreviewTime, instant: ms})
	}
	takeTop(&r, 2)
	legend := "  ━ rule active    ─ base    · outside report"
	if a.asciiGlyphs {
		legend = "  = active    - base    . outside report"
	}
	a.deckText(b, takeTop(&r, 1), legend, clistyle.RoleMuted)
	type item struct {
		ms          uint64
		kind, label string
		role        clistyle.Role
	}
	var events []item
	counts := map[uint64][]string{}
	for _, m := range doc.members {
		if ms := m.nextChangeAtMS; ms != nil && *ms > doc.atMS {
			counts[*ms] = append(counts[*ms], singleLine(m.name))
		}
	}
	for ms, names := range counts {
		slices.Sort(names)
		events = append(events, item{ms, orchPlural(len(names), "change"), strings.Join(names, ", "), clistyle.RoleAccent})
	}
	if jobs := snap.jobs.listed; jobs != nil && snap.jobs.failed == "" {
		for _, j := range jobs.rows {
			if ms := j.nextMS(); ms != nil && *ms > doc.atMS && j.state == cronJobReady {
				events = append(events, item{*ms, "Job", singleLine(j.name()), clistyle.RoleLink})
			}
		}
	}
	slices.SortStableFunc(events, func(x, y item) int {
		if x.ms < y.ms {
			return -1
		}
		if x.ms > y.ms {
			return 1
		}
		return 0
	})
	if len(events) == 0 {
		a.deckText(b, takeTop(&r, 1), "  No upcoming changes reported.", clistyle.RoleMuted)
	}
	for _, ev := range events {
		if r.Height == 0 {
			break
		}
		rect := takeTop(&r, 1)
		clock := time.UnixMilli(int64(ev.ms)).In(zone).Format("Mon 15:04")
		if ev.ms-doc.atMS >= 7*24*hour {
			clock = time.UnixMilli(int64(ev.ms)).In(zone).Format("02 Jan 15:04")
		}
		tui.PaintLeft(b, rect, tui.LineFromSpans(tui.StyledSpan("  "+deckCell(clock, 13), a.role(clistyle.RoleText)), tui.StyledSpan(deckCell(ev.kind, 12), a.role(ev.role)), tui.StyledSpan(deckCell(ev.label, int(rect.Width)-27), a.role(clistyle.RoleMuted))))
		if a.pointerCue == rect {
			a.look.tintRow(b, rect, a.look.selection())
		}
		a.orch.addHit(rect, orchControl{kind: controlPreviewTime, instant: ev.ms})
	}
}

var shiftPatterns = [...]struct {
	key, id, title, when, effect string
	role                         clistyle.Role
}{
	{"Q", "quiet", "Quiet hours", "22:00 – 08:00", "Urgent only", clistyle.RoleLink},
	{"B", "batch", "Batch", "Every 15 min", "Group deliveries", clistyle.RoleAccent},
	{"D", "office", "Day shift", "09:00 – 18:00", "Direct delivery", clistyle.RoleWorking},
}

// All agents is a summary, never an implicit write target.
func (a *boardApp) startPattern(pattern string) {
	if !a.liveRules() {
		return
	}
	if a.selectedMember() != nil {
		a.recipientRule(pattern)
		return
	}
	menu := &boardMenu{title: "New rule  /  Choose recipient"}
	rows := a.rows()
	for _, i := range a.activityVisibleRows() {
		row := rows[i]
		if row.Target.Kind != TargetMember {
			continue
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: singleLine(row.Title), kind: choiceAction, discover: func(app *boardApp) {
			if app.liveRules() && app.selectRecipient(row.Target) {
				app.recipientRule(pattern)
			} else {
				app.say("Recipient unavailable. Refresh the roster.")
			}
		}})
	}
	if len(menu.entries) > 0 {
		a.menu = menu
	} else {
		a.say("No available recipient.")
	}
}

func (a *boardApp) paintPatterns(b *tui.Buffer, r tui.Rect) {
	if r.IsEmpty() {
		return
	}
	title := "New rule"
	if a.selectedMember() != nil {
		if m := a.orchSelectedMember(a.orch.snapshot()); m != nil {
			title += "  /  " + singleLine(m.name)
		}
	}
	paintSectionRule(b, takeTop(&r, 1), title, tui.RawLine("Preview before save"), false, a.look)
	wide := r.Width >= 82
	for i, p := range shiftPatterns {
		key := p.key + "  "
		if a.bindings()[p.key] != nil {
			key = ""
		}
		rect := tui.NewRect(r.X+1, r.Y+uint16(i), r.Width-2, 1)
		if wide {
			x := r.X + 1 + uint16(i*int(r.Width-1)/3)
			rect = tui.NewRect(x, r.Y+1, r.X+uint16((i+1)*int(r.Width-1)/3)-x, 4)
		}
		mix := 9
		if rect == a.pointerCue {
			mix = 22
		}
		bg := a.look.wash(p.role, mix)
		labels := []string{key + p.title, p.when, p.effect, ""}
		if !wide {
			labels = []string{deckCell(key+p.title, 18) + " " + p.when}
		}
		for j, v := range labels {
			style := a.role(clistyle.RoleText)
			if j == 0 {
				style = a.role(p.role).WithModifier(tui.ModifierBold)
			} else if j == 2 {
				style = a.role(clistyle.RoleMuted)
			}
			b.SetString(rect.X, rect.Y+uint16(j), deckCell("  "+v, int(rect.Width)), style.Patch(bg))
		}
		if wide {
			for x := range int(rect.Width) - 4 {
				h := x * 24 / (int(rect.Width) - 4)
				active := p.id == "quiet" && (h >= 22 || h < 8) || p.id == "office" && h >= 9 && h < 18 || p.id == "batch" && x%2 == 0
				symbol, role := "─", clistyle.RoleDim
				if active {
					symbol, role = "━", p.role
				}
				if a.asciiGlyphs {
					symbol = "-"
					if active {
						symbol = "="
					}
				}
				b.SetString(rect.X+2+uint16(x), rect.Y+3, symbol, a.role(role).Patch(bg))
			}
		}
		a.orch.addHit(rect, orchControl{kind: controlDispatch, command: p.id})
	}
}
