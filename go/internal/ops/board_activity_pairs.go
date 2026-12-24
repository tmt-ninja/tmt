package ops

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// A talks row has one counter shared by two directions. Preserve both
// endpoint identities so re-ordering by volume never retargets an action.
type activityPair struct {
	talk        *orchTalkPair
	left, right int
}

func (a *boardApp) hotPairs() ([]*orchMember, []activityPair, int) {
	s := a.orch.snapshot()
	if s == nil || !a.orch.followNow || !s.sending.talksRead || a.orch.failure != nil || a.orch.unavailable {
		return nil, nil, -1
	}
	group := a.scopedMembers(s, a.senderScope())
	positions := make(map[string]int, len(group))
	for i, m := range group {
		positions[m.identityID] = i
	}
	var pairs []activityPair
	for i := range s.sending.talks {
		t := &s.sending.talks[i]
		l, x := positions[t.ids.from]
		r, y := positions[t.ids.to]
		if !x || !y || l == r || t.count == 0 && !t.held {
			continue
		}
		if group[l].name > group[r].name {
			l, r = r, l
		}
		pairs = append(pairs, activityPair{t, l, r})
	}
	slices.SortStableFunc(pairs, func(x, y activityPair) int {
		return cmp.Or(cmp.Compare(y.talk.count, x.talk.count), cmp.Compare(group[x.left].name, group[y.left].name), cmp.Compare(group[x.right].name, group[y.right].name))
	})
	index := -1
	if a.orch.selected != nil && a.orch.target != nil {
		sel, dst := *a.orch.selected, *a.orch.target
		index = slices.IndexFunc(pairs, func(pair activityPair) bool {
			t := pair.talk.ids
			return sel == t.from && dst == t.to || sel == t.to && dst == t.from
		})
	}
	return group, pairs, index
}

func (a *boardApp) togglePairs() {
	s := &a.orch
	if s.section == sectionMatrix && s.matrix.heat {
		s.matrix.heat = false
		return
	}
	if !s.followNow {
		a.say("Press 0 to see recent talks at the current time.")
		return
	}
	if s.section != sectionMatrix {
		a.focusActivity(sectionMatrix)
	}
	if s.section != sectionMatrix {
		return
	}
	s.matrix.heat = true
	s.matrix.header = matrixHeaderNone
	a.movePair("")
}

func (a *boardApp) movePair(action string) {
	group, pairs, at := a.hotPairs()
	if len(pairs) == 0 {
		return
	}
	before := at
	at = max(0, at)
	switch action {
	case "Next":
		at = min(at+1, len(pairs)-1)
	case "Previous":
		at = max(0, at-1)
	case "First":
		at = 0
	case "Last":
		at = len(pairs) - 1
	}
	row, col := pairs[at].left, pairs[at].right
	if action == "Fold" || action != "Expand" && at == before && a.orch.selected != nil && *a.orch.selected == group[col].identityID {
		row, col = col, row
	}
	a.matrixSelect(row, col, matrixHeaderNone)
}

// paintNoPairs says why a squad's talks are empty: only talks between its own
// agents count here. everyone is the text for a view of all agents.
func (a *boardApp) paintNoPairs(b *tui.Buffer, r tui.Rect, what, everyone string) {
	scope := a.senderScope()
	if scope == nil || scope.scope.room == "" {
		a.deckText(b, r, "  "+everyone, clistyle.RoleMuted)
		return
	}
	a.deckText(b, takeTop(&r, 1), "  "+what+" between agents of "+singleLine(scope.title)+" in the last hour.", clistyle.RoleMuted)
	a.deckText(b, r, "  Talks with people or other squads are left out.", clistyle.RoleMuted)
}

