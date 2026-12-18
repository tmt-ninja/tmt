package ops

import (
	"math/bits"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Labels a tmt extension supplies for member rows (labels.rs) and Digest's
// typed status v1 projection (labels/digest.rs). Ops shows what a source
// decided and recalculates nothing; a malformed answer leaves labels
// unavailable. Reading sources off the paint path joins with the run loop.

// DigestWindow is the Digest tab's per-viewer window.
type DigestWindow int

const (
	DigestDay DigestWindow = iota
	DigestWeek
	DigestMonth
)

func parseDigestWindow(value string) (DigestWindow, bool) {
	switch value {
	case "24h", "1d":
		return DigestDay, true
	case "7d":
		return DigestWeek, true
	case "30d":
		return DigestMonth, true
	}
	return DigestDay, false
}

func (w DigestWindow) argument() string { return [...]string{"24h", "7d", "30d"}[w] }
func (w DigestWindow) label() string    { return [...]string{"1d", "7d", "30d"}[w] }
func (w DigestWindow) tokRange() TokRange {
	return [...]TokRange{TokDay, TokWeek, TokMonth}[w]
}

const (
	labelsVersion    = 1
	maxSourceLabels  = 3
	maxLabelChars    = 48
	digestMaxText    = 512
	maxPricedModels  = 64
	labelValueMarker = "{value}"
)

// suppliedLabel is one chip as its source supplied it.
type suppliedLabel struct {
	text   string
	role   clistyle.Role
	action *labelChoose
}

type labelRows map[string][]suppliedLabel

type labelSnapshot struct {
	rows   labelRows
	digest *digestStatus
	stale  bool
}

type labelSource struct {
	name     string
	snapshot labelSnapshot
}

// suppliedLabels are the labels of every available source, in configuration order.
type suppliedLabels struct {
	sources []labelSource
	settled [3]*settledReport
	// digestSource: 0 absent, 1 loading, 2 checked.
	digestSource int
}

func parseLabelSnapshot(source string, document any) (labelSnapshot, bool) {
	rows, ok := parseLabelRows(source, document)
	if !ok {
		return labelSnapshot{}, false
	}
	return labelSnapshot{rows: rows, digest: digestStatusFromSource(source, document, rows)}, true
}

// labelsFromDocument is one source's held answer.
func labelsFromDocument(source string, document any, stale bool) suppliedLabels {
	snapshot, ok := parseLabelSnapshot(source, document)
	if !ok {
		return suppliedLabels{}
	}
	snapshot.stale = stale
	supplied := suppliedLabels{sources: []labelSource{{source, snapshot}}}
	if source == "digest" {
		supplied.digestSource = 2
	}
	return supplied
}

type sourcedLabel struct {
	source string
	label  suppliedLabel
}

// of is an identity's labels, each with its source.
func (s *suppliedLabels) of(identity string) []sourcedLabel {
	var labels []sourcedLabel
	for _, source := range s.sources {
		for _, label := range source.snapshot.rows[identity] {
			labels = append(labels, sourcedLabel{source.name, label})
		}
	}
	return labels
}

// digest is the Digest projection and whether it is retained after a failed read.
func (s *suppliedLabels) digest() (*digestStatus, bool, bool) {
	for _, source := range s.sources {
		if source.snapshot.digest != nil {
			return source.snapshot.digest, source.snapshot.stale, true
		}
	}
	return nil, false, false
}

func (s *suppliedLabels) settledReport(window DigestWindow) *settledReport {
	return s.settled[window]
}

func parseLabelRows(source string, document any) (labelRows, bool) {
	if version, ok := U64(Path(document, "version")); !ok || version != labelsVersion {
		return nil, false
	}
	members, ok := Arr(Path(document, "members"))
	if !ok {
		return nil, false
	}
	rows := labelRows{}
	for _, member := range members {
		id, ok := Str(Path(member, "identityId"))
		if !ok {
			continue
		}
		labels, ok := parseMemberLabels(source, member)
		if !ok {
			continue
		}
		if _, held := rows[id]; !held {
			rows[id] = labels
		}
	}
	return rows, true
}

func parseMemberLabels(source string, member any) ([]suppliedLabel, bool) {
	values, ok := Arr(Path(member, "labels"))
	if !ok || len(values) > maxSourceLabels {
		return nil, false
	}
	labels := make([]suppliedLabel, 0, len(values))
	for _, value := range values {
		label, ok := parseSuppliedLabel(source, value)
		if !ok {
			return nil, false
		}
		labels = append(labels, label)
	}
	return labels, true
}

func parseSuppliedLabel(source string, value any) (suppliedLabel, bool) {
	text, ok := Str(Path(value, "text"))
	if !ok || text == "" || utf8.RuneCountInString(text) > maxLabelChars || hasControl(text, "") {
		return suppliedLabel{}, false
	}
	color, _ := Str(Path(value, "colorClass"))
	role, ok := map[string]clistyle.Role{"text": clistyle.RoleText, "dim": clistyle.RoleDim, "muted": clistyle.RoleMuted, "waiting": clistyle.RoleWaiting}[color]
	if !ok {
		return suppliedLabel{}, false
	}
	label := suppliedLabel{text: text, role: role}
	if action, ok := parseLabelChoose(source, Path(value, "action")); ok {
		label.action = action
	}
	return label, true
}

type labelOffer struct{ label, value string }

// labelChoose is a label's one action: choosing a value for a setting.
type labelChoose struct {
	options []labelOffer
	current string
	argv    []string
}

func parseLabelChoose(namespace string, action any) (*labelChoose, bool) {
	if kind, _ := Str(Path(action, "kind")); kind != "choose" {
		return nil, false
	}
	elements, _ := Arr(Path(action, "argv"))
	if len(elements) == 0 {
		return nil, false
	}
	argv := make([]string, 0, len(elements))
	whole, mentioned := 0, 0
	for _, element := range elements {
		text, ok := Str(element)
		if !ok || strings.ContainsRune(text, 0) {
			return nil, false
		}
		if text == labelValueMarker {
			whole++
		}
		if strings.Contains(text, labelValueMarker) {
			mentioned++
		}
		argv = append(argv, text)
	}
	if argv[0] != namespace {
		return nil, false
	}
	for _, element := range argv {
		if otherPlaceholder(element) {
			return nil, false
		}
	}
	if whole != 1 || mentioned != 1 {
		return nil, false
	}
	values, _ := Arr(Path(action, "options"))
	if len(values) == 0 {
		return nil, false
	}
	var options []labelOffer
	for _, value := range values {
		label, ok1 := Str(Path(value, "label"))
		offered, ok2 := Str(Path(value, "value"))
		if !ok1 || !ok2 || label == "" || hasControl(label, "") || offered == "" || strings.ContainsRune(offered, 0) {
			return nil, false
		}
		options = append(options, labelOffer{label, offered})
	}
	current, ok := Str(Path(action, "current"))
	if !ok {
		return nil, false
	}
	for _, option := range options {
		if option.value == current {
			return &labelChoose{options: options, current: current, argv: argv}, true
		}
	}
	return nil, false
}

// argvFor is the argv that applies value, the one placeholder replaced whole.
func (c *labelChoose) argvFor(value string) ([]string, bool) {
	if strings.ContainsRune(value, 0) {
		return nil, false
	}
	argv := make([]string, len(c.argv))
	for i, element := range c.argv {
		if element == labelValueMarker {
			element = value
		}
		argv[i] = element
	}
	return argv, true
}

func otherPlaceholder(element string) bool {
	if element == labelValueMarker || len(element) < 3 || element[0] != '{' || element[len(element)-1] != '}' {
		return false
	}
	for _, c := range element[1 : len(element)-1] {
		if !(c < 128 && (unicode.IsLetter(c) || unicode.IsDigit(c)) || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

type digestMode int

const (
	digestAuto digestMode = iota
	digestInterval
	digestOff
)

type digestSavingsBucket struct {
	fromMS, toMS uint64
	tokens       *uint64
	complete     bool
}

type digestCost struct {
	usdMicros, modelObservedAtMS uint64
	modelID, pricingVersion      string
	perMillionInput              uint64
}

type digestPercent struct {
	basisPoints       uint16
	avoided, observed uint64
	fromMS, throughMS uint64
}

type digestSavings struct {
	method            string
	window            DigestWindow
	fromMS, throughMS uint64
	tokens            *uint64
	complete          bool
	gap               *string
	cost              *digestCost
	percent           *digestPercent
	series            []digestSavingsBucket
}

type digestLastDelivery struct{ settledAtMS, messages, batches uint64 }

type digestMember struct {
	name                          string
	mode                          digestMode
	intervalMS                    *uint64
	memberSetting                 bool // settingSource member, else default
	settingValue                  string
	setByIdentityID               *string
	setAtMS                       *uint64
	heldCount, statsObservedAtMS  *uint64
	oldestHeldAgeMS, nextSendAtMS *uint64
	nextEligibleAtMS              *uint64
	lastDelivery                  *digestLastDelivery
	delivery                      digestDelivery
	autoCaps                      *[2]uint64
	timeToSendMS                  *uint64
	savings                       *digestSavings
}

type digestPricedModel struct {
	modelID         string
	effectiveFrom   *string
	perMillionInput uint64
	source          string
}

type digestPricing struct {
	version, asOf, basis string
	origin               string
	models               []digestPricedModel
}

type digestStatus struct {
	observedAtMS uint64
	members      map[string]digestMember
	global       *struct {
		enabled bool
		text    string
	}
	tick    *struct{ lastAtMS *uint64 }
	pricing *digestPricing
}

func digestNumber(value any) (uint64, bool) {
	n, ok := U64(value)
	return n, ok && n <= rateSafe
}

// digestField is a present field's value; ok is false when it is absent.
func digestField(row any, field string) (any, bool) {
	object, ok := row.(*Object)
	if !ok {
		return nil, false
	}
	value := object.Get(field)
	if value == nil {
		return nil, object.Has(field)
	}
	return value, true
}

// digestNullable is a field that must be present: null or a number.
func digestNullable(row any, field string) (*uint64, bool) {
	value, present := digestField(row, field)
	if !present {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	n, ok := digestNumber(value)
	return &n, ok
}

func statusText(value any) (string, bool) {
	text, ok := Str(value)
	return text, ok && text != "" && utf8.RuneCountInString(text) <= digestMaxText && !hasControl(text, "")
}

func digestIdentity(value any) (string, bool) {
	id, ok := Str(value)
	return id, ok && uuidLike(id) && strings.ToLower(id) == id
}

func digestStatusFromSource(source string, document any, rows labelRows) *digestStatus {
	if version, _ := U64(Path(document, "version")); source != "digest" || version != 1 {
		return nil
	}
	observed, present := digestField(document, "observedAtMs")
	observedAt, ok := digestNumber(observed)
	if !present || !ok {
		return nil
	}
	values, ok := Arr(Path(document, "members"))
	if !ok {
		return nil
	}
	status := &digestStatus{observedAtMS: observedAt, members: map[string]digestMember{}}
	for _, row := range values {
		value, _ := digestField(row, "identityId")
		id, ok := digestIdentity(value)
		if _, labelled := rows[id]; !ok || !labelled {
			return nil
		}
		if _, held := status.members[id]; held {
			return nil
		}
		member, ok := parseDigestMember(row)
		if !ok {
			return nil
		}
		status.members[id] = member
	}
	if tick, present := digestField(document, "tick"); present {
		last, ok := digestNullable(tick, "lastAtMs")
		if !ok {
			return nil
		}
		status.tick = &struct{ lastAtMS *uint64 }{last}
	}
	if global, present := digestField(document, "global"); present {
		enabled, ok1 := Bool(Path(global, "enabled"))
		text, ok2 := statusText(Path(global, "text"))
		if ok1 && ok2 {
			status.global = &struct {
				enabled bool
				text    string
			}{enabled, text}
		}
	}
	if pricing, present := digestField(document, "pricing"); present {
		status.pricing = parseDigestPricing(pricing)
	}
	return status
}

func parseDigestMember(row any) (digestMember, bool) {
	var m digestMember
	var ok bool
	mode, _ := Str(Path(row, "mode"))
	switch mode {
	case "auto":
		m.mode = digestAuto
	case "interval":
		m.mode = digestInterval
	case "off":
		m.mode = digestOff
	default:
		return m, false
	}
	if m.intervalMS, ok = digestNullable(row, "intervalMs"); !ok {
		return m, false
	}
	if m.mode == digestInterval && (m.intervalMS == nil || *m.intervalMS == 0) || m.mode != digestInterval && m.intervalMS != nil {
		return m, false
	}
	switch source, _ := Str(Path(row, "settingSource")); source {
	case "default":
	case "member":
		m.memberSetting = true
	default:
		return m, false
	}
	if m.settingValue, ok = Str(Path(row, "settingValue")); !ok || m.settingValue == "" || hasControl(m.settingValue, "") ||
		!m.memberSetting != (m.settingValue == "default") {
		return m, false
	}
	if m.memberSetting {
		switch m.mode {
		case digestAuto:
			ok = m.settingValue == "auto"
		case digestOff:
			ok = m.settingValue == "off"
		default:
			ok = m.settingValue != "auto" && m.settingValue != "off"
		}
		if !ok {
			return m, false
		}
	}
	if value, present := digestField(row, "setByIdentityId"); present {
		id, ok := digestIdentity(value)
		if !ok {
			return m, false
		}
		m.setByIdentityID = &id
	}
	if value, present := digestField(row, "setAtMs"); present {
		at, ok := digestNumber(value)
		if !ok {
			return m, false
		}
		m.setAtMS = &at
	}
	if !m.memberSetting && (m.setByIdentityID != nil || m.setAtMS != nil) {
		return m, false
	}
	if m.nextSendAtMS, ok = digestNullable(row, "nextSendAtMs"); !ok {
		return m, false
	}
	if m.timeToSendMS, ok = digestNullable(row, "timeToSendMs"); !ok {
		return m, false
	}
	if m.heldCount, ok = digestNullable(row, "heldCount"); !ok {
		return m, false
	}
	if (m.mode == digestOff || m.heldCount != nil && *m.heldCount == 0) && (m.nextSendAtMS != nil || m.timeToSendMS != nil) {
		return m, false
	}
	if m.name, ok = Str(Path(row, "name")); !ok {
		return m, false
	}
	if m.statsObservedAtMS, ok = digestNullable(row, "statsObservedAtMs"); !ok {
		return m, false
	}
	optional := func(field string) *uint64 {
		if n, ok := digestNumber(Path(row, field)); ok {
			return &n
		}
		return nil
	}
	m.oldestHeldAgeMS, m.nextEligibleAtMS = optional("oldestHeldAgeMs"), optional("nextEligibleAtMs")
	m.delivery = parseDelivery(Path(row, "delivery"))
	if delivery := Path(row, "lastDelivery"); delivery != nil {
		at, ok1 := digestNumber(Path(delivery, "settledAtMs"))
		messages, ok2 := digestNumber(Path(delivery, "messages"))
		batches, ok3 := digestNumber(Path(delivery, "batches"))
		if ok1 && ok2 && ok3 {
			m.lastDelivery = &digestLastDelivery{at, messages, batches}
		}
	}
	if caps := Path(row, "autoCaps"); caps != nil {
		wait, ok1 := digestNumber(Path(caps, "maxWaitMs"))
		count, ok2 := digestNumber(Path(caps, "maxCount"))
		if ok1 && ok2 {
			m.autoCaps = &[2]uint64{wait, count}
		}
	}
	if savings := Path(row, "savings"); savings != nil {
		m.savings = parseDigestSavings(savings)
	}
	return m, true
}

type digestDelivery struct {
	state, reason string
	since, limit  uint64
}

// Ignore unrecognized optional delivery evidence without losing the row.
func parseDelivery(value any) digestDelivery {
	state, _ := Str(Path(value, "state"))
	reason, hasReason := Str(Path(value, "reason"))
	since, ok := digestNullable(value, "failingSinceMs")
	limit, valid := digestNullable(value, "limitMs")
	if !hasReason || !ok || !valid {
		return digestDelivery{}
	}
	d := digestDelivery{state: state, reason: reason}
	if state == "none" && reason == "off" && since == nil {
		return d
	}
	if limit == nil || *limit == 0 {
		return digestDelivery{}
	}
	d.limit = *limit
	if since != nil {
		d.since = *since
	}
	switch state {
	case "late":
		if since != nil && d.explanation() != "" {
			return d
		}
	case "unknown":
		if reason == "no_tick" || reason == "no_data" {
			return d
		}
	case "ok":
		if reason == "" || reason == "not_deliverable" {
			return d
		}
	}
	return digestDelivery{}
}

func (d digestDelivery) explanation() string {
	switch d.reason {
	case "not_idle":
		return "Agent not idle"
	case "unavailable":
		return "Core could not reach the agent"
	case "uncertain":
		return "Last hand-over unconfirmed"
	case "error":
		return "Delivery error"
	}
	return ""
}

func parseDigestSavings(value any) *digestSavings {
	var s digestSavings
	var ok bool
	if s.method, ok = Str(Path(value, "method")); !ok || s.method == "" {
		return nil
	}
	window, _ := Str(Path(value, "window"))
	if s.window, ok = parseDigestWindow(window); !ok {
		return nil
	}
	from, present1 := digestField(value, "fromMs")
	through, present2 := digestField(value, "throughMs")
	var ok1, ok2 bool
	s.fromMS, ok1 = digestNumber(from)
	s.throughMS, ok2 = digestNumber(through)
	if !present1 || !present2 || !ok1 || !ok2 || s.fromMS > s.throughMS {
		return nil
	}
	if s.tokens, ok = digestNullable(value, "estimatedInputTokensAvoided"); !ok {
		return nil
	}
	if s.complete, ok = Bool(Path(value, "complete")); !ok {
		return nil
	}
	gap, present := digestField(value, "gap")
	if !present {
		return nil
	}
	if gap != nil {
		text, ok := Str(gap)
		if !ok || text == "" {
			return nil
		}
		s.gap = &text
	}
	if s.gap != nil && s.tokens != nil || s.complete && (s.gap != nil || s.tokens == nil) {
		return nil
	}
	if cost := Path(value, "cost"); cost != nil && s.tokens != nil {
		s.cost = parseDigestCost(cost)
	}
	if percent := Path(value, "percent"); percent != nil && s.complete {
		s.percent = parseDigestPercent(percent)
	}
	if series := Path(value, "series"); series != nil {
		s.series = parseSavingsSeries(series)
	}
	return &s
}

func parseSavingsSeries(value any) []digestSavingsBucket {
	rows, ok := Arr(value)
	if !ok || len(rows) != 7 && len(rows) != 24 && len(rows) != 30 {
		return nil
	}
	var buckets []digestSavingsBucket
	var last *uint64
	for _, row := range rows {
		fromValue, ok1 := digestField(row, "fromMs")
		toValue, ok2 := digestField(row, "toMs")
		from, ok3 := digestNumber(fromValue)
		to, ok4 := digestNumber(toValue)
		tokens, ok5 := digestNullable(row, "estimatedInputTokensAvoided")
		complete, ok6 := Bool(Path(row, "complete"))
		gap, ok7 := digestField(row, "gap")
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 || to <= from || last != nil && *last != from ||
			complete && (tokens == nil || gap != nil) || gap != nil && tokens != nil {
			return nil
		}
		last = &to
		buckets = append(buckets, digestSavingsBucket{from, to, tokens, complete})
	}
	return buckets
}

func parseDigestCost(value any) *digestCost {
	if lower, present := digestField(value, "lowerBound"); !present || lower != false {
		return nil
	}
	var c digestCost
	var ok [5]bool
	c.usdMicros, ok[0] = digestNumber(Path(value, "usdMicros"))
	c.modelID, ok[1] = statusText(Path(value, "modelId"))
	c.modelObservedAtMS, ok[2] = digestNumber(Path(value, "modelObservedAtMs"))
	c.pricingVersion, ok[3] = statusText(Path(value, "pricingVersion"))
	c.perMillionInput, ok[4] = digestNumber(Path(value, "usdMicrosPerMillion", "input"))
	for _, good := range ok {
		if !good {
			return nil
		}
	}
	return &c
}

func parseDigestPercent(value any) *digestPercent {
	var p digestPercent
	var ok [5]bool
	p.avoided, ok[0] = digestNumber(Path(value, "estimatedInputTokensAvoided"))
	p.observed, ok[1] = digestNumber(Path(value, "observedInputTokens"))
	p.fromMS, ok[2] = digestNumber(Path(value, "fromMs"))
	p.throughMS, ok[3] = digestNumber(Path(value, "throughMs"))
	points, good := digestNumber(Path(value, "basisPoints"))
	ok[4] = good && points <= 0xffff
	for _, good := range ok {
		if !good {
			return nil
		}
	}
	p.basisPoints = uint16(points)
	if computed, ok := basisPointsOf(p.avoided, p.observed); p.fromMS >= p.throughMS || !ok || computed != p.basisPoints {
		return nil
	}
	return &p
}

func basisPointsOf(avoided, observed uint64) (uint16, bool) {
	total := avoided + observed
	if total < avoided || total > rateSafe || total == 0 {
		return 0, false
	}
	ratio := mulDivRound(avoided, total)
	return uint16(ratio), ratio <= 10_000
}

// mulDivRound is (avoided*20_000 + total) / (total*2) without overflow.
func mulDivRound(avoided, total uint64) uint64 {
	hi, lo := bits.Mul64(avoided, 20_000)
	lo, carry := bits.Add64(lo, total, 0)
	quotient, _ := bits.Div64(hi+carry, lo, total*2)
	return quotient
}

func parseDigestPricing(value any) *digestPricing {
	models, ok := Arr(Path(value, "models"))
	if !ok || len(models) == 0 || len(models) > maxPricedModels {
		return nil
	}
	pricing := &digestPricing{}
	seen := map[[2]string]bool{}
	for _, model := range models {
		var row digestPricedModel
		if from, present := digestField(model, "effectiveFrom"); present && from != nil {
			day, ok := statusText(from)
			if !ok {
				return nil
			}
			row.effectiveFrom = &day
		}
		var ok [3]bool
		row.modelID, ok[0] = statusText(Path(model, "modelId"))
		row.perMillionInput, ok[1] = digestNumber(Path(model, "usdMicrosPerMillion", "input"))
		row.source, ok[2] = statusText(Path(model, "source"))
		if !ok[0] || !ok[1] || !ok[2] {
			return nil
		}
		key := [2]string{row.modelID, "\x00"}
		if row.effectiveFrom != nil {
			key[1] = *row.effectiveFrom
		}
		if seen[key] {
			return nil
		}
		seen[key] = true
		pricing.models = append(pricing.models, row)
	}
	var good [3]bool
	pricing.version, good[0] = statusText(Path(value, "version"))
	pricing.asOf, good[1] = statusText(Path(value, "asOf"))
	pricing.basis, good[2] = statusText(Path(value, "basis"))
	if !good[0] || !good[1] || !good[2] {
		return nil
	}
	if origin, _ := Str(Path(value, "origin")); origin == "fetched" || origin == "cached" || origin == "built-in" {
		pricing.origin = origin
	}
	return pricing
}

type shownPrice struct {
	model  digestPricedModel
	starts *string // set when no rate is in force yet
}

// shown is each model's rate in force today, else its first dated rate.
func (p *digestPricing) shown(today string) []shownPrice {
	var shown []shownPrice
	held := map[string]bool{}
	less := func(a, b *string) bool { return a == nil && b != nil || a != nil && b != nil && *a < *b }
	for _, model := range p.models {
		if held[model.modelID] {
			continue
		}
		held[model.modelID] = true
		var current, first *digestPricedModel
		for i := range p.models {
			row := &p.models[i]
			if row.modelID != model.modelID {
				continue
			}
			if (row.effectiveFrom == nil || *row.effectiveFrom <= today) && (current == nil || !less(row.effectiveFrom, current.effectiveFrom)) {
				current = row
			}
			if first == nil || less(row.effectiveFrom, first.effectiveFrom) {
				first = row
			}
		}
		if current != nil {
			shown = append(shown, shownPrice{model: *current})
		} else {
			shown = append(shown, shownPrice{model: *first, starts: first.effectiveFrom})
		}
	}
	return shown
}

func utcDay(ms uint64) string {
	return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02")
}

// savingsValuation is a summed cost or percent, or the conflict that
// prevents summing it.
type savingsValuation struct {
	value    *uint64
	included int
	conflict bool
}

type savingsSummary struct {
	tokens                       *uint64
	included, total              int
	earliestFromMS, latestFromMS *uint64
	cost, percent                savingsValuation
}

// summarizeSavings sums the identities' context-input savings in a window.
func summarizeSavings(status *digestStatus, stale, held bool, identities []string, window DigestWindow) savingsSummary {
	unique := map[string]bool{}
	for _, id := range identities {
		unique[id] = true
	}
	summary := savingsSummary{total: len(unique)}
	if !held || stale || status == nil {
		return summary
	}
	ids := sortedKeys(unique)
	sum, overflow := uint64(0), false
	var costs []*digestCost
	var percents []*digestPercent
	for _, id := range ids {
		member, ok := status.members[id]
		if !ok || member.savings == nil || member.savings.method != "context-input-avoided-v1" || member.savings.window != window {
			continue
		}
		savings := member.savings
		if savings.cost != nil {
			costs = append(costs, savings.cost)
		}
		if savings.percent != nil {
			percents = append(percents, savings.percent)
		}
		if savings.tokens == nil {
			continue
		}
		summary.included++
		if next := sum + *savings.tokens; next < sum || next > rateSafe {
			overflow = true
		} else {
			sum = next
		}
		if summary.earliestFromMS == nil || savings.fromMS < *summary.earliestFromMS {
			summary.earliestFromMS = ptr(savings.fromMS)
		}
		if summary.latestFromMS == nil || savings.fromMS > *summary.latestFromMS {
			summary.latestFromMS = ptr(savings.fromMS)
		}
	}
	if summary.included > 0 && !overflow {
		summary.tokens = &sum
	}
	summary.cost = savingsValuation{included: len(costs)}
	for i := 1; i < len(costs); i++ {
		summary.cost.conflict = summary.cost.conflict || costs[i-1].pricingVersion != costs[i].pricingVersion
	}
	if !summary.cost.conflict && len(costs) > 0 {
		total, bad := uint64(0), false
		for _, cost := range costs {
			next := total + cost.usdMicros
			bad = bad || next < total
			total = next
		}
		if !bad && total <= rateSafe {
			summary.cost.value = &total
		}
	}
	summary.percent = savingsValuation{included: len(percents)}
	for i := 1; i < len(percents); i++ {
		a, b := percents[i-1], percents[i]
		summary.percent.conflict = summary.percent.conflict || a.fromMS != b.fromMS || a.throughMS != b.throughMS
	}
	if !summary.percent.conflict && len(percents) > 0 {
		avoided, observed, bad := uint64(0), uint64(0), false
		for _, percent := range percents {
			nextAvoided, nextObserved := avoided+percent.avoided, observed+percent.observed
			bad = bad || nextAvoided < avoided || nextObserved < observed
			avoided, observed = nextAvoided, nextObserved
		}
		if points, ok := basisPointsOf(avoided, observed); !bad && ok {
			value := uint64(points)
			summary.percent.value = &value
		}
	}
	return summary
}

type settledCounts struct {
	reasons           map[string]uint64
	p90MS, maximumMS  *uint64
	idle, measured    uint64
	medianMS          *uint64
	messages, batches uint64
	complete          bool
}

// settledReport is Digest's settled delivery report for one window.
type settledReport struct {
	members map[string]settledCounts
	stale   bool
}

func settledReportFromDocument(window DigestWindow, document any) *settledReport {
	version, _ := U64(Path(document, "version"))
	since, _ := Str(Path(document, "since"))
	from, ok1 := digestNumber(Path(document, "fromMs"))
	through, ok2 := digestNumber(Path(document, "throughMs"))
	rows, ok3 := Arr(Path(document, "members"))
	if version != 1 || since != window.argument() || !ok1 || !ok2 || from > through || !ok3 {
		return nil
	}
	report := &settledReport{members: map[string]settledCounts{}}
	for _, row := range rows {
		id, ok := digestIdentity(Path(row, "id"))
		if !ok {
			continue
		}
		messages, ok1 := digestNumber(Path(row, "messages"))
		batches, ok2 := digestNumber(Path(row, "actual", "deliveries"))
		if !ok1 || !ok2 || batches > messages {
			continue
		}
		complete, _ := Bool(Path(row, "coverage", "complete"))
		incomplete, ok3 := U64(Path(row, "excluded", "incomplete"))
		clock, ok4 := U64(Path(row, "excluded", "clock"))
		if _, held := report.members[id]; held {
			return nil
		}
		counts := settledCounts{messages: messages, batches: batches, complete: complete && ok3 && incomplete == 0 && ok4 && clock == 0}
		if delay, ok := digestNumber(Path(row, "actual", "delayMs", "median")); ok && batches > 0 {
			counts.medianMS = &delay
			if p90, ok := digestNumber(Path(row, "actual", "delayMs", "p90")); ok && p90 >= delay {
				counts.p90MS = &p90
				if maximum, ok := digestNumber(Path(row, "actual", "delayMs", "max")); ok && maximum >= p90 {
					counts.maximumMS = &maximum
				}
			}
		}
		if rules, ok := Path(row, "actual", "byRule").(*Object); ok {
			remaining := batches
			reasons := map[string]uint64{}
			for _, k := range rules.Keys() {
				n, good := digestNumber(rules.Get(k))
				if !good || n > remaining {
					reasons = nil
					break
				}
				if n > 0 {
					reasons[k] = n
				}
				remaining -= n
			}
			if remaining == 0 {
				counts.reasons = reasons
			}
		}
		// Work already in progress can absorb more messages. Only the
		// phase-qualified subset measures wakes. The result can be negative.
		idle, okI := digestNumber(Path(row, "measuredSavedBasis", "idleArrivals"))
		measured, okM := digestNumber(Path(row, "measuredSavedBasis", "deliveries"))
		net, okN := I64(Path(row, "measuredSaved"))
		if okI && okM && okN && measured > 0 && measured <= batches && idle <= messages && net == int64(idle)-int64(measured) {
			counts.idle, counts.measured = idle, measured
		}
		report.members[id] = counts
	}
	return report
}

// replaceSettled keeps a failed read's previous report, marked stale.
func (s *suppliedLabels) replaceSettled(window DigestWindow, report *settledReport) {
	if report != nil {
		s.settled[window] = report
	} else if previous := s.settled[window]; previous != nil {
		previous.stale = true
	}
}

// An identity may be linked to multiple squads. Sum it once. Do not
// average member medians or substitute messages minus batches for wakes.
func (r *settledReport) counts(ids []string) (settledCounts, bool) {
	if r == nil || r.stale {
		return settledCounts{}, false
	}
	var c settledCounts
	c.complete = true
	seen := make(map[string]bool, len(ids))
	found := false
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		row, ok := r.members[id]
		if !ok {
			c.complete = false
			continue
		}
		found = true
		if row.messages > rateSafe-c.messages {
			return settledCounts{}, false
		}
		c.messages += row.messages
		c.batches += row.batches
		c.measured += row.measured
		c.idle += row.idle
		c.medianMS, c.p90MS, c.maximumMS = row.medianMS, row.p90MS, row.maximumMS
		c.complete = c.complete && row.complete
	}
	if len(seen) != 1 {
		c.medianMS, c.p90MS, c.maximumMS = nil, nil, nil
	}
	return c, found
}
