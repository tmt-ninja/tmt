package ops

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The board's limits sampler (board/limits.rs Sampler, limits/accounts.rs,
// observation.rs, listing.rs, footer.rs and store.rs record/save). It runs
// on the read lane with each view read; paint and input only hold the
// standings it returns.

const (
	// footerReadEvery: reading a pane costs a subprocess, and its footer
	// changes only when the session does.
	footerReadEvery = 60 * time.Second
	// footerCaptureLines: the statusline is the pane's last lines.
	footerCaptureLines = "12"
	// footerMaxCandidates: panes tried per footer read, freshest first.
	footerMaxCandidates = 3
	limitsKeepMS        = 8 * 24 * limitHourMS
	limitsBucketMS      = uint64(10 * 60_000)
	limitsSaveEveryMS   = uint64(5 * 60_000)
	maxSafeInteger      = uint64(9_007_199_254_740_991)
)

// limitAccount is the account Core names in rateLimits.account (#5274).
type limitAccount struct{ key, label string }

func readLimitAccount(value any) (limitAccount, bool) {
	key, hasKey := Str(Path(value, "key"))
	label, hasLabel := Str(Path(value, "label"))
	return limitAccount{key, label}, hasKey && hasLabel && validAccountKey(key) && validAccountLabel(label)
}

func providerFromDriver(id string) (limitProvider, bool) {
	return limitProvider{driver: id}, validDriver(id)
}

func (p limitProvider) withAccount(account limitAccount) limitProvider {
	return limitProvider{driver: p.driver, accountKey: account.key, hasAccount: true, label: account.label}
}

func safeU64(value any) (uint64, bool) {
	n, ok := U64(value)
	return n, ok && n >= 1 && n <= maxSafeInteger
}

// readLimitReport is observation.rs Report::read: one bad window or a
// malformed account rejects the whole report.
func readLimitReport(value any) (*limitReport, *limitAccount, bool) {
	observed, ok := safeU64(Path(value, "observedAtMs"))
	if !ok {
		return nil, nil, false
	}
	raw, ok := Arr(Path(value, "windows"))
	if !ok || len(raw) < 1 || len(raw) > 2 {
		return nil, nil, false
	}
	report := &limitReport{observedAtMs: observed}
	for _, window := range raw {
		minutes, okMinutes := safeU64(Path(window, "windowMinutes"))
		used, okUsed := asF64(Path(window, "usedPercent"))
		resets, okResets := safeU64(Path(window, "resetsAtMs"))
		if !okMinutes || !okUsed || used < 0 || used > 100 || !okResets {
			return nil, nil, false
		}
		report.windows = append(report.windows, limitPoint{observedAtMs: observed, windowMinutes: minutes, usedPercent: used, resetsAtMs: resets})
	}
	for i := 1; i < len(report.windows); i++ {
		if report.windows[i-1].windowMinutes >= report.windows[i].windowMinutes {
			return nil, nil, false
		}
	}
	var account *limitAccount
	if object, isObject := value.(*Object); isObject && object.Get("account") != nil {
		named, ok := readLimitAccount(object.Get("account"))
		if !ok {
			return nil, nil, false
		}
		account = &named
	}
	return report, account, true
}

// reading is Current::reading: a reported weekly window, with its short one.
func (c *limitCurrent) reading() *limitReading {
	if c.kind != currentReported {
		return nil
	}
	weekly := c.report.window(quotaWeekly)
	if weekly == nil {
		return nil
	}
	reading := limitReading{observedAtMs: c.report.observedAtMs, weekly: weekly.balance()}
	if short := c.report.window(quotaShort); short != nil {
		reading.short = ptr(short.balance())
	}
	return &reading
}

// accountLimit is one row of Core's consumption.limits.
type accountLimit struct {
	provider limitProvider
	current  limitCurrent
}

