//go:build darwin || linux

package codex

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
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
	if err != nil || parsed.UnixMilli() <= 0 || uint64(parsed.UnixMilli()) > usage.MaxInteger {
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
		if window.Minutes == nil || *window.Minutes == 0 || *window.Minutes > usage.MaxInteger ||
			window.Used == nil || *window.Used < 0 || *window.Used > 100 ||
			window.Resets == nil || *window.Resets == 0 || *window.Resets > usage.MaxInteger/1000 {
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
	// reason names why the delta could not be attributed; empty when it was.
	reason string
	// pre is the counter the runtime inherited at its process start; preKnown
	// says the log was read far enough to prove it. Set only in credit mode.
	pre      core.UsageTokens
	preKnown bool
}

// creditRequest asks the first sample of a new provider session to measure
// what this runtime used before it. startMs is the runtime process start, nil
// when the binding does not record one.
type creditRequest struct{ startMs *uint64 }

// Attribution-relevant line kinds. A head scan keeps only these.
var attributionMarkers = [][]byte{[]byte(`"turn_context"`), []byte(`"task_started"`), []byte(`"turn_started"`),
	[]byte(`"thread_settings_applied"`), []byte(`"token_count"`)}

func attributionLine(line []byte) bool {
	for _, marker := range attributionMarkers {
		if bytes.Contains(line, marker) {
			return true
		}
	}
	return false
}

// lineStampMs reads the record's own timestamp; ok is false when it is absent
// or not a time.
func lineStampMs(line []byte) (uint64, bool) {
	const key = `"timestamp":"`
	at := bytes.Index(line, []byte(key))
	if at < 0 {
		return 0, false
	}
	rest := line[at+len(key):]
	end := bytes.IndexByte(rest, '"')
	if end < 0 || end > 40 {
		return 0, false
	}
	stamp, err := time.Parse(time.RFC3339Nano, string(rest[:end]))
	if err != nil || stamp.UnixMilli() <= 0 {
		return 0, false
	}
	return uint64(stamp.UnixMilli()), true
}

// attributionKeep filters a head scan. With a runtime start, lines at or
// before it are only needed for the newest token_count (the counter the
// runtime inherited); everything after it is retained.
func attributionKeep(startMs *uint64) func([]byte) usage.HeadKeep {
	return func(line []byte) usage.HeadKeep {
		if !attributionLine(line) {
			return usage.HeadDrop
		}
		if startMs == nil {
			return usage.HeadRetain
		}
		if at, ok := lineStampMs(line); ok && at <= *startMs {
			if bytes.Contains(line, []byte(`"token_count"`)) {
				return usage.HeadLatest
			}
			return usage.HeadDrop
		}
		return usage.HeadRetain
	}
}

// readUsageAttribution follows only turn and settings metadata, from the
// stored cursor through the head scan and the tail. A delta it cannot cover
// (scan bound, new turn without a model) stays unattributed with a named
// reason; it is never guessed.
func readUsageAttribution(source *usage.Source, previous *core.UsageCounterState, reset bool, credit *creditRequest) *usageAttribution {
	var out usageAttribution
	var model *string
	var turn string
	tailFrom := source.Cursor.Offset - uint64(len(source.Tail))
	head := source.Head
	attributable := !reset && previous != nil
	crediting := credit != nil && previous == nil && !reset
	var creditBad bool
	if crediting {
		attributable = true
		out.rows = []core.UsageModel{}
		switch {
		case credit.startMs == nil:
			creditBad = true
		case tailFrom > 0 && (head == nil || !head.Done || head.From != 0):
			creditBad = true // the log before the tail was not read whole
		}
	}
	if attributable && !crediting {
		switch {
		case head != nil && head.Done && head.From == previous.Cursor.Offset:
			if id := previous.Value.ModelID; id != nil && usage.ValidModel(*id) {
				model = id // the turn open at the cursor keeps its model
			}
		case head != nil:
			attributable, out.reason = false, reasonAttributionBudget
		case previous.Cursor.Offset < tailFrom:
			attributable, out.reason = false, reasonAttributionBudget
		}
	}
	var seen core.UsageTokens
	var seenCache *uint64
	if attributable && !crediting {
		out.rows = []core.UsageModel{}
		seen = previous.Value.UsageTokens
		if previous.Family != nil {
			seen.InputTokens -= previous.Family.Input
			seen.OutputTokens -= previous.Family.Output
			seen.CachedInputTokens -= previous.Family.Cached
		}
		seenCache = previous.Value.CacheWriteTokens
	}
	visit := func(line []byte, offset uint64) bool {
		var env struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil {
			return false
		}
		before := false
		if crediting && !creditBad {
			at, ok := lineStampMs(line)
			if !ok {
				creditBad = true
				return true
			}
			before = at <= *credit.startMs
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
			return true
		}
		switch {
		case env.Type == "turn_context":
			turn = event.Turn
			model = nil
			if usage.ValidModel(event.Model) {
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
				return false
			}
			var cache *uint64
			if json.Unmarshal(info.Total.CacheWrite, &cache) != nil || cache != nil && *cache > next.InputTokens {
				cache = nil
			}
			out.cache, out.model = cache, model
			if crediting {
				if before {
					seen, seenCache, out.pre = next, cache, next
				} else if attributable && !creditBad {
					if attributable = addUsageDelta(&out.rows, model, next, seen, cache, seenCache); !attributable {
						out.reason = reasonUnattributedDelta
					}
					seen, seenCache = next, cache
				}
			} else if attributable && offset > previous.Cursor.Offset {
				if attributable = addUsageDelta(&out.rows, model, next, seen, cache, seenCache); !attributable {
					out.reason = reasonUnattributedDelta
				}
				seen, seenCache = next, cache
			}
		}
		return true
	}
	if head != nil && head.Done {
		if head.Latest != nil && !visit(head.Latest.Line, head.Latest.End) {
			return nil
		}
		for _, row := range head.Lines {
			if !visit(row.Line, row.End) {
				return nil
			}
		}
	}
	offset := tailFrom
	for line := range bytes.SplitAfterSeq(source.Tail, []byte{'\n'}) {
		offset += uint64(len(line))
		if len(line) == 0 || line[len(line)-1] != '\n' {
			break
		}
		if !visit(line, offset) {
			return nil
		}
	}
	if crediting {
		out.preKnown = !creditBad
		if creditBad {
			out.rows, out.reason = nil, reasonRuntimeStart
		}
	}
	return &out
}

const (
	reasonAttributionBudget = "attribution-budget"
	reasonRuntimeStart      = "runtime-start"
	reasonUnattributedDelta = "attribution-delta"
)

func addUsageDelta(rows *[]core.UsageModel, model *string, next, old core.UsageTokens, cache, priorCache *uint64) bool {
	if next.InputTokens < old.InputTokens || next.OutputTokens < old.OutputTokens || next.CachedInputTokens < old.CachedInputTokens {
		*rows = nil
		return false
	}
	delta := core.UsageTokens{
		InputTokens: next.InputTokens - old.InputTokens, OutputTokens: next.OutputTokens - old.OutputTokens,
		CachedInputTokens: next.CachedInputTokens - old.CachedInputTokens,
	}
	if !usage.ValidTotals(delta) || model == nil && (delta.InputTokens != 0 || delta.OutputTokens != 0) {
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
