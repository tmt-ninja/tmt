package digestcmd

import (
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
)

type usageLimitAccount struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type usageLimitWindow struct {
	Minutes uint64
	Used    float64
	Reset   uint64
}

type usageLimitObservation struct {
	Provider string
	Account  *usageLimitAccount
	At       uint64
	Windows  []usageLimitWindow
}

func (account *usageLimitAccount) valid() bool {
	return account != nil && len(account.Key) == 12 &&
		strings.IndexFunc(account.Key, func(ch rune) bool {
			return !(ch >= '0' && ch <= '9') && !(ch >= 'a' && ch <= 'f')
		}) < 0 && len(account.Label) >= 1 && len(account.Label) <= 32 &&
		strings.IndexFunc(account.Label, func(ch rune) bool {
			return !(ch >= '0' && ch <= '9') && !(ch >= 'a' && ch <= 'z') && !(ch >= 'A' && ch <= 'Z') &&
				!strings.ContainsRune("._-", ch)
		}) < 0
}

func parseUsageLimits(raw json.RawMessage) *usageLimitObservation {
	var row struct {
		Provider string             `json:"provider"`
		Account  *usageLimitAccount `json:"account"`
		At       *uint64            `json:"observedAtMs"`
		Windows  []struct {
			Minutes *uint64  `json:"windowMinutes"`
			Used    *float64 `json:"usedPercent"`
			Reset   *uint64  `json:"resetsAtMs"`
		} `json:"windows"`
	}
	if json.Unmarshal(raw, &row) != nil || !usageName(row.Provider, 64, "-_", true) || !safeUsageNumbers(row.At) ||
		row.Windows == nil || (row.Account != nil && !row.Account.valid()) {
		return nil
	}
	result := &usageLimitObservation{Provider: row.Provider, Account: row.Account, At: *row.At,
		Windows: make([]usageLimitWindow, 0, len(row.Windows))}
	for _, window := range row.Windows {
		if !safeUsageNumbers(window.Minutes, window.Reset) || *window.Minutes == 0 ||
			window.Used == nil || *window.Used < 0 || *window.Used > 100 {
			return nil
		}
		result.Windows = append(result.Windows, usageLimitWindow{*window.Minutes, *window.Used, *window.Reset})
	}
	return result
}

type usageAccountAnswer struct {
	Provider string
	Account  usageLimitAccount
	Limits   *usageLimitObservation
	Reason   string
}

func usageLimitAnswers(data []byte) []usageAccountAnswer {
	var document struct {
		Accounts []json.RawMessage `json:"accounts"`
	}
	if json.Unmarshal(data, &document) != nil {
		return nil
	}
	var answers []usageAccountAnswer
	for _, raw := range document.Accounts {
		var row struct {
			Driver  string             `json:"driver"`
			Account *usageLimitAccount `json:"account"`
			Limits  json.RawMessage    `json:"rateLimits"`
			Reason  string             `json:"reason"`
		}
		if json.Unmarshal(raw, &row) != nil || !usageName(row.Driver, 64, "-_", true) || !row.Account.valid() {
			continue
		}
		if row.Limits == nil || string(row.Limits) == "null" {
			if row.Reason == "none_observed" || row.Reason == "expired" {
				answers = append(answers, usageAccountAnswer{Provider: row.Driver, Account: *row.Account, Reason: row.Reason})
			}
			continue
		}
		limits := parseUsageLimits(row.Limits)
		if limits != nil && limits.Provider == row.Driver && limits.Account != nil && *limits.Account == *row.Account {
			answers = append(answers, usageAccountAnswer{Provider: row.Driver, Account: *row.Account, Limits: limits})
		}
	}
	return answers
}

type usageLimit struct {
	Provider string             `json:"provider"`
	Minutes  uint64             `json:"windowMinutes"`
	Resets   uint64             `json:"resetsAtMs"`
	Used     float64            `json:"usedPercent"`
	At       uint64             `json:"observedAtMs"`
	Elapsed  *float64           `json:"elapsedPercent"`
	Pace     *float64           `json:"paceDeltaPoints"`
	Stale    bool               `json:"stale"`
	Seats    []string           `json:"seats"`
	Account  *usageLimitAccount `json:"account,omitempty"`
}

type usageLimitUnavailable struct {
	Line     string             `json:"line,omitempty"`
	Provider string             `json:"provider,omitempty"`
	Reason   string             `json:"reason"`
	Account  *usageLimitAccount `json:"account,omitempty"`
}

type limitKey struct {
	Provider, Account string
	Minutes, Resets   uint64
}

type limitCandidate struct {
	Observation *usageLimitObservation
	Window      usageLimitWindow
	Seats       map[string]bool
}