// readLimitAccounts is accounts.rs Accounts::read: any malformed or mixed
// row rejects the document, so no account reads another's balance.
func readLimitAccounts(value any) ([]accountLimit, bool) {
	if _, ok := safeU64(Path(value, "observedAtMs")); !ok {
		return nil, false
	}
	rows, ok := Arr(Path(value, "accounts"))
	if !ok {
		return nil, false
	}
	accounts := []accountLimit{}
	for _, row := range rows {
		object, isObject := row.(*Object)
		driver, hasDriver := Str(Path(row, "driver"))
		if !isObject || !hasDriver {
			return nil, false
		}
		account, ok := readLimitAccount(Path(row, "account"))
		plain, valid := providerFromDriver(driver)
		if !ok || !valid || !object.Has("rateLimits") {
			return nil, false
		}
		provider := plain.withAccount(account)
		var current limitCurrent
		if limits := object.Get("rateLimits"); limits == nil {
			reason, _ := Str(object.Get("reason"))
			switch reason {
			case "none_observed":
				current.kind = currentWaiting
			case "expired":
				current.kind = currentExpired
			default:
				return nil, false
			}
		} else {
			report, named, ok := readLimitReport(limits)
			if source, _ := Str(Path(limits, "provider")); !ok || source != driver || named == nil || *named != account || object.Has("reason") {
				return nil, false
			}
			current = limitCurrent{kind: currentReported, report: report}
		}
		if slices.ContainsFunc(accounts, func(known accountLimit) bool { return known.provider.compare(provider) == 0 }) {
			return nil, false
		}
		accounts = append(accounts, accountLimit{provider, current})
	}
	return accounts, true
}

// listedProvider is a listing row's plain driver.
func listedProvider(row any) (limitProvider, bool) {
	id, ok := Str(Path(row, "resume", "driver"))
	if !ok {
		return limitProvider{}, false
	}
	return providerFromDriver(id)
}

// listedReading is listing.rs reading: the row's rateLimits as a reading in
// percent left, with the account it names.
func listedReading(limits any) (limitReading, *limitAccount, bool) {
	report, account, ok := readLimitReport(limits)
	if !ok {
		return limitReading{}, nil, false
	}
	weekly := report.window(quotaWeekly)
	if weekly == nil {
		return limitReading{}, nil, false
	}
	reading := limitReading{observedAtMs: report.observedAtMs, weekly: weekly.balance()}
	if short := report.window(quotaShort); short != nil {
		reading.short = ptr(short.balance())
	}
	return reading, account, reading.valid()
}

func listedIdentities(listed any) []any {
	rows, _ := Arr(Path(listed, "identities"))
	return rows
}

// providerSet holds providers in Provider order; adding an equal provider
// keeps the first, as a BTreeSet does.
type providerSet []limitProvider

func (s *providerSet) add(p limitProvider) {
	index, found := slices.BinarySearchFunc(*s, p, limitProvider.compare)
	if !found {
		*s = slices.Insert(*s, index, p)
	}
}

func (s providerSet) find(p limitProvider) (limitProvider, bool) {
	index, found := slices.BinarySearchFunc(s, p, limitProvider.compare)
	if !found {
		return limitProvider{}, false
	}
	return s[index], true
}

func (s providerSet) accounts(driver string) int {
	n := 0
	for _, p := range s {
		if p.driver == driver && p.hasAccount {
			n++
		}
	}
	return n
}

// presentLimits is listing.rs present: each listed session's driver, or the
// driver and the account its limits name.
func presentLimits(listed any) providerSet {
	var present providerSet
	for _, row := range listedIdentities(listed) {
		plain, ok := listedProvider(row)
		if !ok {
			continue
		}
		if _, account, ok := listedReading(Path(row, "resume", "consumption", "rateLimits")); ok && account != nil {
			plain = plain.withAccount(*account)
		}
		present.add(plain)
	}
	return present
}

