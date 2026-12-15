package ops

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// `tmt ops limits`: the weekly-limit samples the board keeps, read-only
// (limits_command.rs, board/limits/history.rs, board/limits/store.rs). It
// reads one cache file and needs no Core, config or board.

const (
	limitsFile        = "samples.json"
	limitsVersion     = 1
	limitsReadLimit   = 1024 * 1024
	limitsMaxDrivers  = 8
	limitsMaxAccounts = 8
	weeklyMinutes     = 7 * 24 * 60
)

// cacheDirectory is cache::directory: $XDG_CACHE_HOME or $HOME/.cache,
// each only when absolute, then tmt-ops/<name>.
func cacheDirectory(name string) string {
	root := ""
	if value := invoke.Getenv("XDG_CACHE_HOME"); filepath.IsAbs(value) {
		root = value
	} else if home := invoke.Getenv("HOME"); filepath.IsAbs(home) {
		root = filepath.Join(home, ".cache")
	}
	if root == "" {
		return ""
	}
	return filepath.Join(root, "tmt-ops", name)
}

type limitProvider struct {
	driver     string
	accountKey string // "" for none
	hasAccount bool
	label      string
}

func (p limitProvider) key() string {
	if !p.hasAccount {
		return p.driver
	}
	return p.driver + "." + p.accountKey
}

func (p limitProvider) plain() limitProvider { return limitProvider{driver: p.driver} }

// compare is Provider's Ord: driver, then the account key with none first.
func (p limitProvider) compare(o limitProvider) int {
	if c := strings.Compare(p.driver, o.driver); c != 0 {
		return c
	}
	switch {
	case p.hasAccount == o.hasAccount:
		return strings.Compare(p.accountKey, o.accountKey)
	case !p.hasAccount:
		return -1
	}
	return 1
}