func (a *boardApp) paintHotPairs(b *tui.Buffer, r tui.Rect, focused bool) {
	if r.Height < 2 || r.Width < 32 {
		return
	}
	snap := a.orch.snapshot()
	title := "Hot pairs"
	if scope := a.senderScope(); scope != nil {
		title += "  /  " + singleLine(scope.title)
	}
	note := "1h · both ways"
	if snap != nil && snap.sending.talksTruncated {
		note += " · partial"
	}
	if !focused && r.Width >= 64 && a.bindings()["v"] == nil {
		note += "    v expand"
	}
	head := takeTop(&r, 1)
	paintSectionRule(b, head, title, tui.RawLine(note), focused, a.look)
	a.orch.addHit(head, orchControl{kind: controlDispatch, command: "pairs"})
	if snap == nil || !a.orch.followNow || a.orch.failure != nil || a.orch.unavailable || !snap.sending.talksRead {
		a.deckText(b, r, "  Talk counts unavailable.", clistyle.RoleMuted)
		return
	}
	group, pairs, selected := a.hotPairs()
	if len(pairs) == 0 {
		hint := ""
		if focused {
			hint = "  / switch squad"
		}
		a.paintNoPairs(b, r, "No talks or holds", "No talks or holds reported in this group."+hint)
		return
	}
	if !focused {
		selected = -1
	}
	if selected < 0 && focused {
		a.deckText(b, takeTop(&r, 1), "  Choose a pair with ↑↓", clistyle.RoleMuted)
	}
	size := int(r.Width)
	capWidth := 8
	if size >= 80 {
		capWidth = 15
	}
	modes := 0
	if size >= 90 {
		modes = 20
	}
	// Reserve all fixed tracks before sharing the rest between the
	// names and the bar. At the two detail breakpoints this can shrink.
	room := size - capWidth - modes - 14
	name := min(28, room/3)
	bar := min(42, room-2*name)
	glyph := cardGlyph{ascii: a.asciiGlyphs}
	if r.Height >= 3 && size >= 52 {
		legend := "  " + deckCell("AGENT A", name) + "   " + deckCell("AGENT B", name) + "  " + deckCell("TALKS / 1h", bar+7) + deckCell("LIMIT", capWidth)
		if modes > 0 {
			legend += "A → B     B → A"
		}
		a.deckText(b, takeTop(&r, 1), legend, clistyle.RoleMuted)
	}
	count := int(r.Height)
	if count == 0 {
		return
	}
	first := max(0, min(selected-count/2, len(pairs)-count))
	for i := first; i < len(pairs) && r.Height > 0; i++ {
		rect := takeTop(&r, 1)
		p := pairs[i]
		m, n := group[p.left], group[p.right]
		left, right := p.left, p.right
		picked := i == selected
		reverse := picked && a.orch.selected != nil && *a.orch.selected == n.identityID
		if reverse {
			left, right = right, left
		}
		join := glyph.pick(" ↔ ", " = ")
		if picked {
			if reverse {
				join = glyph.pick(" ← ", " < ")
			} else {
				join = glyph.pick(" → ", " > ")
			}
		}
		color := clistyle.RoleAccent
		if p.talk.held {
			color = clistyle.RoleWaiting
		}
		count := p.talk.count
		fill := 0
		if count > 0 {
			fill = max(1, min(bar, int(float64(count)/float64(pairs[0].talk.count)*float64(bar)+0.5)))
		}
		limit := "—"
		if p.talk.limit != nil {
			limit = fmt.Sprintf("%d/h", *p.talk.limit)
		}
		if p.talk.held {
			if capWidth >= 15 {
				limit += " held"
			} else {
				limit = "held"
			}
		}
		spans := []tui.Span{}
		text := func(v string, ink clistyle.Role) { spans = append(spans, tui.StyledSpan(v, a.role(ink))) }
		tick := "  "
		if picked {
			tick = glyph.pick("▌ ", "> ")
		}
		text(tick, clistyle.RoleAccent)
		text(deckCell(m.name, name), clistyle.RoleText)
		text(join, color)
		text(deckCell(n.name, name), clistyle.RoleText)
		text("  "+strings.Repeat(glyph.pick("━", "="), fill), color)
		text(strings.Repeat(glyph.pick("─", "-"), bar-fill), clistyle.RoleDim)
		text(fmt.Sprintf("%5d  ", count), color)
		text(deckCell(limit, capWidth), color)
		if modes > 0 {
			for _, p := range [][2]*orchMember{{m, n}, {n, m}} {
				verdict, ink := routeVerdict(snap, p[0].identityID, p[1].identityID)
				if mark, tail, found := strings.Cut(verdict, " "); found && mark != "" {
					verdict = tail
				}
				text(deckCell(verdict, 10), ink)
			}
		}
		tui.PaintLeft(b, rect, tui.LineFromSpans(ellipsizedSpans(spans, int(rect.Width))...))
		if picked || a.pointerCue == rect {
			a.look.tintRow(b, rect, a.look.selection())
		}
		a.orch.addHit(rect, orchControl{kind: controlInspectRoute, row: left, col: right, command: group[left].identityID + "/" + group[right].identityID})
	}
}

