package ops

import (
	"cmp"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Ordering is a view over the underlying identity list. Never reorder
// the workspace, which also feeds People and the route matrix.
type impactOrder uint8

const (
	orderRoster impactOrder = iota
	orderFewer
	orderExtra
	orderDelay
	orderSaved
	orderGrouped
	orderMessages
)

var impactOrders = [...]struct {
	title, short, command string
}{
	{"Agent order", "Sort", "by-agent"},
	{"Most wakes avoided", "Fewer", "by-fewer"},
	{"Most extra wakes", "Extra", "by-extra"},
	{"Longest median wait", "Wait", "by-delay"},
	{"Most estimated tokens avoided", "TOK", "by-saved"},
	{"Highest grouped share", "Grouped", "by-grouped"},
	{"Most messages", "Messages", "by-volume"},
}

func (a *boardApp) setImpactOrder(order impactOrder) {
	if !a.showImpact() || a.orch.trialMinutes != 0 {
		return
	}
	a.orch.order = order
	a.follow = true
}

func (a *boardApp) chooseImpactOrder() {
	m := &boardMenu{choiceHint: "↑↓ move · Enter sort · 1–7 quick pick · Esc back", title: "Savings  /  Order by", selected: int(a.orch.order)}
	for i, v := range impactOrders {
		mark := "  "
		order := impactOrder(i)
		if order == a.orch.order {
			mark = (cardGlyph{ascii: a.asciiGlyphs}).pick("✓ ", "* ")
		}
		m.entries = append(m.entries, boardMenuEntry{kind: choiceAction, label: mark + v.title, key: string(rune('1' + i)), discover: func(app *boardApp) { app.setImpactOrder(order) }})
	}
	a.menu = m
}

func (a *boardApp) sortImpact(indices []int) []int {
	order := a.orch.order
	if order == orderRoster || !a.showImpact() || a.orch.trialMinutes != 0 || len(indices) < 2 {
		return indices
	}
	report := a.labels.settledReport(a.reportWindow())
	rows := a.rows()
	type rank struct {
		group int
		value int64
	}
	scores := make([]rank, len(rows))
	for _, i := range indices {
		target := rows[i].Target
		if target.Kind == TargetDigestAll {
			continue
		}
		x := rank{group: 3}
		if order == orderSaved {
			sum := a.activitySavings([]string{target.Identity})
			if sum.tokens != nil {
				x = rank{1, int64(*sum.tokens)}
			}
		} else if report != nil && !report.stale {
			if c, ok := report.members[target.Identity]; ok {
				x.group = 1
				if !c.complete {
					x.group = 2
				}
				switch order {
				case orderMessages:
					x.value = int64(c.messages)
				case orderGrouped:
					if c.messages > 0 {
						x.value = int64(float64(c.messages-c.batches) / float64(c.messages) * 1e9)
					} else {
						x.group = 3
					}
				case orderFewer, orderExtra:
					x.value = int64(c.idle) - int64(c.measured)
					if order == orderExtra {
						x.value = -x.value
					}
					if c.measured == 0 {
						x.group = 3
					} else if c.measured != c.batches {
						x.group = 2
					}
				case orderDelay:
					if c.medianMS == nil {
						x.group = 3
					} else {
						x.value = int64(*c.medianMS)
					}
				}
			}
		}
		scores[i] = x
	}
	out := slices.Clone(indices)
	slices.SortStableFunc(out, func(i, j int) int {
		x, y := scores[i], scores[j]
		return cmp.Or(cmp.Compare(x.group, y.group), cmp.Compare(y.value, x.value))
	})
	return out
}

func (a *boardApp) impactHeading(b *tui.Buffer, r tui.Rect, label string, order impactOrder) {
	if r.IsEmpty() {
		return
	}
	style := a.role(clistyle.RoleMuted)
	active := a.orch.order == order
	if order == orderFewer && a.orch.order == orderExtra {
		active = true
	}
	if active {
		style = a.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
		if order != orderRoster {
			mark := (cardGlyph{ascii: a.asciiGlyphs}).pick("↓", "-")
			if order == orderFewer && a.orch.order == orderFewer {
				mark = (cardGlyph{ascii: a.asciiGlyphs}).pick("↑", "+")
			}
			label += mark
		}
	}
	if order == orderFewer && a.orch.order == orderFewer {
		order = orderExtra
	} else if active {
		order = orderRoster
	}
	if a.pointerCue == r {
		style = a.look.focusStyle()
	}
	tui.PaintLeft(b, r, tui.StyledLine(deckCell(label, int(r.Width)), style))
	a.orch.addHit(r, orchControl{kind: controlDispatch, command: impactOrders[order].command})
}