// shownProviders is listing.rs providers: the live ones and the kept ones;
// a single account folds its plain driver, and with several the plain driver
// stays only while a live session names none.
func shownProviders(live providerSet, kept []limitProvider) providerSet {
	all := slices.Clone(live)
	for _, p := range kept {
		all.add(p)
	}
	var shown providerSet
	for _, p := range all {
		keep := p.hasAccount
		if !keep {
			switch all.accounts(p.driver) {
			case 0:
				keep = true
			case 1:
			default:
				_, keep = live.find(p)
			}
		}
		if keep {
			shown = append(shown, p)
		}
	}
	return shown
}

type reportedLimit struct {
	provider limitProvider
	reading  limitReading
}

// reportedLimits is listing.rs reported: the newest reading each provider's
// listed sessions report, keyed by provider; the newest carries its label.
func reportedLimits(listed any) map[string]reportedLimit {
	newest := map[string]reportedLimit{}
	for _, row := range listedIdentities(listed) {
		provider, ok := listedProvider(row)
		if !ok {
			continue
		}
		reading, account, ok := listedReading(Path(row, "resume", "consumption", "rateLimits"))
		if !ok {
			continue
		}
		if account != nil {
			provider = provider.withAccount(*account)
		}
		if known, held := newest[provider.key()]; held && known.reading.observedAtMs >= reading.observedAtMs {
			continue
		}
		newest[provider.key()] = reportedLimit{provider, reading}
	}
	return newest
}

// footerCandidate is a listed session whose pane may show the limits.
type footerCandidate struct {
	name         string
	observedAtMs uint64
}

type footerCandidates struct {
	provider   limitProvider
	candidates []footerCandidate
}

// footerCandidatesOf is listing.rs footer_candidates: active sessions that
// report usage, per provider, newest usage first.
func footerCandidatesOf(listed any) []footerCandidates {
	var found []footerCandidates
	for _, row := range listedIdentities(listed) {
		if Path(row, "presence") != "active" {
			continue
		}
		provider, ok := listedProvider(row)
		name, named := Str(Path(row, "name"))
		observed, observedOK := U64(Path(row, "resume", "usage", "observedAtMs"))
		if !ok || !named || name == "" || !observedOK || observed == 0 {
			continue
		}
		index, held := slices.BinarySearchFunc(found, provider, func(entry footerCandidates, p limitProvider) int { return entry.provider.compare(p) })
		if !held {
			found = slices.Insert(found, index, footerCandidates{provider: provider})
		}
		found[index].candidates = append(found[index].candidates, footerCandidate{name, observed})
	}
	for i := range found {
		slices.SortStableFunc(found[i].candidates, func(a, b footerCandidate) int {
			switch {
			case a.observedAtMs > b.observedAtMs:
				return -1
			case a.observedAtMs < b.observedAtMs:
				return 1
			}
			return strings.Compare(a.name, b.name)
		})
		found[i].candidates = found[i].candidates[:min(len(found[i].candidates), footerMaxCandidates)]
	}
	return found
}

// readFooterLimits is footer.rs read: the bottom-most statusline of the form
// `5h <left>% (<reset>)  7d <left>% (<reset>)`; anything else is no reading.
func readFooterLimits(capture string, observedAtMs uint64) (limitReading, bool) {
	lines := strings.Split(capture, "\n")
	line := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "5h ") && strings.Contains(lines[i], "7d ") {
			line = lines[i]
			break
		}
	}
	if line == "" {
		return limitReading{}, false
	}
	type slot struct {
		left    float64
		minutes uint64
		set     bool
	}
	var short, weekly slot
	words := strings.Fields(line)
	for i := 0; i < len(words); i++ {
		var target *slot
		switch words[i] {
		case "5h":
			target = &short
		case "7d":
			target = &weekly
		default:
			continue
		}
		if i+2 >= len(words) {
			return limitReading{}, false
		}
		left, okLeft := footerPercent(words[i+1])
		reset, okReset := footerMinutes(words[i+2])
		if !okLeft || !okReset || target.set {
			return limitReading{}, false
		}
		*target = slot{left, reset, true}
		i += 2
	}
	if !short.set || !weekly.set || short.minutes > 5*60 || weekly.minutes > weeklyMinutes {
		return limitReading{}, false
	}
	window := func(s slot) limitWindow {
		return limitWindow{left: s.left, resetsAtMs: max(observedAtMs+s.minutes*60_000, 1)}
	}
	reading := limitReading{observedAtMs: observedAtMs, weekly: window(weekly), short: ptr(window(short))}
	return reading, reading.valid()
}

