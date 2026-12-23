package ops

import "github.com/tmt-ninja/tmt/go/internal/tui"

type flowMemberHit struct {
	area     tui.Rect
	id, name string
}

func (f *liveFlow) memberAt(at tui.Position) (flowMemberHit, bool) {
	for _, m := range f.members {
		if m.area.Contains(at) {
			return m, true
		}
	}
	return flowMemberHit{}, false
}

func (a *boardApp) flowMember(b *tui.Buffer, r tui.Rect, id string) {
	a.flowEndpoint(b, r, id, true)
}

func (a *boardApp) flowEndpoint(b *tui.Buffer, r tui.Rect, id string, mark bool) {
	f := &a.flow
	if r.IsEmpty() || a.snapshot() == nil || a.snapshot().Roster.Members[id] == nil {
		return
	}
	f.members = append(f.members, flowMemberHit{r, id, a.flowName(id)})
	if mark {
		a.paintFlowHeldMark(b, r, id)
	}
	if f.heat.hovered.from == id || f.heat.hovered.to == id || r == a.pointerCue {
		b.SetStyle(r, tui.NewStyle().WithModifier(tui.ModifierBold|tui.ModifierUnderlined))
	}
}

// A chat is keyed by identity. Prefer the current link if this person
// belongs to several squads, then another link in the current scope.
func (a *boardApp) flowTalk(m flowMemberHit) {
	var target *OpsTarget
	for _, r := range a.focusRows("") {
		if r.Target.Kind != TargetMember || r.Target.Identity != m.id {
			continue
		}
		if target == nil {
			target = &r.Target
		}
		if selected := a.workspace.Selected; selected != nil && selected.Room == r.Target.Room {
			target = &r.Target
			break
		}
	}
	if target != nil && a.focusAgent(*target, m.name, true) {
		return
	}
	a.menu = &boardMenu{title: "Talk", entries: []boardMenuEntry{{kind: choiceInfo, label: "No current agent in this scope."}, {label: "Back to Flow"}}, selected: 1, choiceHint: "Esc back"}
}

// A line has two endpoints. Never pick one on the user's behalf.
func (a *boardApp) flowRouteMenu(key flowRoute, at tui.Position) bool {
	f := &a.flow
	menu := &boardMenu{title: "Route", choiceHint: "↑↓ choose · Enter open · Esc back", anchor: ptr(tui.NewRect(at.X, at.Y, 1, 1))}
	for _, id := range []string{key.from, key.to} {
		for _, m := range f.members {
			if m.id != id {
				continue
			}
			menu.entries = append(menu.entries, boardMenuEntry{label: "Talk to " + m.name, discover: func(a *boardApp) { a.flowTalk(m) }})
			break
		}
		if key.from == key.to {
			break
		}
	}
	if len(menu.entries) == 0 {
		return false
	}
	verb := "Pin route"
	if key == f.heat.pinned {
		verb = "Unpin route"
	}
	menu.entries = append(menu.entries, boardMenuEntry{label: verb, discover: func(a *boardApp) {
		if data := a.flow.traffic; data != nil {
			if n, _ := data.count(key.from, key.to); n != 0 {
				if key == a.flow.heat.pinned {
					a.flow.heat.pinned = flowRoute{}
				} else {
					a.flow.heat.pinned = key
				}
			}
		}
	}})
	a.menu = menu
	return true
}
