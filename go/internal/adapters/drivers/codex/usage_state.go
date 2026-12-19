//go:build darwin || linux

package codex

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type usageWireInfo struct {
	Last struct {
		Total *uint64 `json:"total_tokens"`
	} `json:"last_token_usage"`
	Window *uint64 `json:"model_context_window"`
	Total  struct {
		Input      *uint64         `json:"input_tokens"`
		Output     *uint64         `json:"output_tokens"`
		Cached     *uint64         `json:"cached_input_tokens"`
		All        *uint64         `json:"total_tokens"`
		CacheWrite json.RawMessage `json:"cache_write_input_tokens"`
	} `json:"total_token_usage"`
}

func usageInfo(line []byte) (usageWireInfo, bool, bool) {
	var env struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if !json.Valid(line) {
		return usageWireInfo{}, false, false
	}
	if json.Unmarshal(line, &env) != nil || env.Type != "event_msg" {
		return usageWireInfo{}, false, true
	}
	var event struct {
		Type string          `json:"type"`
		Info json.RawMessage `json:"info"`
	}
	if json.Unmarshal(env.Payload, &event) != nil || event.Type != "token_count" {
		return usageWireInfo{}, false, true
	}
	var info usageWireInfo
	var raw struct {
		Last   json.RawMessage `json:"last_token_usage"`
		Window json.RawMessage `json:"model_context_window"`
		Total  json.RawMessage `json:"total_token_usage"`
	}
	if json.Unmarshal(event.Info, &raw) != nil {
		return usageWireInfo{}, true, true
	}
	if json.Unmarshal(raw.Last, &info.Last) != nil ||
		raw.Window != nil && json.Unmarshal(raw.Window, &info.Window) != nil {
		info.Last.Total = nil
	}
	if json.Unmarshal(raw.Total, &info.Total) != nil {
		info.Total.All = nil
	}
	return info, true, true
}

func latestUsageContext(tail []byte, now uint64) *usage.ContextReading {
	lines := bytes.Split(tail, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if !utf8.Valid(lines[i]) {
			continue
		}
		info, recognized, valid := usageInfo(bytes.TrimSpace(lines[i]))
		if valid && recognized && info.Last.Total != nil && *info.Last.Total <= usage.MaxInteger &&
			(info.Window == nil || *info.Window > 0 && *info.Window <= usage.MaxInteger) {
			return &usage.ContextReading{Tokens: *info.Last.Total, Window: info.Window, ObservedAtMs: now}
		}
	}
	return nil
}

func latestUsageTotals(tail []byte) (core.UsageTokens, bool, []byte) {
	end := bytes.LastIndexByte(tail, '\n')
	if end < 0 || !utf8.Valid(tail[:end+1]) {
		return core.UsageTokens{}, false, nil
	}
	lines := bytes.Split(tail[:end], []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		info, recognized, valid := usageInfo(line)
		if !valid {
			break
		}
		if !recognized {
			continue
		}
		if tokens, ok := usageTokens(info); ok {
			return tokens, end == len(tail)-1, line
		}
		break
	}
	return core.UsageTokens{}, false, nil
}

func usageTokens(info usageWireInfo) (core.UsageTokens, bool) {
	total := info.Total
	if total.Input == nil || total.Output == nil || total.Cached == nil || total.All == nil {
		return core.UsageTokens{}, false
	}
	tokens := core.UsageTokens{InputTokens: *total.Input, OutputTokens: *total.Output, CachedInputTokens: *total.Cached}
	return tokens, usage.ValidTotals(tokens) && *total.All == tokens.InputTokens+tokens.OutputTokens
}

type counterOptions struct {
	family *familyContribution
	legacy bool
	credit *creditRequest
	child  bool
}