// footerPercent reads `98.0%`: a plain decimal, no sign or exponent.
func footerPercent(word string) (float64, bool) {
	number, ok := strings.CutSuffix(word, "%")
	if !ok {
		return 0, false
	}
	digits := func(part string) bool {
		return part != "" && strings.Trim(part, "0123456789") == ""
	}
	whole, fraction, dotted := strings.Cut(number, ".")
	if !digits(whole) || dotted && (!digits(fraction) || strings.Contains(fraction, ".")) {
		return 0, false
	}
	value, ok := asF64(Number(number))
	return value, ok && value >= 0 && value <= 100
}

// footerMinutes reads `(4d03h)`, `(3h14m)` or `(45m)`: whole units in
// descending order.
func footerMinutes(word string) (uint64, bool) {
	inner, ok := strings.CutPrefix(word, "(")
	if !ok {
		return 0, false
	}
	if inner, ok = strings.CutSuffix(inner, ")"); !ok {
		return 0, false
	}
	total, rank, digits := uint64(0), 3, ""
	for _, ch := range inner {
		if ch >= '0' && ch <= '9' {
			digits += string(ch)
			continue
		}
		var next int
		var unit uint64
		switch ch {
		case 'd':
			next, unit = 2, 24*60
		case 'h':
			next, unit = 1, 60
		case 'm':
			next, unit = 0, 1
		default:
			return 0, false
		}
		if digits == "" || len(digits) > 4 || next >= rank {
			return 0, false
		}
		n, _ := U64(Number(digits))
		total += n * unit
		rank, digits = next, ""
	}
	return total, digits == "" && rank < 3
}

// record is Store::record: keeps a valid reading newer than the last one,
// one per ten-minute bucket, for eight days.
func (s *limitStore) record(p limitProvider, reading limitReading) {
	if !reading.valid() || !s.admits(p) {
		return
	}
	if p.hasAccount && s.labels[p.key()] != p.label {
		s.labels[p.key()] = p.label
		s.changed = true
	}
	index := s.find(p)
	if index < 0 {
		s.insert(p, nil)
		index = s.find(p)
	}
	samples := s.entries[index].readings
	if n := len(samples); n > 0 {
		last := samples[n-1]
		if reading.observedAtMs <= last.observedAtMs {
			return
		}
		if last.observedAtMs/limitsBucketMS == reading.observedAtMs/limitsBucketMS {
			samples = samples[:n-1]
		}
	}
	samples = append(samples, reading)
	oldest := satSub64(reading.observedAtMs, limitsKeepMS)
	samples = slices.DeleteFunc(samples, func(sample limitReading) bool { return sample.observedAtMs < oldest })
	s.entries[index].readings = samples
	s.changed = true
}

// keptProviders are the providers with a kept reading, each with the
// newest label Core reported.
func (s *limitStore) keptProviders() []limitProvider {
	var kept []limitProvider
	for _, entry := range s.entries {
		if len(entry.readings) == 0 {
			continue
		}
		provider := entry.provider
		if label, ok := s.labels[provider.key()]; ok && provider.hasAccount {
			provider.label = label
		}
		kept = append(kept, provider)
	}
	return kept
}

// document is the cache file the store reads back (store.rs document).
func (s *limitStore) document() *Object {
	providers, accounts := Obj(), Obj()
	for _, entry := range s.entries {
		rows := make([]any, 0, len(entry.readings))
		for _, r := range entry.readings {
			var shortLeft, shortReset any
			if r.short != nil {
				shortLeft, shortReset = formatF64(r.short.left), Num(r.short.resetsAtMs)
			}
			rows = append(rows, []any{Num(r.observedAtMs), formatF64(r.weekly.left), Num(r.weekly.resetsAtMs), shortLeft, shortReset})
		}
		providers.Set(entry.provider.key(), rows)
		if label, ok := s.labels[entry.provider.key()]; ok {
			accounts.Set(entry.provider.key(), label)
		}
	}
	document := Obj("version", Num(limitsVersion), "providers", providers)
	if accounts.Len() > 0 {
		document.Set("accounts", accounts)
	}
	return document
}