// The grid describes an ordered route. A delivery rule, unlike a temporary
// exception, applies to a whole identity. Label the difference before editing.
func (a *boardApp) routeOptions() {
	from, to := a.matrixSelected()
	if from == nil || from == to {
		a.say("Select two different agents.")
		return
	}
	if a.orch.matrix.header != matrixHeaderNone {
		a.matrixEdit()
		return
	}
	source, recipient := from.identityID, to.identityID
	x, y := singleLine(from.name), singleLine(to.name)
	menu := &boardMenu{title: x + " → " + y}
	add := func(label string, run func(*boardApp)) {
		menu.entries = append(menu.entries, boardMenuEntry{key: fmt.Sprint(len(menu.entries) + 1), label: label, kind: choiceAction, discover: func(app *boardApp) {
			current, dest := app.matrixSelected()
			if app.tab != TabActivity || app.orch.section != sectionMatrix || app.orch.matrix.header != matrixHeaderNone || current == nil || current.identityID != source || dest.identityID != recipient {
				app.say("The selected route changed. Inspect it again.")
				return
			}
			run(app)
		}})
	}
	add("Why this route?", (*boardApp).openOrchWhy)
	add("Reverse  ·  "+y+" → "+x, func(app *boardApp) {
		app.orch.selected, app.orch.target = ptr(recipient), ptr(source)
	})
	if restricted, held := a.matrixActions(); held {
		add("Release held messages  ·  both ways", func(app *boardApp) { app.orchRequest("ReleaseHeld") })
	} else if restricted {
		add("Allow temporarily  ·  this direction", (*boardApp).matrixAllow)
	}
	if a.liveRules() {
		snap := a.orch.snapshot()
		if id := matrixDecidingPlan(snap, from, to, a.digestOff()); id != "" {
			add("Edit shared rule  ·  "+snap.document.planName(id), func(app *boardApp) {
				x, y := app.matrixSelected()
				if !app.liveRules() || matrixDecidingPlan(app.orch.snapshot(), x, y, app.digestOff()) != id {
					app.say("The deciding rule changed. Inspect it again.")
					return
				}
				app.matrixEdit()
			})
		}
		add("New receiving rule  ·  "+y, func(app *boardApp) {
			_, recipient := app.matrixSelected()
			app.memberRule(recipient, 5)
		})
		add("New sending rule  ·  "+x, func(app *boardApp) {
			sender, _ := app.matrixSelected()
			app.memberRule(sender, 7)
		})
	}
	a.menu = menu
}

func (a *boardApp) memberRule(member *orchMember, field int) {
	if !a.liveRules() {
		a.say("Return to Now before adding a rule.")
		return
	}
	if a.resumeRuleDraft() {
		return
	}
	f := newOrchPlanForm(nil)
	f.values[0] = tui.NewEditor(planLabels[field] + " · " + member.name)
	f.values[1] = tui.NewEditor("@" + member.identityID)
	f.nameTargets(a.orch.snapshot().document.members)
	f.state.Focus.Index = field
	a.orch.form = f
}
