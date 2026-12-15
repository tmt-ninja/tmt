package ops

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Provider quota standings for the board (board/limits.rs, estimate.rs)
// and their compact presentations: the top bar's limits and the Usage
// band's quota rows. Core's current account limits (accounts.rs), the
// sampler and store, provider quota history and allowance rates join
// with the limits reader; a standing here is held history only.

type boardProvider struct {
	limitProvider
	shown, unknownAccount bool
}

func boardProviderNamed(driver string) boardProvider {
	return boardProvider{limitProvider: limitProvider{driver: driver}}
}

func (p boardProvider) namesAccount() bool { return p.hasAccount && p.shown || p.unknownAccount }

func (p boardProvider) boardName() string {
	if p.hasAccount && p.shown {
		return p.key()
	}
	return p.driver
}

func (p boardProvider) label() string {
	name := p.driver
	if r, size := utf8.DecodeRuneInString(name); size > 0 {
		name = string(unicode.ToUpper(r)) + name[size:]
	}
	switch {
	case p.hasAccount && p.shown:
		return name + " · " + p.limitProvider.label
	case !p.hasAccount && p.unknownAccount:
		return name + " · unknown account"
	}
	return name
}

type limitTrend int

const (
	trendUp limitTrend = iota
	trendSame
	trendDown
)

// limitStanding is one provider's held quota evidence.
type limitStanding struct {
	provider boardProvider
	// current is Core's account source; it overrides held evidence.
	current *limitCurrent
	latest  *limitReading
	burn    *float64
	trend   *limitTrend
	// rates are the weekly rates the forecast projects.
	rates limitRates
}

const (
	limitHourMS    = uint64(3_600_000)
	urgentEmptyMS  = 12 * limitHourMS
	burnSpanMS     = 6 * limitHourMS
	minTrendSpanMS = 5 * limitHourMS
	recentSpanMS   = 2 * limitHourMS
	readingStep    = 1.0
	limitStaleMS   = 2 * limitHourMS
	newCycleMS     = uint64(30 * 60_000)
)

func currentCycle(history []limitReading) []limitReading {
	if len(history) == 0 {
		return history
	}
	newest := history[len(history)-1]
	start := len(history) - 1
	for index := len(history) - 2; index >= 0; index-- {
		older, newer := history[index], history[index+1]
		if older.weekly.left < newer.weekly.left || newer.weekly.resetsAtMs > older.weekly.resetsAtMs+newCycleMS ||
			newest.observedAtMs-older.observedAtMs > burnSpanMS {
			break
		}
		start = index
	}
	return history[start:]
}

func burnRate(history []limitReading, minimum uint64) (float64, float64, bool) {
	if len(history) == 0 {
		return 0, 0, false
	}
	first, newest := history[0], history[len(history)-1]
	span := newest.observedAtMs - first.observedAtMs
	hours := float64(span) / float64(limitHourMS)
	if span < minimum {
		return 0, 0, false
	}
	return max(first.weekly.left-newest.weekly.left, 0) / hours, hours, true
}

// limitPace is a history's burn rate and its trend.
func limitPace(history []limitReading) (*float64, *limitTrend) {
	cycle := currentCycle(history)
	var burn *float64
	if rate, _, ok := burnRate(cycle, limitHourMS); ok {
		burn = &rate
	}
	baseline, _, ok := burnRate(cycle, minTrendSpanMS)
	if !ok || baseline <= 0 || baseline != baseline || baseline > 1e308 {
		return burn, nil
	}
	newest := cycle[len(cycle)-1]
	start := -1
	for index, reading := range cycle {
		if newest.observedAtMs-reading.observedAtMs <= recentSpanMS {
			start = index
			break
		}
	}
	if start < 0 {
		return burn, nil
	}
	recent, hours, ok := burnRate(cycle[start:], limitHourMS)
	if !ok || recent != recent || recent > 1e308 {
		return burn, nil
	}
	floor := max(0.1, readingStep/hours, 0.2*baseline)
	trend := trendSame
	if recent > baseline+floor {
		trend = trendUp
	} else if baseline > recent+floor {
		trend = trendDown
	}
	return burn, &trend
}

