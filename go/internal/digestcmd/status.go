package digestcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/pricing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/digesthistory"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type statusIdentity struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
}

type statusDocument struct {
	Version  int              `json:"version"`
	Observed uint64           `json:"observedAtMs"`
	Members  []statusMember   `json:"members"`
	Pricing  pricing.Document `json:"pricing"`
	Global   statusGlobal     `json:"global"`
	Tick     statusTick       `json:"tick"`
}
type statusGlobal struct {
	Enabled bool   `json:"enabled"`
	Default string `json:"default"`
	Text    string `json:"text"`
}
type statusTick struct {
	Last *uint64 `json:"lastAtMs"`
}
type statusMember struct {
	ID            string                      `json:"identityId"`
	Name          string                      `json:"name"`
	Mode          string                      `json:"mode"`
	Interval      *uint64                     `json:"intervalMs"`
	SettingSource string                      `json:"settingSource"`
	SettingValue  string                      `json:"settingValue"`
	Due           *uint64                     `json:"dueCount"`
	Delivery      statusDelivery              `json:"delivery"`
	Held          *uint64                     `json:"heldCount"`
	StatsAt       *uint64                     `json:"statsObservedAtMs"`
	Age           *uint64                     `json:"oldestHeldAgeMs"`
	Delivered     *uint64                     `json:"deliveredDigests"`
	Next          *uint64                     `json:"nextSendAtMs"`
	TimeToSend    *uint64                     `json:"timeToSendMs"`
	Savings       *digesthistory.Savings      `json:"savings"`
	LastDelivery  *digesthistory.LastDelivery `json:"lastDelivery"`
	Labels        []statusLabel               `json:"labels"`
	NextEligible  *uint64                     `json:"nextEligibleAtMs"`
	OwnerBypass   *bool                       `json:"ownerBypass"`
	Caps          *statusCaps                 `json:"autoCaps,omitempty"`
	Setter        *string                     `json:"setByIdentityId,omitempty"`
	SetAt         *uint64                     `json:"setAtMs,omitempty"`
}
type statusCaps struct {
	Wait  uint64 `json:"maxWaitMs"`
	Count uint64 `json:"maxCount"`
}
type statusLabel struct {
	Text   string        `json:"text"`
	Color  string        `json:"colorClass"`
	Action *statusChoice `json:"action"`
}
type statusChoice struct {
	Kind    string         `json:"kind"`
	Options []statusOption `json:"options"`
	Current string         `json:"current"`
	Args    []string       `json:"argv"`
}
type statusOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

func (c coreClient) inventory(ctx context.Context) ([]statusIdentity, *operationError) {
	data, failure := c.capture(ctx, []string{"identity", "ls", "--json"}, nil)
	if failure != nil {
		return nil, failure
	}
	var doc struct {
		Identities []statusIdentity `json:"identities"`
	}
	invalid := &operationError{"CORE_RESPONSE_INVALID", "Core returned an invalid identity inventory"}
	if json.Unmarshal(data, &doc) != nil || doc.Identities == nil {
		return nil, invalid
	}
	slices.SortFunc(doc.Identities, func(a, b statusIdentity) int { return strings.Compare(a.ID, b.ID) })
	for i, row := range doc.Identities {
		if !core.ValidUUID(row.ID) || row.Name == nil || (i > 0 && row.ID == doc.Identities[i-1].ID) {
			return nil, invalid
		}
	}
	return doc.Identities, nil
}

const tickLimit = 3 * minuteMillis
const statusBatchSize = 256

type statusDelivery struct {
	State        string  `json:"state"`
	Reason       string  `json:"reason"`
	FailingSince *uint64 `json:"failingSinceMs"`
	Limit        *uint64 `json:"limitMs"`
}

