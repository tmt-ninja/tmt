package ops

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The Agents Usage band (board/overview/chart, board/rate/series.rs).
// Member evidence rings join with the rate port; until then every bucket
// is an unread interval of the roster's scope.

const (
	slotMS            = 5_000
	rollupResolution  = 300_000
	rollupRetention   = 30 * 86_400_000
	rollupMaxBars     = 720
	maxRememberedRows = 128
)

type chartGrid struct {
	eachMS, rangeMS uint64
	throughMS       int64
}

func rollupAdmits(eachMS, rangeMS uint64) bool {
	return eachMS >= rollupResolution && eachMS%rollupResolution == 0 && rangeMS > 3_600_000 && rangeMS <= rollupRetention &&
		rangeMS%eachMS == 0 && rangeMS/eachMS >= 1 && rangeMS/eachMS <= rollupMaxBars
}

func newChartGrid(eachMS, rangeMS, nowMS uint64) (chartGrid, error) {
	minEach := uint64(300_000)
	if rangeMS <= 1_800_000 {
		minEach = 60_000
	}
	if eachMS < minEach || eachMS%60_000 != 0 || eachMS > rangeMS || rangeMS%eachMS != 0 || rangeMS > 3_600_000 && !rollupAdmits(eachMS, rangeMS) {
		return chartGrid{}, fmt.Errorf("The interval grid must use bounded whole source intervals")
	}
	resolution := uint64(slotMS)
	if rangeMS > 3_600_000 {
		resolution = rollupResolution
	}
	return chartGrid{eachMS, rangeMS, int64(nowMS / resolution * resolution)}, nil
}

func (g chartGrid) start() int64 { return g.throughMS - int64(g.rangeMS) }
func (g chartGrid) count() int   { return int(g.rangeMS / g.eachMS) }

// chartInterval is one bucket's exact evidence (rate::series::Interval).
type chartInterval struct {
	fromMS, toMS                                int64
	tokens                                      *big.Int
	providers                                   map[string]*big.Int
	identities, observedIdentities, completeIDs int
	sourceIdentityMS                            *big.Int
	durationIdentities                          int
	boundaryCut, overflow, scopeComplete        bool
}

func (i chartInterval) complete() bool {
	return i.scopeComplete && i.identities > 0 && i.completeIDs == i.identities && !i.overflow
}

// A replacement series discards its projection. Only provider labels and
// quota visibility can change the uninspected rows of a held grid.
type chartSceneKey struct {
	width, quota uint16
	from, to     int
	axis         [3]string
}
type chartProjection struct {
	scene     *sparkScene
	key       chartSceneKey
	title     string
	starts    []int64
	scale     uint64
	selection chartSelection
	display   chartDisplay
	data      sparkData
}

type observedSeries struct {
	projection *chartProjection
	drivers    []string
	grid       chartGrid
	buckets    []chartInterval
}

// projectSeries is rate::series::project: interval totals over the held
// rings, or over each member's retained rollup for ranges past an hour.
func projectSeries(grid chartGrid, rates []*boardRate, expected []string, several map[string]bool) *observedSeries {
	wanted := map[string]bool{}
	for _, id := range expected {
		wanted[id] = true
	}
	members := map[string]*rateMember{}
	for _, rate := range rates {
		for _, id := range sortedKeys(rate.members) {
			if !wanted[id] {
				continue
			}
			candidate := rate.members[id]
			if old, ok := members[id]; !ok || rankCompare(seriesRank(candidate, grid), seriesRank(old, grid)) > 0 {
				members[id] = candidate
			}
		}
	}
	buckets := make([]chartInterval, grid.count())
	for index := range buckets {
		from := grid.start() + int64(index)*int64(grid.eachMS)
		buckets[index] = chartInterval{fromMS: from, toMS: from + int64(grid.eachMS), providers: map[string]*big.Int{},
			identities: len(wanted), sourceIdentityMS: new(big.Int), scopeComplete: true}
	}
	drivers := map[string]bool{}
	for _, id := range sortedKeys(members) {
		member := members[id]
		for index, evidence := range seriesIntervals(member, grid) {
			bucket := &buckets[index]
			bucket.boundaryCut = bucket.boundaryCut || evidence.cut
			if evidence.sourceDuration {
				bucket.durationIdentities++
				bucket.sourceIdentityMS.Add(bucket.sourceIdentityMS, new(big.Int).SetUint64(evidence.coveredMS))
			}
			if evidence.sourceDuration && evidence.coveredMS == grid.eachMS && !evidence.gap && !evidence.cut {
				bucket.completeIDs++
			}
			if !evidence.known {
				continue
			}
			bucket.observedIdentities++
			for _, driver := range sortedU16(evidence.providers) {
				name, ok := member.nameOf(driver, several)
				if !ok {
					continue
				}
				if bucket.providers[name] == nil {
					bucket.providers[name] = new(big.Int)
				}
				bucket.providers[name].Add(bucket.providers[name], new(big.Int).SetUint64(evidence.providers[driver]))
			}
			if bucket.tokens == nil {
				bucket.tokens = new(big.Int)
			}
			bucket.tokens.Add(bucket.tokens, new(big.Int).SetUint64(evidence.tokens))
		}
		if member.currentDriver != nil {
			if name, ok := member.nameOf(*member.currentDriver, several); ok {
				drivers[name] = true
			}
		}
	}
	for _, bucket := range buckets {
		for name := range bucket.providers {
			drivers[name] = true
		}
	}
	return &observedSeries{drivers: sortedKeys(drivers), grid: grid, buckets: buckets}
}