type limitLeft struct {
	percent    float64
	resetsInMS uint64
}

type limitFigures struct {
	weekly             limitLeft
	short              *limitLeft
	burn               *float64
	trend              *limitTrend
	runsOutBeforeReset bool
}

func timeToEmpty(weekly limitLeft, burn *float64) (uint64, bool) {
	if burn == nil || *burn <= 0 || *burn > 1e308 {
		return 0, false
	}
	return uint64(weekly.percent / *burn * float64(limitHourMS)), true
}

func (f limitFigures) emptiesInMS() (uint64, bool) { return timeToEmpty(f.weekly, f.burn) }

func (f limitFigures) emptiesSoon() bool {
	ms, ok := f.emptiesInMS()
	return f.runsOutBeforeReset && ok && ms <= urgentEmptyMS
}

// limitOutlook is Outlook: known figures, or unknown with the reading's age.
type limitOutlook struct {
	known *limitFigures
	ageMS *uint64
}

func outlookOf(latest *limitReading, burn *float64, trend *limitTrend, now uint64) limitOutlook {
	if latest == nil {
		return limitOutlook{}
	}
	age := satSub64(now, latest.observedAtMs)
	left := func(window limitWindow) *limitLeft {
		if window.resetsAtMs <= now {
			return nil
		}
		return &limitLeft{window.left, window.resetsAtMs - now}
	}
	weekly := left(latest.weekly)
	if weekly == nil || age > limitStaleMS {
		return limitOutlook{ageMS: &age}
	}
	empties, ok := timeToEmpty(*weekly, burn)
	figures := limitFigures{weekly: *weekly, burn: burn, runsOutBeforeReset: ok && empties < weekly.resetsInMS}
	if latest.short != nil {
		figures.short = left(*latest.short)
	}
	if burn != nil && *burn > 0 && *burn <= 1e308 {
		figures.trend = trend
	}
	return limitOutlook{known: &figures}
}

func (s limitStanding) outlook(now uint64) limitOutlook {
	if s.current != nil && s.current.kind == currentReported {
		if s.current.report.observedAtMs > now {
			return limitOutlook{}
		}
		if s.latest == nil {
			age := now - s.current.report.observedAtMs
			return limitOutlook{ageMS: &age}
		}
	}
	return outlookOf(s.latest, s.burn, s.trend, now)
}

// window is the standing's balance in one quota window now.
func (s limitStanding) window(kind quotaWindow, now uint64) *limitWindow {
	if s.current != nil {
		return s.currentWindow(kind, now)
	}
	known := s.outlook(now).known
	if known == nil {
		return nil
	}
	left := &known.weekly
	if kind == quotaShort {
		left = known.short
	}
	if left == nil {
		return nil
	}
	return &limitWindow{left: left.percent, resetsAtMs: now + left.resetsInMS}
}

// limitPercent is a whole percent; a sliver never reads as zero.
func limitPercent(value float64) string {
	if value > 0 && value < 1 {
		return "<1%"
	}
	return strconv.FormatFloat(value, 'f', 0, 64) + "%"
}

// limitsLine is the top bar's provider balances.
func limitsLine(standings []limitStanding, weekly bool, now uint64, look Look) []tui.Span {
	var spans []tui.Span
	muted := look.role(clistyle.RoleMuted)
	for _, standing := range standings {
		if notice := standing.notice(); notice != nil {
			spans = append(spans, tui.StyledSpan("  "+standing.provider.label()+" "+*notice, muted))
			continue
		}
		short := standing.window(quotaShort, now)
		var week *limitWindow
		if weekly {
			week = standing.window(quotaWeekly, now)
		}
		if short == nil && week == nil {
			continue
		}
		spans = append(spans, tui.StyledSpan("  "+standing.provider.label(), muted))
		for _, entry := range []struct {
			kind  quotaWindow
			value *limitWindow
		}{{quotaShort, short}, {quotaWeekly, week}} {
			if entry.value == nil {
				continue
			}
			join := ""
			if entry.kind == quotaWeekly && short != nil {
				join = " ·"
			}
			spans = append(spans, tui.StyledSpan(join+" "+entry.kind.key()+" ", muted),
				tui.StyledSpan(limitPercent(entry.value.left), look.role(clistyle.RoleText)))
		}
	}
	return spans
}