func deliveryStatus(now uint64, enabled bool, row statusMember, tick *uint64, failure *digesthistory.DeliveryFailure, evidenceOK bool) statusDelivery {
	d := statusDelivery{State: "ok", Limit: row.Interval}
	if row.Caps != nil {
		d.Limit = &row.Caps.Wait
	}
	switch {
	case !enabled || row.Mode == "off":
		d.State, d.Reason = "none", "off"
	case row.Held == nil || row.Due == nil || !evidenceOK || d.Limit == nil:
		d.State, d.Reason = "unknown", "no_data"
	case *row.Held == 0:
		return d
	case tick == nil || subtract(now, *tick) > tickLimit:
		d.State, d.Reason = "unknown", "no_tick"
	case *row.Due == 0:
		d.Reason = "not_deliverable"
	case failure != nil:
		d.FailingSince = &failure.SinceMs
		if subtract(now, failure.SinceMs) > 2*(*d.Limit) {
			d.State, d.Reason = "late", failure.Outcome
		}
	}
	return d
}

// Match the three-minute liveness threshold on the activity board. A
// missing record alone cannot distinguish first use from a stopped tick.
func (s statusDocument) warnStalledTick(stderr io.Writer) {
	if !s.Global.Enabled {
		return
	}
	if s.Tick.Last == nil {
		for _, row := range s.Members {
			if row.Held != nil && *row.Held > 0 && row.Age != nil && *row.Age > tickLimit {
				_, _ = fmt.Fprintln(stderr, "Digest has held messages over three minutes old and no tick record. Check the managed clock with tmt tick status --json.")
				break
			}
		}
		return
	}
	age := subtract(s.Observed, *s.Tick.Last)
	if age > tickLimit {
		_, _ = fmt.Fprintf(stderr, "Digest has no recorded tick for %d min. Check the managed clock with tmt tick status --json.\n", age/minuteMillis)
	}
}