type seriesEvidence struct {
	tokens                          uint64
	providers                       map[uint16]uint64
	known, sourceDuration, gap, cut bool
	coveredMS                       uint64
}

// retained is the member's retained view when it answers exactly this grid.
func (g chartGrid) retained(member *rateMember) *rateRetained {
	if r := member.retained; r != nil && r.request.eachMS > 0 && g.eachMS%r.request.eachMS == 0 && r.request.rangeMS == g.rangeMS && int64(r.through) == g.throughMS {
		return r
	}
	return nil
}

func seriesIntervals(member *rateMember, grid chartGrid) []seriesEvidence {
	values := make([]seriesEvidence, grid.count())
	selected, splits := member.buckets, member.providerSplits
	if grid.rangeMS > 3_600_000 {
		retained := grid.retained(member)
		if retained == nil {
			return values
		}
		selected, splits = retained.buckets, retained.splits
	}
	for _, bucket := range selected {
		if bucket.history && bucket.sourceFrom == nil || bucket.slot == nil {
			continue
		}
		to := int64((*bucket.slot + 1) * rateSlotMS)
		from := to - int64(rateSlotMS)
		if bucket.sourceFrom != nil {
			from = int64(*bucket.sourceFrom)
		}
		if to <= from || to <= grid.start() || from >= grid.throughMS {
			continue
		}
		first := int(uint64(max(from, grid.start())-grid.start()) / grid.eachMS)
		last := int(uint64(min(to, grid.throughMS)-1-grid.start()) / grid.eachMS)
		if from < grid.start() || to > grid.throughMS || first != last {
			for index := first; index <= last; index++ {
				values[index].cut = true
			}
			continue
		}
		value := &values[first]
		value.gap = value.gap || bucket.gap
		value.known = value.known || bucket.evidence || bucket.tokens > 0
		value.tokens += bucket.tokens
		for driver, part := range providerTokensIn(bucket, splits) {
			if value.providers == nil {
				value.providers = map[uint16]uint64{}
			}
			value.providers[driver] += part
		}
		switch {
		case bucket.history && bucket.coveredMS != nil:
			value.sourceDuration = true
			value.known = value.known || *bucket.coveredMS > 0
			value.coveredMS += uint64(*bucket.coveredMS)
		case bucket.history:
			value.gap = true
		}
	}
	return values
}

type seriesRankKey struct {
	complete         bool
	covered, observe uint64
}

func seriesRank(member *rateMember, grid chartGrid) seriesRankKey {
	if grid.rangeMS > 3_600_000 {
		retained := grid.retained(member)
		if retained == nil {
			return seriesRankKey{}
		}
		key := seriesRankKey{complete: len(retained.buckets) == grid.count()}
		for _, bucket := range retained.buckets {
			if bucket.gap || bucket.coveredMS == nil || uint64(*bucket.coveredMS) != grid.eachMS {
				key.complete = false
			}
			if bucket.coveredMS != nil {
				key.covered += uint64(*bucket.coveredMS)
			}
			if bucket.evidence || bucket.tokens > 0 {
				key.observe++
			}
		}
		return key
	}
	reading, slots, ok := member.reading(uint64(grid.throughMS), TokenWindow(grid.rangeMS))
	if !ok {
		return seriesRankKey{}
	}
	return seriesRankKey{!reading.partial, slots, reading.span}
}

func rankCompare(a, b seriesRankKey) int {
	switch {
	case a.complete != b.complete:
		return map[bool]int{true: 1, false: -1}[a.complete]
	case a.covered != b.covered:
		return map[bool]int{true: 1, false: -1}[a.covered > b.covered]
	case a.observe != b.observe:
		return map[bool]int{true: 1, false: -1}[a.observe > b.observe]
	}
	return 0
}