func readUsageCounter(source *usage.Source, previous *core.UsageCounterState, options counterOptions, now uint64) *core.UsageCounterState {
	family := options.family
	tokens, complete, accepted := latestUsageTotals(source.Tail)
	if accepted == nil {
		return nil
	}
	counts := familyCounts(tokens)
	var oldFamily, contribution core.UsageCounts
	var oldIncomplete, incomplete bool
	var reason string
	if previous != nil && previous.Family != nil {
		old := previous.Family
		oldFamily = core.UsageCounts{Input: old.Input, Output: old.Output, Cached: old.Cached}
		oldIncomplete = old.Incomplete
	}
	contribution, incomplete = oldFamily, oldIncomplete
	if family != nil {
		contribution, incomplete = family.counts, family.reason != ""
		reason = family.reason
	} else if incomplete {
		reason = "family"
	}
	total, ok := familyAddCounts(counts, contribution)
	if !ok {
		return nil
	}
	var value core.ConsumptionReading
	reset := false
	if previous != nil {
		if now < previous.Value.ObservedAtMs {
			return nil
		}
		old := familyCounts(previous.Value.UsageTokens)
		own := core.UsageCounts{Input: old.Input - oldFamily.Input, Output: old.Output - oldFamily.Output, Cached: old.Cached - oldFamily.Cached}
		reset = !own.Valid() || !familyCovers(old, oldFamily) ||
			previous.Cursor.Device != source.Cursor.Device || previous.Cursor.Inode != source.Cursor.Inode ||
			previous.Cursor.Offset > source.Cursor.Offset || !familyCovers(counts, own) ||
			!familyCovers(contribution, oldFamily)
		if !reset && own == counts && *previous.Cursor == source.Cursor &&
			contribution == oldFamily && incomplete == oldIncomplete && (previous.Value.Complete || !complete || incomplete) {
			return previous
		}
		if !reset {
			if previous.Value.Sequence == usage.MaxInteger {
				return nil
			}
			value.Epoch, value.Sequence = previous.Value.Epoch, previous.Value.Sequence+1
		}
	}
	if value.Epoch == "" {
		value.Epoch, value.Sequence = usage.Epoch(), 1
	}
	value.UsageTokens, value.ObservedAtMs = total.Tokens(), now
	value.RateLimits, value.Credits = readUsageAllowance(accepted)
	var unattributed string
	if detail := readUsageAttribution(source, previous, reset, options.credit); detail != nil {
		value.CacheWriteTokens, value.ModelID, value.ServiceTier, value.DeltaByModel = detail.cache, detail.model, detail.tier, detail.rows
		if options.child {
			// A turn boundary can follow the last token event.
			value.ModelID = detail.cursorModel
		}
		if detail.reason == reasonAttributionBudget || detail.reason == reasonRuntimeStart {
			unattributed = detail.reason
		}
		if detail.preKnown && tokens.InputTokens >= detail.pre.InputTokens && tokens.OutputTokens >= detail.pre.OutputTokens &&
			tokens.CachedInputTokens >= detail.pre.CachedInputTokens {
			value.StartCredit = &core.UsageTokens{InputTokens: tokens.InputTokens - detail.pre.InputTokens,
				OutputTokens: tokens.OutputTokens - detail.pre.OutputTokens, CachedInputTokens: tokens.CachedInputTokens - detail.pre.CachedInputTokens}
		} else if detail.preKnown {
			unattributed = reasonRuntimeStart // the counter fell below its own start: not trustworthy
			value.DeltaByModel = nil
		}
	}
	if previous != nil && !reset && family != nil {
		value.DeltaByModel = familyMergeRows(value.DeltaByModel, family.rows)
	}
	value.Gap = options.legacy || reset
	value.Complete = complete && !value.Gap && !incomplete && unattributed == ""
	if !reset {
		if unattributed != "" && reason == "" {
			reason = unattributed
		}
		if !complete {
			reason = "partial-line"
		}
		if reason != "" {
			value.IncompleteReason = &reason
		}
	}
	var carry *core.UsageCounterCarry
	if contribution != (core.UsageCounts{}) || incomplete {
		carry = &core.UsageCounterCarry{Input: contribution.Input, Output: contribution.Output, Cached: contribution.Cached, Incomplete: incomplete}
	}
	cursor := source.Cursor
	return &core.UsageCounterState{Value: value, Cursor: &cursor, Family: carry}
}
