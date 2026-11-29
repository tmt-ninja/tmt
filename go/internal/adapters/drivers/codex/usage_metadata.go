//go:build darwin || linux

package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type usageAllowanceWindow struct {
	Minutes *uint64  `json:"window_minutes"`
	Used    *float64 `json:"used_percent"`
	Resets  *uint64  `json:"resets_at"`
}

type usageAllowance struct {
	Primary   *usageAllowanceWindow `json:"primary"`
	Secondary *usageAllowanceWindow `json:"secondary"`
}

func readUsageAllowance(line []byte) (*core.UsageRateLimits, *core.UsageCredits) {
	var record struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Limits json.RawMessage `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &record) != nil || !strings.HasSuffix(record.Timestamp, "Z") ||
		strings.Contains(record.Timestamp, ",") || len(record.Timestamp) > 30 {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, record.Timestamp)
	if err != nil || parsed.UnixMilli() <= 0 || uint64(parsed.UnixMilli()) > maxUsageInteger {
		return nil, nil
	}
	stamp := uint64(parsed.UnixMilli())
	return usageRateLimits(record.Payload.Limits, stamp), usageCreditBalance(record.Payload.Limits, stamp)
}

func usageRateLimits(raw json.RawMessage, stamp uint64) *core.UsageRateLimits {
	var limits usageAllowance
	if json.Unmarshal(raw, &limits) != nil {
		return nil
	}
	var windows []core.UsageRateWindow
	for _, window := range []*usageAllowanceWindow{limits.Primary, limits.Secondary} {
		if window == nil {
			continue
		}
		if window.Minutes == nil || *window.Minutes == 0 || *window.Minutes > maxUsageInteger ||
			window.Used == nil || *window.Used < 0 || *window.Used > 100 ||
			window.Resets == nil || *window.Resets == 0 || *window.Resets > maxUsageInteger/1000 {
			return nil
		}
		windows = append(windows, core.UsageRateWindow{
			WindowMinutes: *window.Minutes, UsedPercent: *window.Used, ResetsAtMs: *window.Resets * 1000,
		})
	}
	if len(windows) == 0 || len(windows) == 2 && windows[0].WindowMinutes == windows[1].WindowMinutes {
		return nil
	}
	slices.SortFunc(windows, func(a, b core.UsageRateWindow) int { return cmp.Compare(a.WindowMinutes, b.WindowMinutes) })
	return &core.UsageRateLimits{Provider: "codex", ObservedAtMs: stamp, Windows: windows}
}

func usageCreditBalance(raw json.RawMessage, stamp uint64) *core.UsageCredits {
	var limits struct {
		Credits struct {
			Balance   string `json:"balance"`
			Has       *bool  `json:"has_credits"`
			Unlimited *bool  `json:"unlimited"`
		} `json:"credits"`
	}
	if json.Unmarshal(raw, &limits) != nil || limits.Credits.Has == nil || limits.Credits.Unlimited == nil {
		return nil
	}
	value := limits.Credits.Balance
	whole, fraction, decimal := strings.Cut(value, ".")
	if !usageDigits(whole, 15) || decimal && !usageDigits(fraction, 12) {
		return nil
	}
	return &core.UsageCredits{ObservedAtMs: stamp, Balance: value, HasCredits: *limits.Credits.Has, Unlimited: *limits.Credits.Unlimited}
}

func usageDigits(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && !strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' })
}

type usageAttribution struct {
	cache       *uint64
	model, tier *string
	rows        []core.UsageModel
}

// readUsageAttribution follows only turn and settings metadata. A missing
// new turn model invalidates attribution for its delta, not the totals.
func readUsageAttribution(source *usageSource, previous *usageCounterState, reset bool) *usageAttribution {
	var out usageAttribution
	var model *string
	var turn string
	offset := source.cursor.Offset - uint64(len(source.tail))
	var seen core.UsageTokens
	var seenCache *uint64
	attributable := !reset && previous != nil && previous.Cursor.Offset >= offset
	if attributable {
		out.rows = []core.UsageModel{}
		seen = previous.Value.UsageTokens
		if previous.Family != nil {
			seen.InputTokens -= previous.Family.Input
			seen.OutputTokens -= previous.Family.Output
			seen.CachedInputTokens -= previous.Family.Cached
		}
		seenCache = previous.Value.CacheWriteTokens
	}
	for line := range bytes.SplitAfterSeq(source.tail, []byte{'\n'}) {
		offset += uint64(len(line))
		if len(line) == 0 || line[len(line)-1] != '\n' {
			break
		}
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil {
			return nil
		}
		var event struct {
			Type     string `json:"type"`
			Model    string `json:"model"`
			Turn     string `json:"turn_id"`
			Settings struct {
				Tier string `json:"service_tier"`
			} `json:"thread_settings"`
		}
		if json.Unmarshal(env.Payload, &event) != nil {
			continue
		}
		switch {
		case env.Type == "turn_context":
			turn = event.Turn
			model = nil
			if validUsageModel(event.Model) {
				model = &event.Model
			}
		case env.Type == "event_msg" && (event.Type == "task_started" || event.Type == "turn_started"):
			if event.Turn == "" || event.Turn != turn {
				model, turn = nil, ""
			}
		case env.Type == "event_msg" && event.Type == "thread_settings_applied":
			out.tier = nil
			tier := event.Settings.Tier
			if len(tier) > 0 && len(tier) <= 24 && tier[0] >= 'a' && tier[0] <= 'z' &&
				!strings.ContainsFunc(tier, func(r rune) bool { return r != '_' && (r < 'a' || r > 'z') }) {
				out.tier = &tier
			}
		case env.Type == "event_msg" && event.Type == "token_count":
			info, _, _ := usageInfo(line)
			next, ok := usageTokens(info)
			if !ok {
				return nil
			}
			var cache *uint64
			if json.Unmarshal(info.Total.CacheWrite, &cache) != nil || cache != nil && *cache > next.InputTokens {
				cache = nil
			}
			out.cache, out.model = cache, model
			if attributable && offset > previous.Cursor.Offset {
				attributable = addUsageDelta(&out.rows, model, next, seen, cache, seenCache)
				seen, seenCache = next, cache
			}
		}
	}
	return &out
}

func validUsageModel(model string) bool {
	return len(model) > 0 && len(model) <= 128 && model[0] != '-' &&
		!strings.ContainsFunc(model, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:/[]@", r))
		})
}

func addUsageDelta(rows *[]core.UsageModel, model *string, next, old core.UsageTokens, cache, priorCache *uint64) bool {
	if next.InputTokens < old.InputTokens || next.OutputTokens < old.OutputTokens || next.CachedInputTokens < old.CachedInputTokens {
		*rows = nil
		return false
	}
	delta := core.UsageTokens{
		InputTokens: next.InputTokens - old.InputTokens, OutputTokens: next.OutputTokens - old.OutputTokens,
		CachedInputTokens: next.CachedInputTokens - old.CachedInputTokens,
	}
	if !validUsageTotals(delta) || model == nil && (delta.InputTokens != 0 || delta.OutputTokens != 0) {
		*rows = nil
		return false
	}
	if delta.InputTokens == 0 && delta.OutputTokens == 0 {
		return true
	}
	var write *uint64
	if cache != nil && priorCache != nil && *cache >= *priorCache && *cache-*priorCache <= delta.InputTokens {
		value := *cache - *priorCache
		write = &value
	}
	for i := range *rows {
		row := &(*rows)[i]
		if row.ModelID != *model {
			continue
		}
		row.InputTokens += delta.InputTokens
		row.OutputTokens += delta.OutputTokens
		row.CachedInputTokens += delta.CachedInputTokens
		if row.CacheWriteTokens != nil && write != nil {
			value := *row.CacheWriteTokens + *write
			row.CacheWriteTokens = &value
		} else {
			row.CacheWriteTokens = nil
		}
		return true
	}
	if len(*rows) == 4 {
		*rows = nil
		return false
	}
	*rows = append(*rows, core.UsageModel{ModelID: *model, UsageTokens: delta, CacheWriteTokens: write})
	return true
}