func validDriver(id string) bool {
	if id == "" || len(id) > 24 {
		return false
	}
	for _, b := range []byte(id) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

func validAccountKey(key string) bool {
	if len(key) != 12 {
		return false
	}
	for _, b := range []byte(key) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func validAccountLabel(label string) bool {
	if len(label) < 1 || len(label) > 32 {
		return false
	}
	for _, b := range []byte(label) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '.' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func providerFromKey(key string) (limitProvider, bool) {
	driver, account, named := strings.Cut(key, ".")
	if !validDriver(driver) {
		return limitProvider{}, false
	}
	if !named {
		return limitProvider{driver: driver}, true
	}
	if !validAccountKey(account) {
		return limitProvider{}, false
	}
	return limitProvider{driver: driver, accountKey: account, hasAccount: true, label: "unnamed"}, true
}

type limitWindow struct {
	left       float64
	resetsAtMs uint64
}

func (w limitWindow) valid() bool { return w.left >= 0 && w.left <= 100 && w.resetsAtMs > 0 }

type limitReading struct {
	observedAtMs uint64
	weekly       limitWindow
	short        *limitWindow
}

func (r limitReading) valid() bool {
	return r.observedAtMs > 0 && r.weekly.valid() && (r.short == nil || r.short.valid())
}

type limitEntry struct {
	provider limitProvider
	readings []limitReading
}

// limitStore is the kept history in Provider order.
type limitStore struct {
	entries []limitEntry
	labels  map[string]string
	// directory is where the board saves the store; "" keeps it in memory.
	directory string
	changed   bool
	savedAtMs uint64
}

func (s *limitStore) find(p limitProvider) int {
	for i, entry := range s.entries {
		if entry.provider.compare(p) == 0 {
			return i
		}
	}
	return -1
}

func (s *limitStore) admits(p limitProvider) bool {
	if s.find(p) >= 0 {
		return true
	}
	drivers := map[string]bool{}
	own := 0
	for _, entry := range s.entries {
		drivers[entry.provider.driver] = true
		if entry.provider.driver == p.driver {
			own++
		}
	}
	return (own > 0 || len(drivers) < limitsMaxDrivers) && own < limitsMaxAccounts
}

func (s *limitStore) insert(p limitProvider, readings []limitReading) {
	if i := s.find(p); i >= 0 {
		s.entries[i].readings = readings
		return
	}
	s.entries = append(s.entries, limitEntry{p, readings})
	slices.SortStableFunc(s.entries, func(a, b limitEntry) int { return a.provider.compare(b.provider) })
}

func (s *limitStore) history(p limitProvider) []limitReading {
	if i := s.find(p); i >= 0 {
		return s.entries[i].readings
	}
	return nil
}

func asF64(value any) (float64, bool) {
	n, ok := value.(Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	return f, err == nil
}

func limitSample(row any) (limitReading, bool) {
	cells, ok := row.([]any)
	if !ok || len(cells) != 5 {
		return limitReading{}, false
	}
	window := func(left, reset any) (limitWindow, bool) {
		l, ok1 := asF64(left)
		r, ok2 := U64(reset)
		return limitWindow{l, r}, ok1 && ok2
	}
	var reading limitReading
	if cells[3] != nil || cells[4] != nil {
		short, ok := window(cells[3], cells[4])
		if !ok {
			return limitReading{}, false
		}
		reading.short = &short
	}
	observed, ok := U64(cells[0])
	if !ok {
		return limitReading{}, false
	}
	weekly, ok := window(cells[1], cells[2])
	if !ok {
		return limitReading{}, false
	}
	reading.observedAtMs, reading.weekly = observed, weekly
	return reading, reading.valid()
}

// loadLimits reads the cache; a missing, oversized or malformed file is empty.
func loadLimits(directory string) *limitStore {
	store := &limitStore{labels: map[string]string{}, directory: directory}
	if directory == "" {
		return store
	}
	path := filepath.Join(directory, limitsFile)
	info, err := os.Stat(path)
	if err != nil || info.Size() > limitsReadLimit {
		return store
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return store
	}
	value, err := Decode(data)
	if err != nil {
		return store
	}
	if version, ok := U64(Path(value, "version")); !ok || version != limitsVersion {
		return store
	}
	providers, ok := Path(value, "providers").(*Object)
	if !ok {
		return store
	}
	for _, key := range providers.Keys() {
		provider, ok := providerFromKey(key)
		if !ok || !store.admits(provider) {
			continue
		}
		var samples []limitReading
		rows, _ := Arr(providers.Get(key))
		for _, row := range rows {
			sample, ok := limitSample(row)
			if !ok {
				continue
			}
			if len(samples) == 0 || samples[len(samples)-1].observedAtMs < sample.observedAtMs {
				samples = append(samples, sample)
			}
		}
		store.insert(provider, samples)
	}
	if accounts, ok := Path(value, "accounts").(*Object); ok {
		for _, key := range accounts.Keys() {
			provider, ok := providerFromKey(key)
			label, isText := Str(accounts.Get(key))
			if ok && isText && validAccountLabel(label) && store.find(provider) >= 0 {
				store.labels[provider.key()] = label
			}
		}
	}
	return store
}

func foldedReadings(plain, account []limitReading) []limitReading {
	var merged []limitReading
	for _, reading := range plain {
		if !slices.ContainsFunc(account, func(kept limitReading) bool { return kept.observedAtMs == reading.observedAtMs }) {
			merged = append(merged, reading)
		}
	}
	merged = append(merged, account...)
	slices.SortStableFunc(merged, func(a, b limitReading) int {
		switch {
		case a.observedAtMs < b.observedAtMs:
			return -1
		case a.observedAtMs > b.observedAtMs:
			return 1
		}
		return 0
	})
	return merged
}

// formatF64 is serde_json's f64 text for the board's percentages: the
// shortest round-trip decimal, with ".0" on a whole number.
func formatF64(f float64) Number {
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return Number(text)
}

// limitsHistory is board::limits_history.
func limitsHistory(directory string) *Object {
	store := loadLimits(directory)
	var kept []limitProvider
	for _, entry := range store.entries {
		if len(entry.readings) == 0 {
			continue
		}
		provider := entry.provider
		if label, ok := store.labels[provider.key()]; ok && provider.hasAccount {
			provider.label = label
		}
		kept = append(kept, provider)
	}
	accounts := func(driver string) int {
		n := 0
		for _, other := range kept {
			if other.driver == driver && other.hasAccount {
				n++
			}
		}
		return n
	}
	history := []any{}
	for _, provider := range kept {
		if !provider.hasAccount && accounts(provider.driver) != 0 {
			continue
		}
		readings := store.history(provider)
		if provider.hasAccount && accounts(provider.driver) == 1 {
			readings = foldedReadings(store.history(provider.plain()), store.history(provider))
		}
		points := []any{}
		for _, reading := range readings {
			points = append(points, []any{
				Num(reading.observedAtMs),
				formatF64(math.Round(reading.weekly.left*100) / 100),
				Num(reading.weekly.resetsAtMs),
			})
		}
		entry := Obj("provider", provider.driver, "windowMinutes", Num(weeklyMinutes), "points", points)
		if provider.hasAccount {
			entry.Set("account", Obj("key", provider.accountKey, "label", provider.label))
		}
		history = append(history, entry)
	}
	return Obj("version", Num(1), "limitHistory", history)
}

func limitsSpan(first, last uint64) string {
	minutes := uint64(0)
	if last > first {
		minutes = (last - first) / 60_000
	}
	days, hours := minutes/1440, minutes/60%24
	switch {
	case days == 0 && hours == 0:
		return strconv.FormatUint(minutes, 10) + "m"
	case days == 0:
		return strconv.FormatUint(hours, 10) + "h"
	}
	return strconv.FormatUint(days, 10) + "d " + strconv.FormatUint(hours, 10) + "h"
}

// limitsText is limits_command::text.
func limitsText(document *Object, term clistyle.Terminal) string {
	rows := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	providers, _ := Arr(document.Get("limitHistory"))
	accounts := func(driver string) int {
		n := 0
		for _, p := range providers {
			if Equal(Path(p, "provider"), driver) {
				if _, ok := Path(p, "account").(*Object); ok {
					n++
				}
			}
		}
		return n
	}
	count := 0
	for _, provider := range providers {
		points, _ := Arr(Path(provider, "points"))
		if len(points) == 0 {
			continue
		}
		first, last := points[0].([]any), points[len(points)-1].([]any)
		count++
		driver, _ := Str(Path(provider, "provider"))
		name := driver
		if accounts(driver) > 1 {
			if label, ok := Str(Path(provider, "account", "label")); ok {
				name = driver + " · " + label
			} else {
				name = driver + " · unknown account"
			}
		}
		firstAt, _ := U64(first[0])
		lastAt, _ := U64(last[0])
		rows.AddRow(
			clistyle.Cell{Text: name},
			clistyle.Cell{Text: strconv.Itoa(len(points))},
			clistyle.Cell{Text: Encode(last[1]) + "% left"},
			clistyle.Cell{Text: limitsSpan(firstAt, lastAt), Token: clistyle.TokenDim},
		)
	}
	section := clistyle.ListSection{Title: "WEEKLY LIMITS", Count: &count, Rows: rows}
	if count == 0 {
		section.Note = "No samples yet: the board samples limits only while it is open."
	}
	var b strings.Builder
	_ = clistyle.WriteList(&b, term, []clistyle.ListSection{section})
	return b.String()
}