// saveIfDue writes the cache when something changed and the last write is
// old enough; a failed write keeps the samples and retries later.
func (s *limitStore) saveIfDue(nowMS uint64) {
	if !s.changed || satSub64(nowMS, s.savedAtMs) < limitsSaveEveryMS || s.directory == "" {
		return
	}
	if cacheReplace(filepath.Join(s.directory, limitsFile), []byte(Encode(s.document()))) == nil {
		s.changed, s.savedAtMs = false, nowMS
	}
}

// footerRead is the last time a provider's panes were read for their footer,
// with the newest session activity they had then.
type footerRead struct {
	at       time.Time
	newestMS uint64
}

// limitSampler is the read lane's sampling state. The history cache is read
// on the first sample, off the paint path.
type limitSampler struct {
	directory   string
	store       *limitStore
	footers     map[string]footerRead
	unsupported bool
}

func newLimitSampler(directory string) *limitSampler {
	return &limitSampler{directory: directory, footers: map[string]footerRead{}}
}

// readAccounts is accounts.rs Reader::read: Core's current account limits,
// none on a Core without consumption.limits; false when the read failed.
func (s *limitSampler) readAccounts(core *Core) ([]accountLimit, bool) {
	if s.unsupported {
		return nil, true
	}
	document, err := core.API("consumption.limits", Obj())
	if err != nil {
		if err.Code == "API_INPUT_INVALID" {
			s.unsupported = true
			return nil, true
		}
		return nil, false
	}
	return readLimitAccounts(document)
}

// captureFooter is a pane's recent output; --capture-only never hands the
// pane a retained Digest checklist, so a periodic read is not input.
func captureFooter(core *Core, name string) (string, bool) {
	document, err := core.JSON("check", name, "--capture-only", "--lines", footerCaptureLines)
	if err != nil {
		return "", false
	}
	return Str(Path(document, "output"))
}

// sample is refresh.rs home_usage's limits step: nil when neither the
// listing nor the account read gave anything, so the held standings stay.
func (s *limitSampler) sample(core *Core, listed any, nowMS uint64, now time.Time) []limitStanding {
	if _, ok := Arr(Path(listed, "identities")); !ok {
		listed = nil
	}
	accounts, ok := s.readAccounts(core)
	if !ok || listed == nil && accounts == nil {
		return nil
	}
	if listed == nil {
		listed = Obj("identities", []any{})
	}
	return s.sampleAccounts(listed, accounts, nowMS, now, func(name string) (string, bool) { return captureFooter(core, name) })
}

// sampleAccounts records what the listing, Core's accounts and the footers
// of providers that report nothing themselves show, then returns where each
// provider stands, in Provider order.
func (s *limitSampler) sampleAccounts(listed any, accounts []accountLimit, nowMS uint64, now time.Time, capture func(string) (string, bool)) []limitStanding {
	if s.store == nil {
		s.store = loadLimits(s.directory)
	}
	store := s.store
	ordered := orderedLimits(listed, accounts)
	for _, entry := range ordered {
		store.record(entry.provider, entry.reading)
	}
	for _, found := range footerCandidatesOf(listed) {
		// A driver whose sessions name an account reports its limits; a
		// footer is for the ones that do not.
		driver := found.provider.driver
		if slices.ContainsFunc(ordered, func(entry reportedLimit) bool { return entry.provider.driver == driver }) ||
			slices.ContainsFunc(accounts, func(account accountLimit) bool { return account.provider.driver == driver }) {
			continue
		}
		s.readFooter(found.provider, found.candidates, now, capture)
	}
	store.saveIfDue(nowMS)
	return store.standings(listed, accounts, ordered)
}

