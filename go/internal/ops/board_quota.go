package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Usage band's quota column (overview/quota.rs, chart host controls).
// Limit standings and the provider quota history join with the limits
// port; until then no driver has a balance and the column says so.

type quotaWindow int

const (
	quotaWeekly quotaWindow = iota
	quotaShort
)

func (w quotaWindow) key() string { return [...]string{"7d", "5h"}[w] }

type quotaProjection struct {
	balance *limitWindow
	notice  *string
}

// limitsEnabled is whether any squad's token rate is on.
func (a *boardApp) limitsEnabled() bool {
	if a.view == nil || a.view.home == nil {
		return false
	}
	for _, rate := range a.view.homeRate {
		if rate.settings.Enabled {
			return true
		}
	}
	return false
}

func (a *boardApp) quotasVisible() bool {
	return a.limitsEnabled() && a.overviewPanels().Shown(OverviewSubscriptions)
}

// quotaProjection is a driver row's balance: no standing and no quota
// report has none.
func (a *boardApp) quotaProjection(string) quotaProjection { return quotaProjection{} }

func quotaUsageRow(value quotaProjection, width uint16, look Look) tui.Line {
	if value.balance == nil {
		text := "—"
		if value.notice != nil {
			text = *value.notice
		} else if width >= 18 {
			text = "—  no limit source"
		}
		return tui.StyledLine(text, look.role(clistyle.RoleDim))
	}
	return tui.Line{}
}

// paintQuotaControls paints the 7d and 5h window chips in the heading.
func (a *boardApp) paintQuotaControls(buffer *tui.Buffer, area tui.Rect) {
	if area.Width < 15 || area.Height == 0 {
		return
	}
	group := chipGroup{label: "quota "}
	for _, window := range []quotaWindow{quotaWeekly, quotaShort} {
		group.choices = append(group.choices, chipChoice{id: "quota-" + window.key(), actionable: true,
			text: " " + window.key() + " ", gap: " ", selected: window == a.chart.quotaWindow})
	}
	a.paintChips(buffer, area, []chipGroup{group}, a.role(clistyle.RoleMuted))
}
