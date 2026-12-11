package ops

import (
	"strings"
	"unicode/utf8"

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
	// staleAt is when a retained (no longer current) balance was observed.
	staleAt *uint64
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
	return a.limitsEnabled() && a.overviewPanels().Shown(OverviewSubscriptions) && (a.limits == nil || len(a.limits) > 0)
}

// quotaProjection is a driver row's balance from its standing. Without the
// provider quota history there are no reports, so a standing's outlook
// supplies the balance and the pace stays unknown.
func (a *boardApp) quotaProjection(name string) quotaProjection {
	return a.quotaProjectionIn(name, a.chart.quotaWindow)
}

func (a *boardApp) quotaProjectionIn(name string, kind quotaWindow) quotaProjection {
	driver, account, named := strings.Cut(name, ".")
	several := false
	for _, standing := range a.limits {
		several = several || standing.provider.driver == driver && standing.provider.namesAccount()
	}
	for _, standing := range a.limits {
		match := standing.provider.driver == driver
		switch {
		case named:
			match = match && standing.provider.hasAccount && standing.provider.accountKey == account
		case several:
			match = match && !standing.provider.hasAccount
		}
		if !match {
			continue
		}
		if standing.current != nil {
			projection := quotaProjection{balance: standing.currentWindow(kind, a.nowMS), notice: standing.notice()}
			if projection.balance == nil {
				if projection.balance = standing.retainedCurrent(kind, a.nowMS); projection.balance != nil {
					projection.staleAt = ptr(standing.current.report.window(kind).observedAtMs)
				}
			}
			return projection
		}
		known := standing.outlook(a.nowMS).known
		if known == nil {
			return quotaProjection{}
		}
		left := &known.weekly
		if kind == quotaShort {
			left = known.short
		}
		if left == nil {
			return quotaProjection{}
		}
		return quotaProjection{balance: &limitWindow{left: left.percent, resetsAtMs: a.nowMS + left.resetsInMS}}
	}
	return quotaProjection{}
}

func quotaUsageRow(value quotaProjection, now uint64, width uint16, look Look) tui.Line {
	if value.balance == nil {
		text := "—"
		if value.notice != nil {
			head, _, _ := strings.Cut(*value.notice, " · ")
			switch {
			case utf8.RuneCountInString(*value.notice) <= int(width):
				text = *value.notice
			case utf8.RuneCountInString(head) <= int(width):
				text = head
			}
		} else if width >= 18 {
			text = "—  no limit source"
		}
		return tui.StyledLine(text, look.role(clistyle.RoleDim))
	}
	if value.staleAt != nil {
		text := "last " + limitPercent(value.balance.left) + " · " + limitDuration(satSub64(now, *value.staleAt), true) + " ago"
		if value.balance.resetsAtMs <= now {
			text += " · reset passed"
		}
		return tui.StyledLine(fit(text, int(width)), look.role(clistyle.RoleMuted))
	}
	return quotaBalanceRow(*value.balance, quotaPace{}, now, width, look)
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