// quotaPace is a quota row's pace from the provider quota history; with
// none held it has no rate, trend or exhaustion.
type quotaPace struct {
	perHour      *float64
	trend        *limitTrend
	exhaustsAtMS *uint64
	earlyMS      *uint64
}

func limitDuration(ms uint64, two bool) string {
	minutes := ms / 60_000
	days, hours := minutes/1440, minutes/60%24
	switch {
	case days > 0 && two:
		return fmt.Sprintf("%dd %dh", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd", days)
	case minutes >= 60 && two:
		return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	case minutes >= 60:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}

func padLeftTo(text string, width int) string {
	return strings.Repeat(" ", max(width-utf8.RuneCountInString(text), 0)) + text
}

func padRightTo(text string, width int) string {
	return text + strings.Repeat(" ", max(width-utf8.RuneCountInString(text), 0))
}

// quotaBalanceRow paints a known balance: bar, percent, pace and outlook.
func quotaBalanceRow(balance limitWindow, pace quotaPace, now uint64, width uint16, look Look) tui.Line {
	percent := limitPercent(balance.left)
	filled := int(min(max(roundHalfAway(balance.left/10), 0), 10))
	if balance.left > 0 {
		filled = max(filled, 1)
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", 10-filled)
	trend := ""
	if pace.trend != nil {
		trend = map[limitTrend]string{trendUp: " ↑", trendDown: " ↓", trendSame: " →"}[*pace.trend]
	}
	rate := "—"
	if pace.perHour != nil {
		rate = fmt.Sprintf("+%.1f%%/h%s", *pace.perHour, trend)
	}
	var spans []tui.Span
	base := bar + padLeftTo(percent, 4)
	if utf8.RuneCountInString(base)+2+utf8.RuneCountInString(rate) <= int(width) {
		spans = append(spans, tui.StyledSpan(bar, look.role(clistyle.RoleMuted)), tui.StyledSpan(padLeftTo(percent, 4), look.role(clistyle.RoleText)))
	} else {
		spans = append(spans, tui.StyledSpan(percent, look.role(clistyle.RoleText)))
	}
	runes := func() int {
		total := 0
		for _, span := range spans {
			total += utf8.RuneCountInString(span.Content)
		}
		return total
	}
	if runes()+2+utf8.RuneCountInString(rate) > int(width) {
		return tui.LineFromSpans(spans...)
	}
	spans = append(spans, tui.StyledSpan("  "+padRightTo(rate, 9), look.role(clistyle.RoleText)))
	remaining := max(int(width)-(runes()+2), 0)
	if pace.earlyMS != nil {
		full := "runs out " + limitDuration(*pace.earlyMS, true) + " early"
		compact := limitDuration(*pace.earlyMS, false) + " early"
		words := ""
		if utf8.RuneCountInString(full)+2 <= remaining {
			words = full
		} else if utf8.RuneCountInString(compact)+2 <= remaining {
			words = compact
		}
		if words != "" {
			spans = append(spans, tui.RawSpan("  "), tui.StyledSpan("◆", look.role(clistyle.RoleWaiting)), tui.StyledSpan(" "+words, look.role(clistyle.RoleMuted)))
		}
	} else if pace.exhaustsAtMS != nil {
		full := "on pace · resets in " + limitDuration(satSub64(balance.resetsAtMs, now), true)
		if utf8.RuneCountInString(full) <= remaining {
			spans = append(spans, tui.StyledSpan("  "+full, look.role(clistyle.RoleMuted)))
		} else if remaining >= 7 {
			spans = append(spans, tui.StyledSpan("  on pace", look.role(clistyle.RoleMuted)))
		}
	}
	return tui.LineFromSpans(spans...)
}

// roundHalfAway is f64::round: halves away from zero.
func roundHalfAway(value float64) float64 {
	if value < 0 {
		return -roundHalfAway(-value)
	}
	whole := float64(int64(value))
	if value-whole >= 0.5 {
		return whole + 1
	}
	return whole
}
