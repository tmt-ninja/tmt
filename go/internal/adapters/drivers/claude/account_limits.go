package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	allowanceStoreLimit = 8 << 10
	allowanceCacheLimit = 1 << 20
)

type AccountLimit struct {
	Account    core.UsageRateAccount `json:"account"`
	RateLimits *core.UsageRateLimits `json:"rateLimits"`
	Reason     string                `json:"reason,omitempty"`
}

type allowanceSources struct {
	account core.UsageRateAccount
	pushed  *core.UsageRateLimits
	cached  *core.UsageRateLimits
}

// ReadAccountLimits ports allowance.rs::accounts. It reads only the existing
// allowance store and the Claude root's selected .claude.json metadata.
func ReadAccountLimits(root home.Root, userHome string, configDir *string, nowMs uint64) []AccountLimit {
	seen := readPushedAllowances(root, nowMs)
	configRoot := filepath.Join(userHome, ".claude")
	configPath := filepath.Join(userHome, ".claude.json")
	if configDir != nil && *configDir != "" {
		configRoot, configPath = *configDir, filepath.Join(*configDir, ".claude.json")
	}
	if !filepath.IsAbs(configPath) {
		// ProviderEnvironment::capture resolves relative paths from the
		// physical current directory, independently of the shell's PWD.
		if cwd, err := sys.PhysicalWorkingDirectory(); err == nil {
			configRoot = filepath.Join(cwd, configRoot)
			configPath = filepath.Join(cwd, configPath)
		}
	}
	if key, source, ok := cachedAllowance(configPath, filepath.Base(configRoot), nowMs); ok {
		previous := seen[key]
		previous.account = source.account
		previous.cached = source.cached
		seen[key] = previous
	}

	accounts := make([]AccountLimit, 0, len(seen))
	for _, entry := range seen {
		observed := entry.cached != nil || entry.pushed != nil
		limits := mergeAllowances(currentAllowance(entry.cached, nowMs), currentAllowance(entry.pushed, nowMs))
		result := AccountLimit{Account: entry.account, RateLimits: limits}
		if limits != nil {
			limits.Account = &result.Account
		} else if observed {
			result.Reason = "expired"
		} else {
			result.Reason = "none_observed"
		}
		accounts = append(accounts, result)
	}
	slices.SortFunc(accounts, func(a, b AccountLimit) int { return strings.Compare(a.Account.Key, b.Account.Key) })
	return accounts
}

type storedAllowance struct {
	Provider     jsontext.Value           `json:"provider"`
	ObservedAtMs *uint64                  `json:"observedAtMs"`
	Windows      *[]storedAllowanceWindow `json:"windows"`
	Account      *struct {
		Key   *string `json:"key"`
		Label *string `json:"label"`
	} `json:"account"`
}

type storedAllowanceWindow struct {
	WindowMinutes *uint64  `json:"windowMinutes"`
	UsedPercent   *float64 `json:"usedPercent"`
	ResetsAtMs    *uint64  `json:"resetsAtMs"`
	ObservedAtMs  *uint64  `json:"observedAtMs"`
}

func readPushedAllowances(root home.Root, now uint64) map[[32]byte]allowanceSources {
	seen := make(map[[32]byte]allowanceSources)
	if !filepath.IsAbs(root.Dir) {
		return seen
	}
	body := readAllowanceFile(filepath.Join(root.Dir, "claude", "allowance.json"), allowanceStoreLimit)
	var doc struct {
		Version  uint8                       `json:"version"`
		Accounts *map[string]storedAllowance `json:"accounts"`
	}
	if json.Unmarshal(body, &doc, json.RejectUnknownMembers(true)) != nil ||
		(doc.Version != 1 && doc.Version != 2) || doc.Accounts == nil {
		return seen
	}
	for rawID, wire := range *doc.Accounts {
		limits, valid := decodePushedAllowance(wire, doc.Version)
		if !valid {
			// A malformed account entry makes the document unreadable.
			clear(seen)
			return seen
		}
		if limits.Provider != "claude" || limits.ObservedAtMs > now || !validClaudeAllowance(limits) {
			continue
		}
		key, account := allowanceAccount(rawID, "")
		if limits.Account != nil {
			account = *limits.Account
			limits.Account = nil
		}
		seen[key] = allowanceSources{account: account, pushed: limits}
	}
	return seen
}

