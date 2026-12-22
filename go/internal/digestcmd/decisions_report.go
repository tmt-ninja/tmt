package digestcmd

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type reportCounts struct {
	NotDelivered uint64 `json:"notDelivered"`
	Incomplete   uint64 `json:"incomplete"`
	Clock        uint64 `json:"clock"`
}
type reportTally struct {
	messages, deliveries uint64
	delays, arrivals     []uint64
	rules                map[string]uint64
	excluded             reportCounts
	phases               arrivalPhases
}
type matchedRule struct {
	at   uint64
	rule string
	used bool
}

func (t *reportTally) add(event digesthistory.Settlement, rules []matchedRule) {
	switch {
	case event.Outcome != "delivered":
		t.excluded.NotDelivered++
		return
	case event.SettledAtMs == nil || event.SealedCount == nil || !event.MembershipComplete ||
		event.NextItemAfter != nil || uint64(len(event.Items)) != *event.SealedCount:
		t.excluded.Incomplete++
		return
	}
	settled := *event.SettledAtMs
	for _, item := range event.Items {
		if item.CreatedAtMs > settled {
			t.excluded.Clock++
			return
		}
	}
	t.messages += *event.SealedCount
	t.deliveries++
	for _, item := range event.Items {
		t.delays = append(t.delays, settled-item.CreatedAtMs)
		t.arrivals = append(t.arrivals, item.CreatedAtMs)
	}
	t.phases.add(event.Items)
	rule := "unrecorded"
	for i := range rules {
		row := &rules[i]
		if !row.used && row.at >= event.ClaimedAtMs && row.at <= saturatedAdd(settled, 120_000) {
			rule, row.used = row.rule, true
			break
		}
	}
	t.rules[rule]++
}

func (t *reportTally) merge(member *reportTally) {
	t.messages += member.messages
	t.deliveries += member.deliveries
	t.delays = append(t.delays, member.delays...)
	t.excluded.NotDelivered += member.excluded.NotDelivered
	t.excluded.Incomplete += member.excluded.Incomplete
	t.excluded.Clock += member.excluded.Clock
	t.phases.merge(member.phases)
	for rule, count := range member.rules {
		t.rules[rule] += count
	}
}

type reportDelay struct {
	Median uint64 `json:"median"`
	P90    uint64 `json:"p90"`
	Max    uint64 `json:"max"`
}

func summarizeDelay(values []uint64) *reportDelay {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	return &reportDelay{values[(len(values)-1)/2], values[(len(values)*90+99)/100-1], values[len(values)-1]}
}

type reportBaseline struct {
	Deliveries uint64 `json:"deliveries"`
}
type reportActual struct {
	Deliveries uint64            `json:"deliveries"`
	Delay      *reportDelay      `json:"delayMs"`
	Rules      map[string]uint64 `json:"byRule"`
}
type recomputedFigures struct {
	Deliveries uint64       `json:"deliveries"`
	Delay      *reportDelay `json:"delayMs"`
	TurnsSaved uint64       `json:"turnsSaved"`
}
type ReportFigures struct {
	Messages   uint64             `json:"messages"`
	Baseline   reportBaseline     `json:"baseline"`
	Actual     reportActual       `json:"actual"`
	TurnsSaved uint64             `json:"turnsSaved"`
	Excluded   reportCounts       `json:"excluded"`
	Recomputed *recomputedFigures `json:"recomputed,omitempty"`
}

func tallyFigures(t *reportTally, computed *recomputedFigures) ReportFigures {
	return ReportFigures{t.messages, reportBaseline{t.messages}, reportActual{t.deliveries, summarizeDelay(t.delays), t.rules},
		subtract(t.messages, t.deliveries), t.excluded, computed}
}

type recomputePlan struct {
	Method   string   `json:"method"`
	Interval uint64   `json:"intervalMs"`
	Flush    uint64   `json:"flushCount"`
	Estimate bool     `json:"estimate"`
	Notes    []string `json:"notes"`
}

func recomputeArrivals(arrivals []uint64, plan *recomputePlan) (uint64, []uint64) {
	var deliveries uint64
	delays := make([]uint64, 0, len(arrivals))
	slices.Sort(arrivals)
	for i := 0; i < len(arrivals); {
		at := saturatedAdd(arrivals[i], plan.Interval)
		if int(plan.Flush)-1 < len(arrivals)-i {
			at = min(at, arrivals[i+int(plan.Flush)-1])
		}
		for ; i < len(arrivals) && arrivals[i] <= at; i++ {
			delays = append(delays, at-arrivals[i])
		}
		deliveries++
	}
	return deliveries, delays
}