func assembleUsageLimits(seats []usageSeat, answers []usageAccountAnswer, lines map[string]*usageGroup, now uint64) ([]usageLimit, []usageLimitUnavailable) {
	keyFor := func(observation *usageLimitObservation, window usageLimitWindow) limitKey {
		key := limitKey{Provider: observation.Provider, Minutes: window.Minutes, Resets: window.Reset}
		if observation.Account != nil {
			key.Account = observation.Account.Key
		}
		return key
	}
	windows := make(map[limitKey]limitCandidate)
	reporting := make(map[string]bool)
	unavailable := make([]usageLimitUnavailable, 0)
	for _, answer := range answers {
		if answer.Limits == nil {
			continue
		}
		ids := make(map[string]bool)
		for _, seat := range seats {
			if seat.Limits != nil && seat.Limits.Provider == answer.Provider && seat.Limits.Account != nil &&
				*seat.Limits.Account == answer.Account {
				ids[seat.Label.ID] = true
			}
		}
		for _, window := range answer.Limits.Windows {
			windows[keyFor(answer.Limits, window)] = limitCandidate{answer.Limits, window, ids}
		}
	}
	for _, seat := range seats {
		observation := seat.Limits
		if observation == nil {
			continue
		}
		reporting[seat.Label.ID] = true
		if coveredByUsageAccount(observation, answers) {
			continue
		}
		for _, window := range observation.Windows {
			key := keyFor(observation, window)
			old := windows[key]
			if old.Observation == nil {
				old.Seats = make(map[string]bool)
			}
			if old.Observation == nil || observation.At > old.Observation.At {
				old.Observation, old.Window = observation, window
			}
			old.Seats[seat.Label.ID] = true
			windows[key] = old
		}
	}
	for _, name := range slices.Sorted(maps.Keys(lines)) {
		if name == usageUnattributed {
			continue
		}
		hasLimits := false
		for id := range lines[name].seats {
			hasLimits = hasLimits || reporting[id]
		}
		if !hasLimits {
			unavailable = append(unavailable, usageLimitUnavailable{Line: name, Reason: "not_observed"})
		}
	}
	for _, answer := range answers {
		if answer.Reason != "" {
			unavailable = append(unavailable, usageLimitUnavailable{Provider: answer.Provider, Reason: answer.Reason, Account: &answer.Account})
		}
	}
	keys := slices.SortedFunc(maps.Keys(windows), func(a, b limitKey) int {
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Account, b.Account),
			cmp.Compare(a.Minutes, b.Minutes), cmp.Compare(a.Resets, b.Resets))
	})
	limits := make([]usageLimit, 0, len(keys))
	for _, key := range keys {
		candidate := windows[key]
		limit := usageLimit{Provider: key.Provider, Minutes: key.Minutes, Resets: key.Resets,
			Used: candidate.Window.Used, At: candidate.Observation.At, Stale: key.Resets <= now,
			Seats: append([]string{}, slices.Sorted(maps.Keys(candidate.Seats))...), Account: candidate.Observation.Account}
		if !limit.Stale {
			const millisPerMinute = 60_000
			length := uint64(math.MaxUint64)
			if key.Minutes <= length/millisPerMinute {
				length = key.Minutes * millisPerMinute
			}
			start := subtract(key.Resets, length)
			elapsed := math.Round(float64(min(subtract(now, start), length))/float64(length)*10_000) / 100
			pace := math.Round((limit.Used-elapsed)*100) / 100
			limit.Elapsed, limit.Pace = &elapsed, &pace
		}
		limits = append(limits, limit)
	}
	return limits, unavailable
}

func coveredByUsageAccount(observed *usageLimitObservation, answers []usageAccountAnswer) bool {
	if observed.Account == nil {
		return false
	}
	for _, answer := range answers {
		if answer.Provider == observed.Provider && answer.Account == *observed.Account {
			return true
		}
	}
	return false
}

type usageCreditPoint struct {
	From       uint64   `json:"fromMs"`
	To         uint64   `json:"toMs"`
	Balance    string   `json:"balance"`
	At         uint64   `json:"observedAtMs"`
	HasCredits bool     `json:"hasCredits"`
	Unlimited  bool     `json:"unlimited"`
	Tiers      []string `json:"serviceTiers"`
}

type usageCreditReport struct {
	Points []usageCreditPoint `json:"points"`
}

func assembleUsageCredits(seats []usageSeat) *usageCreditReport {
	type points struct {
		credit *usageCredit
		tiers  map[string]bool
	}
	buckets := make(map[usageWindow]*points)
	for _, seat := range seats {
		for _, point := range seat.Series {
			key := usageWindow{point.From, point.To}
			bucket := buckets[key]
			if bucket == nil {
				bucket = &points{tiers: make(map[string]bool)}
				buckets[key] = bucket
			}
			if point.Tier != nil {
				bucket.tiers[*point.Tier] = true
			}
			if point.credit != nil && (bucket.credit == nil || point.credit.At > bucket.credit.At) {
				bucket.credit = point.credit
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(buckets), func(a, b usageWindow) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	var result usageCreditReport
	for _, key := range keys {
		bucket := buckets[key]
		if credit := bucket.credit; credit != nil {
			result.Points = append(result.Points, usageCreditPoint{key.From, key.To, credit.Balance, credit.At,
				credit.HasCredits, credit.Unlimited, append([]string{}, slices.Sorted(maps.Keys(bucket.tiers))...)})
		}
	}
	if result.Points == nil {
		return nil
	}
	return &result
}