func decodePushedAllowance(wire storedAllowance, version uint8) (*core.UsageRateLimits, bool) {
	provider := "codex" // Predates the explicit provider field.
	if wire.Provider != nil && (wire.Provider.Kind() != '"' || json.Unmarshal(wire.Provider, &provider) != nil) {
		return nil, false
	}
	if wire.ObservedAtMs == nil || wire.Windows == nil {
		return nil, false
	}
	limits := &core.UsageRateLimits{Provider: provider, ObservedAtMs: *wire.ObservedAtMs}
	if wire.Account != nil {
		if wire.Account.Key == nil || wire.Account.Label == nil {
			return nil, false
		}
		limits.Account = &core.UsageRateAccount{Key: *wire.Account.Key, Label: *wire.Account.Label}
	}
	for _, w := range *wire.Windows {
		if w.WindowMinutes == nil || w.UsedPercent == nil || w.ResetsAtMs == nil {
			return nil, false
		}
		observed := w.ObservedAtMs
		if observed == nil && version == 1 {
			observed = wire.ObservedAtMs
		}
		limits.Windows = append(limits.Windows, core.UsageRateWindow{
			WindowMinutes: *w.WindowMinutes, UsedPercent: *w.UsedPercent, ResetsAtMs: *w.ResetsAtMs, ObservedAtMs: observed,
		})
	}
	return limits, true
}

type cachedAllowanceWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

func cachedAllowance(path, rootName string, now uint64) ([32]byte, allowanceSources, bool) {
	var doc struct {
		Account struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
		Cache jsontext.Value `json:"cachedUsageUtilization"`
	}
	body := readAllowanceFile(path, allowanceCacheLimit)
	if json.Unmarshal(body, &doc) != nil || strings.TrimSpace(doc.Account.UUID) == "" {
		return [32]byte{}, allowanceSources{}, false
	}
	key, account := allowanceAccount(doc.Account.UUID, rootName)
	return key, allowanceSources{account: account, cached: decodeAllowanceCache(doc.Cache, key, now)}, true
}

func decodeAllowanceCache(raw jsontext.Value, key [32]byte, now uint64) *core.UsageRateLimits {
	var cache struct {
		UUID        string `json:"accountUuid"`
		FetchedAtMs uint64 `json:"fetchedAtMs"`
		Utilization *struct {
			FiveHour *cachedAllowanceWindow `json:"five_hour"`
			SevenDay *cachedAllowanceWindow `json:"seven_day"`
		} `json:"utilization"`
	}
	if json.Unmarshal(raw, &cache) != nil || cache.Utilization == nil ||
		strings.TrimSpace(cache.UUID) == "" || allowanceAccountDigest(cache.UUID) != key ||
		cache.FetchedAtMs > now || !core.ValidJSSafeInteger(now) {
		return nil
	}
	limits := &core.UsageRateLimits{Provider: "claude", ObservedAtMs: cache.FetchedAtMs}
	for _, window := range []struct {
		minutes uint64
		value   *cachedAllowanceWindow
	}{{300, cache.Utilization.FiveHour}, {10080, cache.Utilization.SevenDay}} {
		if window.value == nil {
			continue
		}
		reset, ok := allowanceResetMs(window.value.ResetsAt)
		if !ok || window.value.Utilization == nil {
			return nil
		}
		limits.Windows = append(limits.Windows, core.UsageRateWindow{
			WindowMinutes: window.minutes, UsedPercent: *window.value.Utilization,
			ResetsAtMs: reset, ObservedAtMs: &cache.FetchedAtMs,
		})
	}
	if !validClaudeAllowance(limits) {
		return nil
	}
	return limits
}

func readAllowanceFile(path string, limit int64) []byte {
	if !filepath.IsAbs(path) {
		return nil
	}
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil
	}
	return data
}

func allowanceAccountDigest(rawID string) [32]byte {
	return sha256.Sum256([]byte("claude\x00" + rawID))
}

