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

func nextUsageCounter(source *usage.Source, previous *core.UsageCounterState, legacy bool, now uint64) *core.UsageCounterState {
	counts, complete, accepted := latestUsageTotals(source.Tail)
	if accepted == nil {
		return nil
	}
	var value core.ConsumptionReading
	var carry *core.UsageCounterCarry
	reset := false
	if previous != nil {
		if now < previous.Value.ObservedAtMs {
			return nil
		}
		carry = previous.Family
		own := previous.Value.UsageTokens
		if carry != nil {
			own.InputTokens -= carry.Input
			own.OutputTokens -= carry.Output
			own.CachedInputTokens -= carry.Cached
		}
		reset = previous.Cursor.Device != source.Cursor.Device || previous.Cursor.Inode != source.Cursor.Inode ||
			previous.Cursor.Offset > source.Cursor.Offset || counts.InputTokens < own.InputTokens ||
			counts.OutputTokens < own.OutputTokens || counts.CachedInputTokens < own.CachedInputTokens
		if !reset && own == counts && *previous.Cursor == source.Cursor &&
			(previous.Value.Complete || !complete || carry != nil && carry.Incomplete) {
			return previous
		}
		if !reset {
			if previous.Value.Sequence == usage.MaxInteger {
				return nil
			}
			value.Epoch, value.Sequence = previous.Value.Epoch, previous.Value.Sequence+1
		}
	}
	if carry != nil {
		counts.InputTokens += carry.Input
		counts.OutputTokens += carry.Output
		counts.CachedInputTokens += carry.Cached
	}
	if !usage.ValidTotals(counts) {
		return nil
	}
	if value.Epoch == "" {
		value.Epoch, value.Sequence = usage.Epoch(), 1
	}
	value.UsageTokens, value.ObservedAtMs = counts, now
	value.RateLimits, value.Credits = readUsageAllowance(accepted)
	if detail := readUsageAttribution(source, previous, reset); detail != nil {
		value.CacheWriteTokens, value.ModelID, value.ServiceTier, value.DeltaByModel = detail.cache, detail.model, detail.tier, detail.rows
	}
	value.Gap = legacy || reset
	value.Complete = complete && !value.Gap && (carry == nil || !carry.Incomplete)
	if !reset {
		switch {
		case !complete:
			reason := "partial-line"
			value.IncompleteReason = &reason
		case carry != nil && carry.Incomplete:
			reason := "family"
			value.IncompleteReason = &reason
		}
	}
	cursor := source.Cursor
	return &core.UsageCounterState{Value: value, Cursor: &cursor, Family: carry}
}