func sortedU16[V any](values map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// nameOf is a ring driver's board name: the driver, or driver.account when
// the limits name several accounts for it.
func (m *rateMember) nameOf(id uint16, several map[string]bool) (string, bool) {
	if int(id) >= len(m.drivers) {
		return "", false
	}
	driver := m.drivers[id]
	if m.account != nil && m.account[0] == driver && several[driver] {
		return driver + "." + m.account[1], true
	}
	return driver, true
}

// chartSelection is the Each and Range of a chart in minutes.
type chartSelection struct{ eachMinutes, rangeMinutes uint32 }

var (
	chartEach  = []uint32{5, 15, 30, 60, 120, 360, 720, 1_440}
	chartRange = []uint32{1, 5, 10, 30, 60, 180, 360, 1_440, 10_080, 43_200}
)

func defaultChartSelection() chartSelection { return chartSelection{5, 60} }

func eachChoices(rangeMinutes uint32) []uint32 {
	switch {
	case !slices.Contains(chartRange, rangeMinutes):
		return nil
	case rangeMinutes < 60:
		return []uint32{1}
	}
	var choices []uint32
	for _, each := range chartEach {
		if each <= rangeMinutes {
			choices = append(choices, each)
		}
	}
	return choices
}

func (s chartSelection) validate() bool {
	return slices.Contains(chartRange, s.rangeMinutes) && s.eachMinutes <= s.rangeMinutes &&
		slices.Contains(eachChoices(s.rangeMinutes), s.eachMinutes) && s.rangeMinutes/s.eachMinutes <= 720
}

func (s chartSelection) bars() int { return int(s.rangeMinutes / s.eachMinutes) }

// chartEachSetting is Auto (0) or a fixed interval in minutes.
type chartEachSetting uint32

func (e chartEachSetting) resolve(rangeMinutes uint32, width int) chartSelection {
	var admitted []uint32
	for _, each := range eachChoices(rangeMinutes) {
		if (chartSelection{each, rangeMinutes}).validate() {
			admitted = append(admitted, each)
		}
	}
	if e != 0 {
		// The closest admitted interval; ties prefer the coarser one.
		best := admitted[0]
		distance := func(a uint32) uint32 {
			if a > uint32(e) {
				return a - uint32(e)
			}
			return uint32(e) - a
		}
		for _, each := range admitted[1:] {
			if distance(each) < distance(best) || distance(each) == distance(best) && each > best {
				best = each
			}
		}
		return chartSelection{best, rangeMinutes}
	}
	for _, each := range admitted {
		if rangeMinutes/each <= uint32(max(width, 1)) {
			return chartSelection{each, rangeMinutes}
		}
	}
	return chartSelection{admitted[len(admitted)-1], rangeMinutes}
}

func chartInterval_(minutes uint32) string {
	switch {
	case minutes%1_440 == 0:
		return fmt.Sprintf("%dd", minutes/1_440)
	case minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}

func chartRangeLabel(minutes uint32) string {
	if minutes == 1 {
		return "60s"
	}
	if minutes == 1_440 {
		return "1d"
	}
	return chartInterval_(minutes)
}

func chartAxis(minutes uint32) [3]string {
	unit, suffix := uint32(1), "m"
	switch {
	case minutes <= 60:
	case minutes <= 1_440:
		unit, suffix = 60, "h"
	default:
		unit, suffix = 1_440, "d"
	}
	label := func(divisor uint32) string {
		half := ""
		if minutes%divisor != 0 {
			half = ".5"
		}
		return fmt.Sprintf("−%d%s%s", minutes/divisor, half, suffix)
	}
	start := label(unit)
	if minutes == 1 {
		return [3]string{"−60s", "−30s", "now"}
	}
	if minutes == 1_440 {
		start = "−1d"
	}
	return [3]string{start, label(2 * unit), "now"}
}

func chartShare(amount, total *big.Int) string {
	if total.Sign() == 0 {
		return "0%"
	}
	percent := new(big.Int).Div(new(big.Int).Mul(amount, big.NewInt(100)), total)
	if amount.Sign() > 0 && percent.Sign() == 0 {
		return "<1%"
	}
	return percent.String() + "%"
}

// chartSummary is the band's title: a lower bound when evidence is partial.
func chartSummary(observed *observedSeries, minutes uint32) string {
	reading := "—"
	var total *big.Int
	partial := false
	for _, bucket := range observed.buckets {
		if bucket.tokens != nil {
			if total == nil {
				total = new(big.Int)
			}
			total.Add(total, bucket.tokens)
		}
		partial = partial || !bucket.complete()
	}
	if total != nil {
		reading = formatTokens(total)
		if partial {
			reading = "~" + reading
		}
	}
	return fmt.Sprintf("Usage · last %s · %s tok", chartRangeLabel(minutes), reading)
}

// sparkRows returns shared rows. Viewport slicing and styling belong to
// the painter's copy. Hovering a bucket leaves the overview intact.
func (a *boardApp) sparkRows(inspected *chartInterval) sparkData {
	series, selection := a.chart.observed, a.chart.selection
	display := a.chartDisplay()
	p := series.projection
	if p == nil || p.selection != selection || !maps.Equal(p.display.names, display.names) || !maps.Equal(p.display.drivers, display.drivers) {
		data := chartSparkData(series, selection, display)
		starts := make([]int64, len(series.buckets))
		for i, b := range series.buckets {
			starts[i] = b.fromMS
		}
		p = &chartProjection{selection: selection, display: display, data: data, title: chartSummary(series, selection.rangeMinutes), starts: starts, scale: sparkScale(data.rows)}
		series.projection = p
	}
	if inspected == nil {
		return p.data
	}
	// Inspection changes the two numeric labels, never bar geometry.
	data := p.data
	data.rows = slices.Clone(data.rows)
	sum := new(big.Int)
	for _, part := range inspected.providers {
		sum.Add(sum, part)
	}
	for i := range data.rows {
		row := &data.rows[i]
		row.total, row.share = "—", "—"
		if inspected.tokens == nil {
			continue
		}
		amount := inspected.providers[row.driver]
		if !row.quota {
			amount = new(big.Int).Sub(inspected.tokens, sum)
		} else if amount == nil {
			amount = new(big.Int)
		}
		prefix := ""
		if !inspected.complete() {
			prefix = "~"
		}
		row.total, row.share = prefix+formatTokens(amount), prefix+chartShare(amount, inspected.tokens)
	}
	return data
}

// chartSparkData is project::spark_rows over the display series.
func chartSparkData(observed *observedSeries, selection chartSelection, display chartDisplay) sparkData {
	drivers := append([]string(nil), observed.drivers...)
	for driver := range display.drivers {
		if !slices.Contains(drivers, driver) {
			drivers = append(drivers, driver)
		}
	}
	var total *big.Int
	parts := map[string]*big.Int{}
	for _, bucket := range observed.buckets {
		if bucket.tokens != nil {
			if total == nil {
				total = new(big.Int)
			}
			total.Add(total, bucket.tokens)
		}
		for driver, tokens := range bucket.providers {
			if parts[driver] == nil {
				parts[driver] = new(big.Int)
				if !slices.Contains(drivers, driver) {
					drivers = append(drivers, driver)
				}
			}
			parts[driver].Add(parts[driver], tokens)
		}
	}
	slices.Sort(drivers)
	nameWidth := uint16(8)
	for _, name := range display.names {
		nameWidth = max(nameWidth, uint16(min(utf8.RuneCountInString(name), 24)))
	}
	data := sparkData{nameWidth: nameWidth, shareCaption: "% of all", showAxis: true, axis: chartAxis(selection.rangeMinutes),
		buckets: len(observed.buckets), noData: total == nil}
	sum := new(big.Int)
	for _, part := range parts {
		sum.Add(sum, part)
	}
	names := make([]*string, 0, len(drivers)+1)
	for index := range drivers {
		names = append(names, &drivers[index])
	}
	if total != nil && total.Cmp(sum) > 0 {
		names = append(names, nil)
	}
	for _, driver := range names {
		var amount *big.Int
		if total != nil {
			if driver == nil {
				amount = new(big.Int).Sub(total, sum)
			} else if parts[*driver] != nil {
				amount = parts[*driver]
			} else {
				amount = new(big.Int)
			}
		}
		row := sparkRow{name: "unknown", total: "—", share: "—", muted: driver == nil, quota: driver != nil}
		if driver != nil {
			row.name, row.driver = capitalize(*driver), *driver
			if name, ok := display.names[*driver]; ok {
				row.name = name
			}
		}
		for _, bucket := range observed.buckets {
			if bucket.tokens == nil || !bucket.tokens.IsUint64() {
				row.values = append(row.values, nil)
				continue
			}
			value := uint64(0)
			if driver == nil {
				known := uint64(0)
				for _, part := range bucket.providers {
					known += part.Uint64()
				}
				if bucket.tokens.Uint64() > known {
					value = bucket.tokens.Uint64() - known
				}
			} else if part := bucket.providers[*driver]; part != nil {
				value = part.Uint64()
			}
			row.values = append(row.values, &value)
		}
		if amount != nil {
			row.total, row.share = formatTokens(amount), chartShare(amount, total)
		}
		data.rows = append(data.rows, row)
	}
	return data
}

// usageChart is the session chart controller (overview/chart/host.rs State).
type usageChart struct {
	// dropdown is the open Range or Time-per-bar menu; controlHits are the
	// header triggers it anchors to.
	dropdown    *chartDropdown
	controlHits map[string]tui.Rect
	controls    chipLayout
	// hover is the bar under the pointer; pinned is a clicked bar's start.
	hover        *int
	pinned       *int64
	selection    chartSelection
	each         chartEachSetting
	viewportFrom *int
	viewport     int
	observed     *observedSeries
	remembered   []string
	reservedRows uint16
	quotaWindow  quotaWindow
}

func newUsageChart() *usageChart { return &usageChart{selection: defaultChartSelection()} }

// restoreControls applies a remembered range and interval.
func (c *usageChart) restoreControls(rangeMinutes uint32, each chartEachSetting) {
	if !slices.Contains(chartRange, rangeMinutes) {
		return
	}
	c.each = each
	c.selection = each.resolve(rangeMinutes, c.viewport)
	c.observed, c.viewportFrom = nil, nil
	c.hover, c.pinned = nil, nil
}

// scroll moves the viewport by delta bars; the newest edge follows new bars.
func (c *usageChart) scroll(total, delta int) {
	start, end := c.window(total)
	newest := max(total-(end-start), 0)
	next := min(max(start+delta, 0), newest)
	c.viewportFrom = nil
	if next < newest {
		c.viewportFrom = &next
	}
}

func (c *usageChart) window(total int) (int, int) {
	count := min(max(c.viewport, 1), total)
	start := total - count
	if c.viewportFrom != nil {
		start = min(*c.viewportFrom, total-count)
	}
	return start, start + count
}

func (a *boardApp) refreshChart(now uint64) {
	chart := a.chart
	grid, err := newChartGrid(uint64(chart.selection.eachMinutes)*60_000, uint64(chart.selection.rangeMinutes)*60_000, now)
	if err != nil {
		panic(err)
	}
	if chart.observed == nil || chart.observed.grid != grid {
		roster := &a.snapshot().Roster
		var rates []*boardRate
		if a.view != nil {
			if a.history.meter != nil {
				rates = append(rates, a.history.meter.rate)
			}
			for _, name := range sortedKeys(a.view.homeRate) {
				if meter := a.homeMeter(name); meter != nil && a.view.homeRate[name].settings.Enabled {
					rates = append(rates, meter.rate)
				}
			}
		}
		if grid.rangeMS > liveHourMS && a.activityData.retained != nil {
			rates = append(rates, a.activityData.retained)
		}
		// Several accounts per driver come from the limits standings.
		observed := projectSeries(grid, rates, sortedKeys(roster.Members), nil)
		for index := range observed.buckets {
			observed.buckets[index].scopeComplete = roster.Observation == ObservationComplete && roster.MembershipComplete
		}
		chart.observed = observed
	}
}

func (a *boardApp) resolveChart(width uint16, now uint64) {
	a.refreshChart(now)
	plot, _ := sparkPlotLayout(width, a.sparkRows(nil), a.tab == TabAgents && a.quotasVisible())
	a.chart.viewport = plot
	if next := a.chart.each.resolve(a.chart.selection.rangeMinutes, plot); next != a.chart.selection {
		a.chart.selection = next
		a.chart.observed, a.chart.viewportFrom = nil, nil
	}
	a.refreshChart(now)
}

// reserveOverviewRows holds room for the providers once seen.
func (a *boardApp) reserveOverviewRows() uint16 {
	chart := a.chart
	data := a.sparkRows(nil)
	displayed := uint16(min(max(len(data.rows), 1), maxRememberedRows))
	first := uint16(2)
	if len(chart.remembered) > 0 {
		first = uint16(len(chart.remembered))
	}
	chart.reservedRows = max(chart.reservedRows, displayed, first)
	snapshot := a.snapshot()
	if !data.noData && !a.view.historyPending && snapshot != nil && snapshot.Roster.Observation == ObservationComplete {
		chart.remembered = nil
		for _, row := range data.rows[:min(len(data.rows), int(displayed))] {
			chart.remembered = append(chart.remembered, row.name)
		}
	}
	return chart.reservedRows + 4
}

// overviewDemand is the Usage band's rows at this size.
func (a *boardApp) overviewDemand(width, height uint16, now uint64) uint16 {
	if width == 0 || height <= 7 {
		return 0
	}
	a.resolveChart(width, now)
	// The live dashboard already shows provider usage above the workspace.
	if a.tab == TabAgents && a.instruments(a.screen) {
		return 1
	}
	rows := a.reserveOverviewRows()
	if width >= 40 && height >= rows+7 {
		return rows
	}
	return 1
}

// chartHeader paints the title and the Range and Each triggers.
func (a *boardApp) chartHeader(buffer *tui.Buffer, area tui.Rect, title string) {
	interval := chartInterval_(a.chart.selection.eachMinutes)
	each := interval + " per bar"
	if a.chart.each == 0 {
		each += " (auto)"
	}
	choices := []chipChoice{
		{id: "range", text: " Range " + chartRangeLabel(a.chart.selection.rangeMinutes) + " ▾ ", gap: "  ", actionable: true},
		{id: "each", text: " " + each + " ▾ ", gap: " ", actionable: true},
	}
	choiceWidth := func() int {
		width := 0
		for _, choice := range choices {
			width += clistyle.DisplayWidth(choice.text + choice.gap)
		}
		return width
	}
	width := choiceWidth()
	rows := min(area.Height, 1)
	a.chart.controlHits = map[string]tui.Rect{}
	if clistyle.DisplayWidth(title)+width+1 > int(area.Width) && a.instruments(a.screen) && a.tab == TabAgents {
		choices[1].text = " " + interval + "/bar ▾ "
		width = choiceWidth()
		if clistyle.DisplayWidth(title)+width+1 > int(area.Width) {
			choices[0].text = " " + chartRangeLabel(a.chart.selection.rangeMinutes) + " ▾ "
			width = choiceWidth()
		}
		// The first dropdown still shows the window in a narrow split.
		if clistyle.DisplayWidth(title)+width+1 > int(area.Width) {
			if _, reading, ok := strings.Cut(strings.TrimPrefix(title, "Usage · last "), " · "); ok {
				title = "Usage · " + reading
				if clistyle.DisplayWidth(title)+width+1 > int(area.Width) {
					title = reading
				}
			}
		}
	}
	if clistyle.DisplayWidth(title)+width+1 > int(area.Width) {
		whole := tui.Rect{X: area.X, Y: area.Y, Width: area.Width, Height: rows}
		tui.PaintLeft(buffer, whole, tui.StyledLine(fit(title, int(area.Width)), a.role(clistyle.RoleMuted)))
		if !whole.IsEmpty() {
			a.chart.controlHits["controls"] = whole
		}
		return
	}
	if a.chart.dropdown != nil {
		choices[a.chart.dropdown.focus].cursor = a.focused() == PaneRows
	}
	controlsWidth := min(uint16(width), area.Width)
	controls := tui.NewRect(area.Right()-controlsWidth, area.Y, controlsWidth, rows)
	titleArea := tui.NewRect(area.X, area.Y, satSub16(area.Width, uint16(width)+1), rows)
	if rest, ok := cutPrefix(title, "Usage"); ok {
		tui.PaintLeft(buffer, titleArea, tui.LineFromSpans(tui.StyledSpan("Usage", a.role(clistyle.RoleText).WithModifier(tui.ModifierBold)), tui.StyledSpan(rest, a.role(clistyle.RoleMuted))))
	} else {
		tui.PaintLeft(buffer, titleArea, tui.StyledLine(fit(title, int(titleArea.Width)), a.role(clistyle.RoleMuted)))
	}
	idle := inputFieldStyle(a.look, false)
	toolbar := a.tab == TabAgents && a.instruments(a.screen)
	if toolbar {
		idle = a.role(clistyle.RoleText)
	}
	// The two unlabeled header controls share a relative layout across
	// wheel frames. Repaint styles and publish absolute hits every time.
	layout := &a.chart.controls
	if layout.width != controls.Width || layout.height != controls.Height || !slices.Equal(layout.choices, choices) {
		*layout = layoutChips(controls, []chipGroup{{choices: choices}})
	}
	for _, hit := range a.paintChipLayout(buffer, controls, *layout, idle, a.chart.dropdown != nil) {
		a.chart.controlHits[hit.id] = hit.area
		if toolbar && !a.modalOpen() && hit.area.Width >= 2 {
			buffer.SetStyle(tui.NewRect(hit.area.Right()-2, hit.area.Y, 1, 1), a.role(clistyle.RoleAccent))
		}
		if !a.modalOpen() && !a.searching && a.toolbarHover == hit.area {
			buffer.SetStyle(hit.area, a.look.keycap(true).WithModifier(tui.ModifierUnderlined))
		}
	}
}

func inputFieldStyle(look Look, focused bool) tui.Style {
	fill := look.role(clistyle.RoleTrack)
	if focused {
		fill = look.role(clistyle.RoleSelection)
	}
	if fill.HasBg {
		return look.role(clistyle.RoleText).WithBg(fill.Bg)
	}
	return look.role(clistyle.RoleText).WithModifier(tui.ModifierReversed)
}

// renderUsagePanel paints the Agents Usage band.
func (a *boardApp) renderUsagePanel(buffer *tui.Buffer, area tui.Rect, now uint64) {
	if area.IsEmpty() || a.snapshot() == nil {
		return
	}
	a.refreshChart(now)
	data := a.sparkRows(nil)
	painted := uint16(1)
	if !a.view.historyPending && area.Width >= 40 {
		if plot, _ := sparkPlotLayout(area.Width, data, a.tab == TabAgents && a.quotasVisible()); plot > 0 && area.Height >= 1+sparkRowsFor(data) {
			painted = a.paintChart(buffer, area, now)
		} else {
			a.chartHeader(buffer, area, a.chart.observed.projection.title)
		}
	} else {
		// The pending history rows join with the history reader.
		a.chartHeader(buffer, area, a.chart.observed.projection.title)
	}
	if a.tab == TabAgents && area.Height > painted+1 {
		setRegionStyle(buffer, tui.NewRect(area.X, area.Y+painted, area.Width, area.Height-painted-1), a.role(clistyle.RoleDim))
	}
}

func (a *boardApp) paintChart(buffer *tui.Buffer, area tui.Rect, now uint64) uint16 {
	a.resolveChart(area.Width, now)
	selected := a.chart.selectedBar()
	a.sparkRows(nil)
	title := a.chart.observed.projection.title
	var inspected *chartInterval
	if selected != nil {
		inspected = &a.chart.observed.buckets[*selected]
		title = chartReadout(*inspected, a.zone())
	}
	a.chartHeader(buffer, area, title)
	rows := a.sparkRows(inspected)
	if inspected == nil {
		rows.rows = slices.Clone(rows.rows)
	}
	_, quotaWidth := sparkPlotLayout(area.Width, rows, a.tab == TabAgents && a.quotasVisible())
	var quotas []*tui.Line
	for _, row := range rows.rows {
		if !row.quota || quotaWidth == 0 {
			continue
		}
		line := quotaUsageRow(a.quotaProjection(row.driver), a.nowMS, quotaWidth, a.look)
		quotas = append(quotas, &line)
	}
	scale := a.chart.observed.projection.scale
	from, to := a.chart.window(rows.buckets)
	for index := range rows.rows {
		rows.rows[index].values = rows.rows[index].values[from:to]
	}
	rows.buckets = to - from
	starts := a.chart.observed.projection.starts
	rows.axis = axisLabels(a.chart.selection.rangeMinutes, a.chart.selection.eachMinutes, starts, from, to, a.zone())
	if from > 0 {
		rows.axis[0] = "  " + rows.axis[0]
	}
	if to < len(a.chart.observed.buckets) {
		rows.axis[2] += "  "
	}
	if selected != nil && *selected >= from && *selected < to {
		// A label under the inspected bar's marker yields to it.
		drawn := a.chart.viewport
		marker := barCenter(drawn, to-from, *selected-from)
		lengths := [3]int{utf8.RuneCountInString(rows.axis[0]), utf8.RuneCountInString(rows.axis[1]), utf8.RuneCountInString(rows.axis[2])}
		starts := [3]int{0, max(drawn-lengths[1], 0) / 2, max(drawn-lengths[2], 0)}
		for index := range rows.axis {
			if marker >= starts[index] && marker < starts[index]+lengths[index] {
				rows.axis[index] = ""
			}
		}
	}
	for i, row := range rows.rows {
		driver, _, _ := strings.Cut(row.driver, ".")
		rows.rows[i].providerStyle = a.groupStyle(driver)
	}
	// Quotas and hit targets are painted anew. The compiled bar layout
	// depends on the visible grid and the resolved provider colours.
	p := a.chart.observed.projection
	key := chartSceneKey{width: area.Width, quota: quotaWidth, from: from, to: to, axis: rows.axis}
	scene := p.scene
	if inspected != nil || scene == nil || p.key != key || !slices.EqualFunc(scene.providers, rows.rows, func(x, y sparkRow) bool { return x.providerStyle == y.providerStyle }) {
		var err error
		scene, err = newSparkScene(rows, area.Width, quotaWidth, scale, false)
		if err != nil {
			panic(err)
		}
		if inspected == nil {
			p.scene, p.key = scene, key
		}
	}
	plot := tui.NewRect(area.X, area.Y+1, area.Width, scene.rows)
	layer := tui.EmptyBuffer(plot)
	hits, err := scene.paint(layer, a.look, quotas, nil)
	if err != nil {
		panic(err)
	}
	for _, hit := range hits {
		if len(hit.ID) > 0 && strings.HasPrefix(hit.ID[len(hit.ID)-1], "quota-") {
			a.addHit(tui.NewRect(uint16(hit.Rect.X), uint16(hit.Rect.Y), uint16(hit.Rect.Width), 1), hitQuota, 0)
		}
	}
	column := a.markSelected(layer, hits, from, selected)
	for _, hit := range hits {
		if len(hit.ID) == 0 || hit.ID[len(hit.ID)-1] != "time-ticks" || hit.Rect.Width == 0 {
			continue
		}
		// Older or newer bars past the window: arrows at the axis edges.
		y, x := uint16(hit.Rect.Y), uint16(hit.Rect.X)
		right := x + uint16(hit.Rect.Width) - 1
		// An inspected edge bar keeps its marker; the arrow moves into the gutter.
		if from > 0 {
			edge := x
			if column != nil && *column == x {
				edge = x - 1
			}
			layer.At(edge, y).SetSymbol("◂")
		}
		if to < len(a.chart.observed.buckets) {
			edge := right
			if column != nil && *column == right {
				edge = right + 1
			}
			layer.At(edge, y).SetSymbol("▸")
		}
	}
	if quotaWidth > 0 {
		for _, hit := range hits {
			if len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == "heading-quota" {
				rect := tui.NewRect(uint16(hit.Rect.X)+3, uint16(hit.Rect.Y), quotaWidth, 1).Intersect(plot)
				a.paintQuotaControls(layer, rect)
			}
		}
	}
	for y := plot.Y; y < plot.Bottom(); y++ {
		for x := plot.X; x < plot.Right(); x++ {
			if buffer.Area.Contains(tui.Position{X: x, Y: y}) {
				*buffer.At(x, y) = *layer.At(x, y)
			}
		}
	}
	return plot.Bottom() - area.Y
}

// setRegionStyle is ratatui Buffer::set_style over area.
func setRegionStyle(buffer *tui.Buffer, area tui.Rect, style tui.Style) {
	area = area.Intersect(buffer.Area)
	for y := area.Y; y < area.Bottom(); y++ {
		for x := area.X; x < area.Right(); x++ {
			buffer.At(x, y).SetStyle(style)
		}
	}
}

// chartDisplay adds the limit standings' drivers to the Agents Usage band,
// named by their account where a driver has several.
type chartDisplay struct {
	drivers map[string]bool
	names   map[string]string
}

func (a *boardApp) chartDisplay() chartDisplay {
	display := chartDisplay{drivers: map[string]bool{}, names: map[string]string{}}
	if a.tab != TabAgents || !a.quotasVisible() {
		return display
	}
	for _, standing := range a.limits {
		name := standing.provider.boardName()
		if standing.provider.namesAccount() {
			display.names[name] = standing.provider.label()
		}
		display.drivers[name] = true
	}
	return display
}

// axisLabels are the time labels under a chart's bars: the range's relative
// ticks for a whole short range, otherwise the window's start, middle and end.
func axisLabels(rangeMinutes, eachMinutes uint32, starts []int64, from, to int, zone *time.Location) [3]string {
	if rangeMinutes <= 1_440 && from == 0 && to == len(starts) {
		return chartAxis(rangeMinutes)
	}
	at := func(index int) string {
		if index == len(starts) {
			return "now"
		}
		layout := "15:04"
		if uint32(to-from)*eachMinutes >= 1_440 {
			layout = "Jan 2"
		}
		return time.UnixMilli(starts[index]).In(zone).Format(layout)
	}
	return [3]string{at(from), at((from + to) / 2), at(to)}
}

// zone is the person's zone for chart times; UTC when it is unknown.
func (a *boardApp) zone() *time.Location {
	if a.localZone != nil {
		return a.localZone
	}
	return time.UTC
}

// selectedBar is the pinned bar, else the hovered one.
func (c *usageChart) selectedBar() *int {
	if c.observed == nil {
		return nil
	}
	if c.pinned != nil {
		for index, bucket := range c.observed.buckets {
			if bucket.fromMS == *c.pinned {
				return &index
			}
		}
		return nil
	}
	if c.hover != nil && *c.hover < len(c.observed.buckets) {
		return c.hover
	}
	return nil
}

func barCenter(track, buckets, index int) int {
	start := track * index / buckets
	return start + (track*(index+1)/buckets-start)/2
}

// markSelected fills the inspected bar's column and marks the axis under it.
func (a *boardApp) markSelected(buffer *tui.Buffer, hits []tui.PaintHit, from int, selected *int) *uint16 {
	if selected == nil {
		return nil
	}
	var column *uint16
	for _, hit := range hits {
		if len(hit.ID) == 0 {
			continue
		}
		_, suffix, ok := strings.Cut(hit.ID[len(hit.ID)-1], "bar-")
		index, err := strconv.Atoi(suffix)
		if !ok || err != nil || from+index != *selected {
			continue
		}
		rect := tui.NewRect(uint16(hit.Rect.X), uint16(hit.Rect.Y), uint16(hit.Rect.Width), uint16(hit.Rect.Height))
		fill := tui.NewStyle().WithModifier(tui.ModifierReversed)
		if selection := a.look.selection(); selection.HasBg {
			fill = tui.NewStyle().WithBg(selection.Bg)
		}
		buffer.SetStyle(rect, fill)
		x := rect.X + rect.Width/2
		column = &x
	}
	if column != nil {
		for _, hit := range hits {
			if len(hit.ID) > 0 && hit.ID[len(hit.ID)-1] == "time-ticks" {
				buffer.At(*column, uint16(hit.Rect.Y)).SetSymbol("▲")
			}
		}
	}
	return column
}

// chartReadout is the inspected bar's span in the person's zone and its total.
func chartReadout(reading chartInterval, zone *time.Location) string {
	from, to := time.UnixMilli(reading.fromMS).In(zone), time.UnixMilli(reading.toMS).In(zone)
	amount := "—"
	if reading.tokens != nil {
		amount = formatTokens(reading.tokens)
		if !reading.complete() {
			amount = "~" + amount
		}
	}
	end := to.Format("Jan 2 15:04")
	if from.Format("2006-01-02") == to.Format("2006-01-02") {
		end = to.Format("15:04")
	}
	return from.Format("Jan 2 15:04") + "–" + end + " · " + amount + " tok"
}