func orderedLimits(listed any, accounts []accountLimit) []reportedLimit {
	reported := reportedLimits(listed)
	for _, account := range accounts {
		delete(reported, account.provider.key())
		if reading := account.current.reading(); reading != nil {
			reported[account.provider.key()] = reportedLimit{account.provider, *reading}
		}
	}
	ordered := make([]reportedLimit, 0, len(reported))
	for _, entry := range reported {
		ordered = append(ordered, entry)
	}
	slices.SortFunc(ordered, func(a, b reportedLimit) int { return a.provider.compare(b.provider) })
	return ordered
}

// standings projects the cached provider labels and current account set without sampling panes or writing the cache.
func (store *limitStore) standings(listed any, accounts []accountLimit, ordered []reportedLimit) []limitStanding {
	present := presentLimits(listed)
	for _, account := range accounts {
		present.add(account.provider)
	}
	providers := shownProviders(present, store.keptProviders())
	// The newest label of each account: the kept one, then what the listing
	// and Core reported now.
	labels := map[string]string{}
	for _, p := range store.keptProviders() {
		if p.hasAccount {
			labels[p.key()] = p.label
		}
	}
	for _, entry := range ordered {
		if entry.provider.hasAccount {
			labels[entry.provider.key()] = entry.provider.label
		}
	}
	for _, account := range accounts {
		labels[account.provider.key()] = account.provider.label
	}
	standings := make([]limitStanding, 0, len(providers))
	for _, provider := range providers {
		several := providers.accounts(provider.driver) > 1
		if label, ok := labels[provider.key()]; ok {
			provider.label = label
		}
		standing := limitStanding{provider: boardProvider{limitProvider: provider, shown: provider.hasAccount && several, unknownAccount: !provider.hasAccount && several}}
		if index := slices.IndexFunc(accounts, func(account accountLimit) bool { return account.provider.compare(provider) == 0 }); index >= 0 {
			standing.current = &accounts[index].current
		}
		var history []limitReading
		// A driver with one account folds the readings it kept before
		// accounts were named into that account, so its pace survives.
		if standing.current == nil && provider.hasAccount && providers.accounts(provider.driver) == 1 {
			history = foldedReadings(store.history(provider.plain()), store.history(provider))
		} else {
			history = slices.Clone(store.history(provider))
		}
		if standing.current != nil {
			if reading := standing.current.reading(); reading != nil {
				history = slices.DeleteFunc(history, func(kept limitReading) bool { return kept.observedAtMs >= reading.observedAtMs })
				history = append(history, *reading)
			} else {
				history = nil
			}
		}
		if n := len(history); n > 0 {
			standing.latest = ptr(history[n-1])
		}
		standing.burn, standing.trend = limitPace(history)
		standing.rates = limitRatesOf(history)
		standings = append(standings, standing)
	}
	return standings
}

// readFooter reads the freshest pane of provider that shows the footer, if
// its sessions did anything since the last reading or attempt.
func (s *limitSampler) readFooter(provider limitProvider, candidates []footerCandidate, now time.Time, capture func(string) (string, bool)) {
	if len(candidates) == 0 {
		return
	}
	var stored uint64
	if history := s.store.history(provider); len(history) > 0 {
		stored = history[len(history)-1].observedAtMs
	}
	last, read := s.footers[provider.key()]
	// Nothing happened in any session since the last reading or attempt, so
	// the footers cannot have changed.
	if candidates[0].observedAtMs <= max(stored, last.newestMS) || read && now.Sub(last.at) < footerReadEvery {
		return
	}
	s.footers[provider.key()] = footerRead{at: now, newestMS: candidates[0].observedAtMs}
	for _, candidate := range candidates {
		if text, ok := capture(candidate.name); ok {
			if reading, ok := readFooterLimits(text, candidate.observedAtMs); ok {
				s.store.record(provider, reading)
				return
			}
		}
	}
}