type reportSetting struct {
	Mode      string `json:"mode"`
	Inherited bool   `json:"inherited"`
	MaxWait   uint64 `json:"maxWaitMs,omitempty"`
	MaxCount  uint64 `json:"maxCount,omitempty"`
}
type reportCommands struct {
	Restore string `json:"restore"`
	Set     string `json:"set,omitempty"`
}
type reportCoverage struct {
	Start    uint64  `json:"startsAtMs"`
	Through  uint64  `json:"collectedThroughMs"`
	Complete bool    `json:"complete"`
	Gap      *string `json:"gap"`
}
type reportMember struct {
	ReportFigures
	WakeFigures
	ID       string          `json:"id"`
	Name     *string         `json:"name"`
	Commands *reportCommands `json:"commands"`
	Setting  *reportSetting  `json:"setting"`
	Coverage *reportCoverage `json:"coverage"`
}

// windowCoverage says how much of the asked window the retained history
// covers: the store is bounded, so a long window may start later than asked.
type windowCoverage struct {
	Start    uint64 `json:"startsAtMs"`
	Complete bool   `json:"complete"`
}

func coverageSince(since *uint64, from uint64) *windowCoverage {
	if since == nil {
		return nil
	}
	return &windowCoverage{max(from, *since), *since <= from}
}

type reportTotal struct {
	ReportFigures
	WakeFigures
	Setting  *reportGlobalSetting `json:"setting"`
	Coverage *windowCoverage      `json:"coverage"`
}
type reportGlobalSetting struct {
	Mode    string `json:"mode"`
	Enabled bool   `json:"enabled"`
}
type reportDocument struct {
	Version    int                `json:"version"`
	Since      string             `json:"since"`
	From       uint64             `json:"fromMs"`
	Through    uint64             `json:"throughMs"`
	Baseline   string             `json:"baseline"`
	DelayBasis string             `json:"delayBasis"`
	Members    []reportMember     `json:"members"`
	Total      reportTotal        `json:"total"`
	WakeMethod wakeMethodDocument `json:"wakeMethod"`
	Recompute  *recomputePlan     `json:"recompute,omitempty"`
}

func reportMode(config *settings.TickSettings, name *string, id string, plan *recomputePlan) (*reportSetting, *reportCommands) {
	if config == nil {
		return nil, nil
	}
	mode, _, _ := config.MemberSetting(id)
	setting := &reportSetting{Mode: mode, Inherited: mode == ""}
	if setting.Inherited {
		setting.Mode, mode = config.Default, "default"
	}
	member := id
	if name != nil && shellSafeDigestName(*name) {
		member = *name
	}
	commands := &reportCommands{Restore: "tmt digest " + member + " " + mode}
	if mode == "auto" {
		caps := config.OwnAutoCaps(id)
		setting.MaxWait, setting.MaxCount = caps.WaitMs, caps.Count
		if caps.WaitMs != 0 {
			commands.Restore += " --max-wait " + digestWaitText(caps.WaitMs)
		}
		if caps.Count != 0 {
			commands.Restore += " --max-count " + strconv.FormatUint(caps.Count, 10)
		}
	}
	if plan != nil {
		ms := plan.Interval
		wait := digestWaitText(ms)
		if ms%3_600_000 == 0 {
			wait = fmt.Sprintf("%dh", ms/3_600_000)
		} else if ms%60_000 == 0 {
			wait = fmt.Sprintf("%dm", ms/60_000)
		}
		commands.Set = "tmt digest " + member + " " + wait
	}
	return setting, commands
}
func shellSafeDigestName(name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	return !strings.ContainsFunc(name, func(ch rune) bool {
		return !(ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || strings.ContainsRune("._-", ch))
	})
}
func digestWaitText(ms uint64) string {
	if ms%1000 == 0 {
		return fmt.Sprintf("%ds", ms/1000)
	}
	return fmt.Sprintf("%dms", ms)
}

