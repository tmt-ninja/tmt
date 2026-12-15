package ops

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The quota Details modal (home/limits/detail.rs): the held subscription
// evidence per provider window, in the person's zone. Opening and
// scrolling join with the input port.

const (
	quotaDetailsFile   = "squad.quota-details.xml"
	quotaDetailsMarkup = `<tmt-view version="1"><tmt-modal id="quota-details" title="Subscriptions · reported windows" placement="body"><tmt-scroll id="quota-body"><tmt-repeat each="$.lines" as="line"><tmt-text bind="line.text" token="text" wrap="true"/></tmt-repeat></tmt-scroll><tmt-text slot="footer" token="muted" bind="$.footer"/></tmt-modal></tmt-view>`
)

var quotaDetailsTemplate = sync.OnceValue(func() *tui.SurfaceTemplate[struct{}] {
	parsed, err := tui.Parse(quotaDetailsFile, quotaDetailsMarkup)
	if err != nil {
		panic(err)
	}
	schema := tui.ObjectSchema(map[string]tui.Schema{
		"lines":  tui.CollectionSchema(tui.ObjectSchema(map[string]tui.Schema{"text": tui.ScalarSchema()})),
		"footer": tui.ScalarSchema(),
	})
	template, err := tui.CompileSurface[struct{}](quotaDetailsFile, parsed, &schema, pickerData{})
	if err != nil {
		panic(err)
	}
	return template
})

type quotaDetails struct{ ui *pickerState }

const (
	minuteMS = uint64(60_000)
	dayMS    = 24 * limitHourMS
)

// limitReset is a countdown: minutes, hours and minutes, or days and hours.
func limitReset(ms uint64) string {
	days, hours, minutes := ms/dayMS, ms%dayMS/limitHourMS, ms%limitHourMS/minuteMS
	switch {
	case days == 0 && hours == 0:
		return fmt.Sprintf("%dm", minutes)
	case days == 0:
		return fmt.Sprintf("%dh%02dm", hours, minutes)
	}
	return fmt.Sprintf("%dd%02dh", days, hours)
}

// limitAge is how long ago, in its largest unit.
func limitAge(ms uint64) string {
	switch {
	case ms < limitHourMS:
		return fmt.Sprintf("%dm", ms/minuteMS)
	case ms < dayMS:
		return fmt.Sprintf("%dh", ms/limitHourMS)
	}
	return fmt.Sprintf("%dd", ms/dayMS)
}

// timeIn is an instant as clock text in a zone: the time today, else the
// weekday and date this year, else the full date.
func timeIn(atMS, nowMS uint64, zone *time.Location) string {
	at, now := time.UnixMilli(int64(atMS)).In(zone), time.UnixMilli(int64(nowMS)).In(zone)
	layout := "2006-01-02 15:04"
	switch {
	case at.Year() == now.Year() && at.YearDay() == now.YearDay():
		layout = "15:04"
	case at.Year() == now.Year():
		layout = "Mon 01-02 15:04"
	}
	return strings.ReplaceAll(at.Format(layout), " ", " ")
}

func limitRateText(figures limitFigures) string {
	switch {
	case figures.burn == nil:
		return "pace not known"
	case *figures.burn == 0:
		return "no use measured"
	}
	return fmt.Sprintf("~%.1f%%/h", *figures.burn)
}

// quotaDetailLines are the modal's lines.
func (a *boardApp) quotaDetailLines(now uint64) []string {
	zone := a.zone()
	if a.tab != TabAgents || len(a.limits) == 0 {
		return a.heldQuotaLines(now, zone)
	}
	lines := []string{"Quota pace: last 2h; trend compared with the preceding 2h. Source timestamps determine elapsed time."}
	for _, standing := range a.limits {
		lines = append(lines, standing.provider.label())
		if observed := standing.observedAt(); observed != nil {
			lines = append(lines, "Held source observed: "+a.clock.timeIn(*observed, now, zone)+" · "+a.clock.limitAge(now, *observed)+" ago")
		}
		if notice := standing.notice(); notice != nil {
			lines = append(lines, *notice)
			continue
		}
		for _, kind := range []quotaWindow{quotaWeekly, quotaShort} {
			value := a.quotaProjectionIn(standing.provider.boardName(), kind)
			if value.balance == nil {
				notice := "quota unavailable or stale; no balance or rate inferred"
				if value.notice != nil {
					notice = *value.notice
				}
				lines = append(lines, kind.key()+": "+notice)
				continue
			}
			balance := value.balance
			lines = append(lines, kind.key()+": "+limitPercent(balance.left)+" remaining · reset "+a.clock.limitReset(now, balance.resetsAtMs)+" ("+a.clock.timeIn(balance.resetsAtMs, now, zone)+")")
			// The provider quota history supplies the observed point and pace.
			lines = append(lines, "2h pace: unknown")
		}
	}
	return lines
}

func (a *boardApp) heldQuotaLines(now uint64, zone *time.Location) []string {
	if a.limits == nil {
		if a.limitsEnabled() {
			return []string{"Updating limits…"}
		}
		return []string{"Subscription sampling is disabled; enable usage sampling to acquire readings"}
	}
	if len(a.limits) == 0 {
		return []string{"No subscription observations reported"}
	}
	var lines []string
	for _, standing := range a.limits {
		lines = append(lines, standing.provider.label())
		if observed := standing.observedAt(); observed != nil {
			lines = append(lines, "Observed: "+a.clock.timeIn(*observed, now, zone)+" · "+a.clock.limitAge(now, *observed)+" ago")
		}
		known := standing.outlook(now).known
		if standing.current != nil && known == nil {
			if notice := standing.notice(); notice != nil {
				lines = append(lines, *notice)
				continue
			}
			any := false
			for _, kind := range []quotaWindow{quotaWeekly, quotaShort} {
				if value := standing.window(kind, now); value != nil {
					lines = append(lines, kind.key()+": "+limitPercent(value.left)+" remaining · reset "+a.clock.limitReset(now, value.resetsAtMs))
					any = true
				}
			}
			if !any {
				lines = append(lines, "Quota unavailable or stale; no remaining balance is inferred")
			}
			continue
		}
		if known == nil {
			lines = append(lines, "Quota unavailable or stale; no remaining balance is inferred")
			continue
		}
		lines = append(lines, "7d: "+limitPercent(known.weekly.percent)+" remaining · reset "+a.clock.limitReset(now, now+known.weekly.resetsInMS))
		if known.short != nil {
			lines = append(lines, "5h: "+limitPercent(known.short.percent)+" remaining · reset "+a.clock.limitReset(now, now+known.short.resetsInMS))
		}
		lines = append(lines, "Weekly pace: "+limitRateText(*known))
		if ms, ok := known.emptiesInMS(); ok && known.runsOutBeforeReset {
			lines = append(lines, "Measured weekly use estimates depletion in "+a.clock.limitReset(now, now+ms)+" before reset")
		}
	}
	return lines
}

func (a *boardApp) renderQuotaDetails(buffer *tui.Buffer, body tui.Rect) {
	d := a.quotaDetails
	if d == nil {
		return
	}
	if d.ui == nil {
		d.ui = newPickerState(nil)
	}
	var lines []any
	for _, text := range a.quotaDetailLines(a.nowMS) {
		lines = append(lines, map[string]any{"text": text})
	}
	value := map[string]any{"lines": lines, "footer": "↑↓ scroll · PgUp/PgDn page · Esc close"}
	d.ui.renderModal(quotaDetailsFile, quotaDetailsTemplate(), value, buffer, a.look, body)
}