func allowanceAccount(rawID, rootName string) ([32]byte, core.UsageRateAccount) {
	digest := allowanceAccountDigest(rawID)
	var label strings.Builder
	if utf8.ValidString(rootName) && !strings.ContainsRune(rootName, '@') {
		for _, c := range strings.TrimLeft(rootName, ".") {
			if label.Len() == 32 {
				break
			}
			if !allowanceASCII(c) {
				c = '-'
			}
			label.WriteByte(byte(c))
		}
	}
	display := strings.Trim(label.String(), "._-")
	if display == "" {
		display = "claude"
	}
	return digest, core.UsageRateAccount{Key: hex.EncodeToString(digest[:6]), Label: display}
}

func allowanceASCII(c rune) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.ContainsRune("._-", c)
}

func validClaudeAllowance(limits *core.UsageRateLimits) bool {
	positiveSafe := func(n uint64) bool { return n > 0 && core.ValidJSSafeInteger(n) }
	if !positiveSafe(limits.ObservedAtMs) || len(limits.Windows) == 0 || len(limits.Windows) > 2 {
		return false
	}
	for i, window := range limits.Windows {
		if !positiveSafe(window.WindowMinutes) || !positiveSafe(window.ResetsAtMs) ||
			math.IsNaN(window.UsedPercent) || window.UsedPercent < 0 || window.UsedPercent > 100 ||
			window.ObservedAtMs != nil && (!positiveSafe(*window.ObservedAtMs) || *window.ObservedAtMs > limits.ObservedAtMs) ||
			i > 0 && limits.Windows[i-1].WindowMinutes >= window.WindowMinutes {
			return false
		}
	}
	account := limits.Account
	return account == nil || len(account.Key) == 12 &&
		strings.Trim(account.Key, "0123456789abcdef") == "" &&
		len(account.Label) > 0 && len(account.Label) <= 32 && !strings.ContainsFunc(account.Label, func(c rune) bool { return !allowanceASCII(c) })
}

func currentAllowance(limits *core.UsageRateLimits, now uint64) *core.UsageRateLimits {
	if limits == nil {
		return nil
	}
	limits.Windows = slices.DeleteFunc(limits.Windows, func(window core.UsageRateWindow) bool {
		return window.ResetsAtMs <= now
	})
	if len(limits.Windows) == 0 {
		return nil
	}
	var newest uint64
	for _, window := range limits.Windows {
		if window.ObservedAtMs != nil {
			newest = max(newest, *window.ObservedAtMs)
		}
	}
	if newest != 0 {
		limits.ObservedAtMs = newest
	}
	return limits
}

func mergeAllowances(first, second *core.UsageRateLimits) *core.UsageRateLimits {
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	windowObserved := func(window core.UsageRateWindow, fallback uint64) uint64 {
		if window.ObservedAtMs == nil {
			return fallback
		}
		return *window.ObservedAtMs
	}
	for _, candidate := range second.Windows {
		index := slices.IndexFunc(first.Windows, func(window core.UsageRateWindow) bool {
			return window.WindowMinutes == candidate.WindowMinutes
		})
		if index < 0 {
			first.Windows = append(first.Windows, candidate)
		} else if windowObserved(candidate, second.ObservedAtMs) > windowObserved(first.Windows[index], first.ObservedAtMs) {
			first.Windows[index] = candidate
		}
	}
	slices.SortFunc(first.Windows, func(a, b core.UsageRateWindow) int {
		if a.WindowMinutes < b.WindowMinutes {
			return -1
		}
		if a.WindowMinutes > b.WindowMinutes {
			return 1
		}
		return 0
	})
	var newest uint64
	for _, window := range first.Windows {
		newest = max(newest, windowObserved(window, first.ObservedAtMs))
	}
	first.ObservedAtMs = newest
	return first
}

var allowanceResetPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func allowanceResetMs(text string) (uint64, bool) {
	if !allowanceResetPattern.MatchString(text) {
		return 0, false
	}
	if !strings.HasSuffix(text, "Z") {
		local, err := time.Parse(time.RFC3339Nano, text[:len(text)-6]+"Z")
		if err != nil || local.UnixMilli() < 0 {
			return 0, false
		}
	}
	stamp, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || stamp.UnixMilli() < 0 {
		return 0, false
	}
	return uint64(stamp.UnixMilli()), true
}