func buildDecisionsReport(since string, from, through uint64, settlements []digesthistory.TimedSettlement,
	decisions []digesthistory.Decision, coverage map[string]digesthistory.Coverage, names map[string]*string,
	wakes []wakeTurn, config *settings.TickSettings, prices pricing.Resolved, plan *recomputePlan) reportDocument {
	members := map[string]*reportTally{}
	tally := func(id string) *reportTally {
		if members[id] == nil {
			members[id] = &reportTally{rules: map[string]uint64{}}
		}
		return members[id]
	}
	pools := map[string][]matchedRule{}
	for _, d := range decisions {
		if d.Outcome != nil && *d.Outcome == "delivered" {
			pools[d.Identity] = append(pools[d.Identity], matchedRule{at: d.AtMs, rule: d.Rule})
		}
	}
	for _, item := range settlements {
		tally(item.Identity).add(item.Event, pools[item.Identity])
	}
	wakesByID := map[string][]wakeTurn{}
	for _, turn := range wakes {
		tally(turn.Identity)
		wakesByID[turn.Identity] = append(wakesByID[turn.Identity], turn)
	}
	document := reportDocument{Version: 1, Since: since, From: from, Through: through,
		Baseline:   "each message delivered on its own; turnsSaved is an upper bound, because a busy agent may combine queued messages anyway",
		DelayBasis: "settled minus arrival", Members: make([]reportMember, 0, len(members)), WakeMethod: reportWakeMethod(prices), Recompute: plan}
	total := reportTally{rules: map[string]uint64{}}
	var recomputed uint64
	var recomputedDelays []uint64
	for _, id := range slices.Sorted(maps.Keys(members)) {
		member, turns := members[id], wakesByID[id]
		if turns == nil && wakes != nil {
			turns = []wakeTurn{}
		}
		var computed *recomputedFigures
		if plan != nil {
			batches, waits := recomputeArrivals(member.arrivals, plan)
			computed = &recomputedFigures{batches, summarizeDelay(waits), subtract(member.messages, batches)}
			recomputed += batches
			recomputedDelays = append(recomputedDelays, waits...)
		}
		report := reportMember{ReportFigures: tallyFigures(member, computed),
			WakeFigures: measuredWakeFigures(turns, member.phases, prices.Table), ID: id, Name: names[id]}
		report.Setting, report.Commands = reportMode(config, report.Name, id, plan)
		if row, found := coverage[id]; found {
			start := max(from, row.Started, row.RawFrom)
			report.Coverage = &reportCoverage{start, row.Through, start == from && row.Gap == nil, row.Gap}
		}
		document.Members = append(document.Members, report)
		total.merge(member)
	}
	var computed *recomputedFigures
	if plan != nil {
		computed = &recomputedFigures{recomputed, summarizeDelay(recomputedDelays), subtract(total.messages, recomputed)}
	}
	document.Total = reportTotal{ReportFigures: tallyFigures(&total, computed), WakeFigures: measuredWakeFigures(wakes, total.phases, prices.Table)}
	document.Total.AvoidedCost = reportTotalCost(document.Members, wakes != nil)
	if config != nil {
		document.Total.Setting = &reportGlobalSetting{config.Default, config.Enabled}
	}
	return document
}

type CostMember struct {
	ID    string  `json:"id"`
	Name  *string `json:"name"`
	Saved int64   `json:"measuredSaved"`
}
type coveredCost struct {
	CostMember
	USD   int64 `json:"usdMicros"`
	Lower bool  `json:"lowerBound"`
}
type unpricedCost struct {
	CostMember
	Models []string `json:"models"`
	Reason string   `json:"reason"`
}
type CostCoverage struct {
	Estimate bool           `json:"estimate"`
	Covered  []coveredCost  `json:"covered"`
	Unpriced []unpricedCost `json:"unpriced"`
}