func (c coreClient) status(ctx context.Context, window string, maxBuckets uint64, stderr io.Writer) ([]byte, *operationError) {
	ctx, cancel := context.WithTimeout(ctx, coreCallTimeout)
	defer cancel()
	path, failure := c.settingsPath(ctx)
	if failure != nil {
		return nil, failure
	}
	config, invalid := settings.LoadForTick(path)
	if invalid != nil {
		return nil, &operationError{invalid.Code, invalid.Message}
	}
	ids, failure := c.inventory(ctx)
	if failure != nil {
		return nil, failure
	}
	root, _ := c.dataRoot(ctx)
	fetchAt := time.Now().UnixMilli()
	observations := make([]tickDocument, len(ids))
	for start := 0; start < len(ids); start += statusBatchSize {
		batch := ids[start:min(start+statusBatchSize, len(ids))]
		keys := make([]string, 0, len(batch))
		for _, row := range batch {
			keys = append(keys, row.ID)
		}
		data, failure := c.api(ctx, "digest.stats.show", map[string][]string{"identities": keys})
		if failure != nil {
			continue
		}
		var doc tickDocument
		if json.Unmarshal(data, &doc) == nil {
			rows, invalid := orderedDigestRows(doc, "stats", keys)
			if invalid == nil {
				copy(observations[start:], rows)
			}
		}
	}
	ms := time.Now().UnixMilli()
	if ms < 0 || !core.ValidJSSafeInteger(uint64(ms)) {
		return nil, &operationError{"DIGEST_CLOCK_INVALID", "Status timestamp is not JS-safe"}
	}
	now := uint64(ms)
	var prices pricing.Resolved
	if fetchAt >= 0 {
		prices = pricing.Refresh(ctx, root, Version, uint64(fetchAt))
	} else {
		prices = pricing.ReadOnly(root)
	}
	result := statusDocument{Version: 1, Observed: now, Members: make([]statusMember, 0, len(ids)), Pricing: prices.Document()}
	result.Global = statusGlobal{Enabled: config.Enabled, Default: config.Default, Text: "Digest: off"}
	if config.Enabled {
		result.Global.Text = "Digest: on (" + config.Default + ")"
	}
	var history *digesthistory.Store
	if root != "" {
		result.Tick.Last = digest.ReadComponentTick(root)
		// Both an absent file and an open failure leave history unavailable.
		history, _ = digesthistory.Open(ctx, root, false)
		if history != nil {
			defer history.Close()
		}
	}
	if window == "" {
		window = "24h"
	}
	for start := 0; start < len(ids); start += statusBatchSize {
		end := min(start+statusBatchSize, len(ids))
		cutoffs := make(map[string]*uint64)
		for i := start; i < end; i++ {
			id := ids[i]
			row := computeStatusRow(config, id, observations[i], now)
			var err error
			if history != nil {
				row.Savings, _ = history.Savings(ctx, id.ID, window, maxBuckets, now, row.Delivered, prices.Table)
				row.LastDelivery, err = history.LastDelivery(ctx, id.ID)
			}
			held := row.Held != nil && *row.Held > 0
			evidenceOK := history != nil && err == nil && (!held || row.StatsAt != nil && row.Age != nil && *row.Age <= *row.StatsAt)
			if evidenceOK && held && config.Enabled && row.Mode != "off" {
				// A message may leave without a delivery. Do not charge its
				// failures to a queue that arrived later.
				cutoff := *row.StatsAt - *row.Age
				if row.LastDelivery != nil {
					cutoff = max(cutoff, row.LastDelivery.SettledAtMs)
				}
				cutoffs[id.ID] = &cutoff
			} else {
				row.Delivery = deliveryStatus(now, config.Enabled, row, result.Tick.Last, nil, evidenceOK)
			}
			result.Members = append(result.Members, row)
		}
		if len(cutoffs) == 0 {
			continue
		}
		failures, err := history.DeliveryFailures(ctx, cutoffs)
		for i := start; i < end; i++ {
			row := &result.Members[i]
			if _, ok := cutoffs[row.ID]; ok {
				row.Delivery = deliveryStatus(now, config.Enabled, *row, result.Tick.Last, failures[row.ID], err == nil)
			}
		}
	}
	result.warnStalledTick(stderr)
	body, err := output.Marshal(result)
	if err != nil {
		return nil, &operationError{"DIGEST_OUTPUT_INVALID", err.Error()}
	}
	return append(body, '\n'), nil
}

