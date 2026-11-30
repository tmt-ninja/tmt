package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	allowanceStoreLimit = 8 << 10
	allowanceCacheLimit = 1 << 20
	allowanceStoreName  = "allowance.json"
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
	body := readAllowanceFile(filepath.Join(root.Dir, "claude", allowanceStoreName), allowanceStoreLimit)
	for rawID, limits := range decodeAllowanceStore(body) {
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

func decodeAllowanceStore(body []byte) map[string]*core.UsageRateLimits {
	var doc struct {
		Version  uint8                       `json:"version"`
		Accounts *map[string]storedAllowance `json:"accounts"`
	}
	if json.Unmarshal(body, &doc, json.RejectUnknownMembers(true)) != nil ||
		(doc.Version != 1 && doc.Version != 2) || doc.Accounts == nil {
		return nil
	}
	accounts := make(map[string]*core.UsageRateLimits, len(*doc.Accounts))
	for id, wire := range *doc.Accounts {
		limits, valid := decodePushedAllowance(wire, doc.Version)
		if !valid {
			return nil
		}
		accounts[id] = limits
	}
	return accounts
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
	body := readAllowanceFile(path, allowanceCacheLimit)
	id, source := decodeCachedAllowance(body, rootName, now)
	if id == "" {
		return [32]byte{}, allowanceSources{}, false
	}
	return allowanceAccountDigest(id), source, true
}

func decodeCachedAllowance(body []byte, rootName string, now uint64) (string, allowanceSources) {
	var doc struct {
		Account struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
		Cache jsontext.Value `json:"cachedUsageUtilization"`
	}
	if json.Unmarshal(body, &doc) != nil || strings.TrimSpace(doc.Account.UUID) == "" {
		return "", allowanceSources{}
	}
	_, account := allowanceAccount(doc.Account.UUID, rootName)
	return doc.Account.UUID, allowanceSources{account: account, cached: decodeAllowanceCache(doc.Cache, doc.Account.UUID, now)}
}

// sampledAllowance observes only the ambient account, as native
// allowance.rs::read and rate_account do. A missing config observes no
// windows; a refused read cannot replace the previous observation.
func sampledAllowance(root, path, label string, now uint64) (*core.UsageRateLimits, *core.UsageRateAccount, bool) {
	body, err := readAllowanceInput(sys.OpenReadOnlyNoFollow, path, allowanceCacheLimit)
	if err != nil {
		return nil, nil, os.IsNotExist(err)
	}
	id, cached := decodeCachedAllowance(body, label, now)
	if id == "" {
		return nil, nil, true
	}
	pushed := decodeAllowanceStore(readAllowanceFile(filepath.Join(root, "claude", allowanceStoreName), allowanceStoreLimit))[id]
	if pushed != nil && (pushed.Provider != "claude" || pushed.ObservedAtMs > now || !validClaudeAllowance(pushed)) {
		pushed = nil
	}
	limits := mergeAllowances(currentAllowance(cached.cached, now), currentAllowance(pushed, now))
	return limits, &cached.account, true
}

func decodeAllowanceCache(raw jsontext.Value, accountID string, now uint64) *core.UsageRateLimits {
	var cache struct {
		UUID        string `json:"accountUuid"`
		FetchedAtMs uint64 `json:"fetchedAtMs"`
		Utilization *struct {
			FiveHour *cachedAllowanceWindow `json:"five_hour"`
			SevenDay *cachedAllowanceWindow `json:"seven_day"`
		} `json:"utilization"`
	}
	if json.Unmarshal(raw, &cache) != nil || cache.Utilization == nil ||
		cache.UUID != accountID ||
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
	data, _ := readAllowanceInput(sys.OpenReadOnlyNoFollow, path, limit)
	return data
}

func readAllowanceInput(open func(string) (*os.File, error), path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("invalid allowance path: %s", path)
	}
	file, err := open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("invalid allowance file: %s", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("could not read allowance file: %s", path)
	}
	return data, nil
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

// ReceiveAllowance checks Claude's owned Stop and exact setup choice before
// acquiring one bounded observation. The provider configuration is read-only.
func ReceiveAllowance(root home.Root, userHome, configDir string, input func() ([]byte, error), now func() uint64) error {
	return receiveAllowance(root, userHome, configDir, input, now, sys.OpenReadOnlyNoFollow)
}

func receiveAllowance(root home.Root, userHome, configDir string, input func() ([]byte, error), now func() uint64, open func(string) (*os.File, error)) error {
	configPath := filepath.Join(userHome, ".claude.json")
	if configDir == "" {
		configDir = filepath.Join(userHome, ".claude")
	} else {
		cwd, err := sys.PhysicalWorkingDirectory()
		if err != nil {
			return err
		}
		configDir = claudeAbsolutePath(cwd, configDir)
		configPath = filepath.Join(configDir, ".claude.json")
	}
	settingsPath := filepath.Join(configDir, "settings.json")
	settings, err := readAllowanceInput(open, settingsPath, settingsLimit)
	if err != nil {
		return err
	}
	_, hooks, err := decodeClaudeSettings(string(settings))
	if err != nil {
		return err
	}
	stops, err := hooks.groups("Stop")
	if err != nil {
		return err
	}
	owned, err := claudeSetupOwnsEvent(stops, "")
	if err != nil {
		return err
	}
	if !owned || !usage.SettingsAllowedWithOpen(root, "claude", settingsPath, open) {
		return nil
	}
	body, err := input()
	if err != nil {
		return err
	}
	limits, err := parseAllowancePush(body, now())
	if err != nil || limits == nil {
		return err
	}

	config, err := readAllowanceInput(open, configPath, allowanceCacheLimit)
	if err != nil {
		return err
	}
	var metadata struct {
		Account struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(config, &metadata) != nil {
		return fmt.Errorf("invalid Claude account metadata: %s", configPath)
	}
	id := metadata.Account.UUID
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, account := allowanceAccount(id, filepath.Base(configDir))
	limits.Account = &account
	return storeAllowancePush(root.Dir, id, limits, open)
}

const allowancePushLimit = 4096

func parseAllowancePush(raw []byte, now uint64) (*core.UsageRateLimits, error) {
	invalid := errors.New("Invalid Claude allowance push.")
	var document struct {
		Windows *[]struct {
			Kind        *string  `json:"kind"`
			UsedPercent *float64 `json:"percentUsed"`
			ResetsAt    string   `json:"resetsAt"`
		} `json:"rateLimits"`
	}
	if len(raw) > allowancePushLimit || json.Unmarshal(raw, &document) != nil || document.Windows == nil ||
		len(*document.Windows) > 3 || !core.ValidJSSafeInteger(now) {
		return nil, invalid
	}
	limits := &core.UsageRateLimits{Provider: "claude", ObservedAtMs: now}
	for _, item := range *document.Windows {
		if item.Kind == nil || item.UsedPercent == nil {
			return nil, invalid
		}
		var minutes uint64
		switch *item.Kind {
		case "five_hour":
			minutes = 300
		case "seven_day":
			minutes = 10080
		default:
			continue
		}
		reset, ok := allowanceResetMs(item.ResetsAt)
		if !ok {
			return nil, invalid
		}
		limits.Windows = append(limits.Windows, core.UsageRateWindow{
			WindowMinutes: minutes, UsedPercent: *item.UsedPercent, ResetsAtMs: reset, ObservedAtMs: &now,
		})
	}
	if len(limits.Windows) == 0 {
		return nil, nil
	}
	slices.SortFunc(limits.Windows, func(a, b core.UsageRateWindow) int {
		return int(a.WindowMinutes) - int(b.WindowMinutes)
	})
	if !validClaudeAllowance(limits) {
		return nil, invalid
	}
	return currentAllowance(limits, now), nil
}

func storeAllowancePush(root, id string, limits *core.UsageRateLimits, open func(string) (*os.File, error)) error {
	dir := filepath.Join(root, "claude")
	path := filepath.Join(dir, allowanceStoreName)
	if info, err := os.Lstat(dir); err == nil && !privateAllowanceDir(info) {
		return fmt.Errorf("invalid allowance directory: %s", dir)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	raw, err := readAllowanceInput(open, path, allowanceStoreLimit)
	if err != nil && !os.IsNotExist(err) {
		// Native replaces an unreadable store. Recover only for a regular
		// file so a refused link or special entry stays untouched.
		if info, statErr := os.Lstat(path); statErr != nil || !info.Mode().IsRegular() {
			return err
		}
	}
	accounts := decodeAllowanceStore(raw)
	if accounts == nil {
		accounts = make(map[string]*core.UsageRateLimits)
	}
	now := limits.ObservedAtMs
	if old := accounts[id]; old != nil && old.Provider == "claude" &&
		old.ObservedAtMs <= now && validClaudeAllowance(old) {
		account := limits.Account
		limits = mergeAllowances(currentAllowance(old, now), limits)
		limits.Account = account
	}
	accounts[id] = limits
	for len(accounts) > 8 {
		var oldest string
		first := true
		for key, value := range accounts {
			if first || value.ObservedAtMs < accounts[oldest].ObservedAtMs ||
				value.ObservedAtMs == accounts[oldest].ObservedAtMs && key < oldest {
				oldest, first = key, false
			}
		}
		delete(accounts, oldest)
	}
	body, err := json.Marshal(struct {
		Version  int                              `json:"version"`
		Accounts map[string]*core.UsageRateLimits `json:"accounts"`
	}{2, accounts}, json.Deterministic(true), json.WithMarshalers(allowanceMarshalers))
	if err != nil || len(body) > allowanceStoreLimit {
		return errors.New("Invalid Claude allowance store.")
	}
	return publishAllowance(dir, body)
}

// Match serde's native f64 spelling, including integral values.
var allowanceMarshalers = json.MarshalFunc(func(value float64) ([]byte, error) {
	if value != 0 && value < 0.00001 {
		number := strconv.FormatFloat(value, 'e', -1, 64)
		return []byte(strings.Replace(number, "e-0", "e-", 1)), nil
	}
	number := strconv.FormatFloat(value, 'f', -1, 64)
	if !strings.Contains(number, ".") {
		number += ".0"
	}
	return []byte(number), nil
})

func privateAllowanceDir(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm()&0077 == 0 && sys.FileOwnedByEffectiveUser(info)
}

func publishAllowance(path string, body []byte) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !privateAllowanceDir(info) {
		return fmt.Errorf("invalid allowance directory: %s", path)
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	pinned, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer pinned.Close()
	actual, err := pinned.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return fmt.Errorf("allowance directory changed: %s", path)
	}
	if target, err := dir.Lstat(allowanceStoreName); err == nil && !target.Mode().IsRegular() {
		return fmt.Errorf("invalid allowance file: %s", filepath.Join(path, allowanceStoreName))
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	stage := fmt.Sprintf(".%s.%d.tmp", allowanceStoreName, os.Getpid())
	file, err := dir.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = dir.Remove(stage)
		}
	}()
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := dir.Rename(stage, allowanceStoreName); err != nil {
		return err
	}
	renamed = true
	return pinned.Sync()
}