func reportTotalCost(members []reportMember, available bool) any {
	basis := CostCoverage{true, []coveredCost{}, []unpricedCost{}}
	if !available {
		return struct {
			AvoidedUnknown
			Covered  []coveredCost  `json:"covered"`
			Unpriced []unpricedCost `json:"unpriced"`
		}{AvoidedUnknown{nil, "wake_turns_unavailable", true}, basis.Covered, basis.Unpriced}
	}
	var sum int64
	known, lower := false, false
	for _, member := range members {
		if member.MeasuredSaved == nil {
			continue
		}
		known = true
		saved := *member.MeasuredSaved
		if saved == 0 {
			continue
		}
		row := CostMember{member.ID, member.Name, saved}
		switch cost := member.AvoidedCost.(type) {
		case avoidedKnown:
			switch {
			case cost.USD > 0 && sum > math.MaxInt64-cost.USD:
				sum = math.MaxInt64
			case cost.USD < 0 && sum < math.MinInt64-cost.USD:
				sum = math.MinInt64
			default:
				sum += cost.USD
			}
			lower = lower || cost.Floor
			basis.Covered = append(basis.Covered, coveredCost{row, cost.USD, cost.Floor})
		case avoidedUnpriced:
			basis.Unpriced = append(basis.Unpriced, unpricedCost{row, cost.Models, cost.Reason})
		}
	}
	reason := ""
	if !known {
		reason = "no_known_arrivals"
	} else if len(basis.Covered) == 0 && len(basis.Unpriced) != 0 {
		reason = basis.Unpriced[0].Reason
		for _, row := range basis.Unpriced {
			if row.Reason == "no_price" {
				reason = row.Reason
			}
		}
	}
	if reason != "" {
		return struct {
			CostCoverage
			USD    *int64 `json:"usdMicros"`
			Reason string `json:"reason"`
		}{basis, nil, reason}
	}
	return struct {
		CostCoverage
		USD   int64 `json:"usdMicros"`
		Lower bool  `json:"lowerBound"`
	}{basis, sum, lower}
}

func (c coreClient) decisionsReport(ctx context.Context, selected options) ([]byte, *operationError) {
	ctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	root, failure := c.dataRoot(ctx)
	if failure != nil {
		return nil, failure
	}
	ms := time.Now().UnixMilli()
	if ms < 0 {
		return nil, &operationError{"DIGEST_CLOCK_INVALID", "Clock predates the Unix epoch"}
	}
	now := uint64(ms)
	names := c.decisionNames(ctx)
	since := selected.values["since"]
	days := uint64(1)
	switch since {
	case "7d":
		days = 7
	case "30d":
		days = 30
	default:
		since = "24h"
	}
	from := subtract(now, days*86_400_000)
	store, err := digesthistory.Open(ctx, root, false)
	if err != nil {
		return nil, historyFailure(err)
	}
	if store != nil {
		defer store.Close()
	}
	var config *settings.TickSettings
	path, settingFailure := c.settingsPath(ctx)
	if settingFailure == nil {
		loaded, invalid := settings.LoadForTick(path)
		if invalid != nil {
			settingFailure = &operationError{invalid.Code, invalid.Message}
		} else {
			config = &loaded
		}
	}
	var plan *recomputePlan
	if selected.has("recompute") {
		ms, _ := settings.DurationMillis(selected.values["recompute"])
		count, _ := strconv.ParseUint(selected.values["flush-count"], 10, 64)
		if count == 0 {
			if settingFailure != nil {
				return nil, settingFailure
			}
			count = uint64(config.FlushCount)
		}
		plan = &recomputePlan{"arrival-batching-v1", ms, count, true, []string{
			"Estimated from arrival times only: Core's readiness wait is not modelled, so a recomputed delay is a lower bound.",
			"Use it to compare intervals, not as a prediction.",
		}}
	}
	prices := pricing.ReadOnly(root)
	wakes := c.wakeTurns(ctx, from, now)
	var settlements []digesthistory.TimedSettlement
	var decisions []digesthistory.Decision
	var coverage map[string]digesthistory.Coverage
	var retained *uint64
	if store != nil {
		settlements, err = store.Settlements(ctx, from, now)
		if err == nil {
			decisions, err = store.Decisions(ctx, subtract(from, 120_000), saturatedAdd(now, 120_000))
		}
		if err == nil {
			coverage, err = store.Coverage(ctx, from, now)
		}
		if err == nil {
			retained, err = store.Since(ctx)
		}
		if err != nil {
			return nil, historyFailure(err)
		}
	}
	document := buildDecisionsReport(since, from, now, settlements, decisions, coverage, names, wakes, config, prices, plan)
	document.Total.Coverage = coverageSince(retained, from)
	for _, member := range document.Members {
		if document.Total.Coverage != nil && member.Coverage != nil && member.Coverage.Gap != nil {
			document.Total.Coverage.Complete = false
		}
	}
	body, err := output.Marshal(document)
	if err != nil {
		return nil, &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	return append(body, '\n'), nil
}