func computeStatusRow(config settings.TickSettings, id statusIdentity, stats tickDocument, now uint64) statusMember {
	stored, setter, at := config.MemberSetting(id.ID)
	mode := config.Effective(id.ID)
	row := statusMember{ID: id.ID, Name: *id.Name, Mode: mode, SettingSource: "default", SettingValue: "default"}
	color := "text"
	hold, limit := uint64(0), uint64(config.FlushCount)
	switch mode {
	case "off":
		color = "dim"
	case "auto":
		caps := config.AutoCaps(id.ID)
		row.Caps, hold, limit = &statusCaps{caps.WaitMs, caps.Count}, caps.WaitMs, caps.Count
	default:
		row.Mode = "interval"
		hold, _ = settings.DurationMillis(mode)
		row.Interval = &hold
	}
	if stored != "" {
		row.SettingSource, row.SettingValue = "member", normalizedStatusMode(mode)
		row.Setter, row.SetAt = setter, at
	}
	if mode != "off" {
		owner := config.RecordedSetter(id.ID)
		bypass := owner != "" && owner != id.ID
		row.OwnerBypass = &bypass
	}
	row.Labels = []statusLabel{{statusModeLabel(mode), color, chooseStatusMode(config.Default, mode, id.ID, row.SettingValue)}}
	held, heldOK := stats.number("heldCount")
	observed, observedOK := stats.number("observedAtMs")
	age, ageOK := stats.number("oldestHeldAgeMs")
	if heldOK && observedOK && (ageOK || string(stats["oldestHeldAgeMs"]) == "null") {
		row.Due = optionalStatusNumber(stats, "dueCount")
		row.Held, row.StatsAt = &held, &observed
		row.Delivered, row.NextEligible = optionalStatusNumber(stats, "deliveredDigests"), optionalStatusNumber(stats, "nextEligibleAtMs")
		if ageOK {
			row.Age = &age
		}
		// The tick paces on the same split between ordinary and low work.
		ordinary := held
		var next *uint64
		consider := func(deadline uint64) {
			if core.ValidJSSafeInteger(deadline) && (next == nil || deadline < *next) {
				next = &deadline
			}
		}
		oldest, oldestOK := subtract(observed, age), ageOK && observed >= age
		if low, ok := stats.number("lowCount"); ok && low > 0 && low <= held {
			ordinary = held - low
			oldest, oldestOK = stats.number("oldestNonLowAtMs")
			if deadline, ok := stats.number("lowDeadlineMs"); ok && hold != 0 {
				consider(deadline)
			}
		}
		if ordinary > 0 && hold != 0 && oldestOK {
			consider(oldest + hold)
		}
		if next != nil {
			row.Next = next
			left := subtract(*next, now)
			row.TimeToSend = &left
		}
		if hold != 0 && ordinary > 0 && ordinary >= limit {
			due := uint64(0)
			row.TimeToSend = &due
		}
		if held > 0 {
			row.Labels = append(row.Labels, statusLabel{Text: fmt.Sprintf("%d held", held), Color: "muted"})
		}
	}
	if mode != "off" && (row.Held == nil || *row.Held != 0) {
		next := statusLabel{Text: "Unknown", Color: "dim"}
		if row.TimeToSend != nil {
			switch {
			case *row.TimeToSend == 0:
				next = statusLabel{Text: "Due now", Color: "waiting"}
			case mode == "auto":
				next = statusLabel{Text: "Latest in " + statusClock(*row.TimeToSend), Color: "muted"}
			default:
				seconds := (*row.TimeToSend + 999) / 1000
				next = statusLabel{Text: "In " + displayedDuration(seconds*1000), Color: "muted"}
			}
		}
		row.Labels = append(row.Labels, next)
	}
	return row
}

func optionalStatusNumber(doc tickDocument, key string) *uint64 {
	value, ok := doc.number(key)
	if !ok {
		return nil
	}
	return &value
}

func chooseStatusMode(defaultMode, mode, id, current string) *statusChoice {
	values := []statusOption{{"Default (" + statusModeLabel(defaultMode) + ")", "default"}, {"Auto", "auto"}}
	presets := []string{"1m", "5m", "10m", "30m", "1h"}
	for _, preset := range presets {
		values = append(values, statusOption{"Every " + preset, preset})
	}
	normalized := normalizedStatusMode(mode)
	if mode != "auto" && mode != "off" && !slices.Contains(presets, normalized) {
		values = append(values, statusOption{"Every " + normalized + " (custom)", normalized})
	}
	values = append(values, statusOption{"Off", "off"})
	return &statusChoice{"choose", values, current, []string{"digest", id, "{value}"}}
}

func statusModeLabel(mode string) string {
	switch mode {
	case "off":
		return "Off"
	case "auto":
		return "Auto"
	default:
		return "Every " + normalizedStatusMode(mode)
	}
}

func normalizedStatusMode(mode string) string {
	if ms, ok := settings.DurationMillis(mode); ok {
		return displayedDuration(ms)
	}
	return mode
}

func displayedDuration(ms uint64) string {
	for _, unit := range []struct {
		ms     uint64
		suffix string
	}{{86_400_000, "d"}, {3_600_000, "h"}, {60_000, "m"}, {1000, "s"}} {
		if ms%unit.ms == 0 {
			return strconv.FormatUint(ms/unit.ms, 10) + unit.suffix
		}
	}
	return strconv.FormatUint(ms, 10) + "ms"
}

func statusClock(ms uint64) string {
	seconds := (ms + 999) / 1000
	if seconds < 3600 {
		return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
