//go:build darwin || linux

package codex

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const maxUsageInteger = 1<<53 - 1
const maxUsageStateBytes = 4096

type usageCursor struct {
	Device uint64 `json:"dev"`
	Inode  uint64 `json:"ino"`
	Offset uint64 `json:"offset"`
}

type usageFamily struct {
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	Cached     uint64 `json:"cached"`
	Incomplete bool   `json:"incomplete,omitempty"`
}

type usageCounterState struct {
	Value  core.ConsumptionReading `json:"value"`
	Cursor *usageCursor            `json:"cursor,omitempty"`
	Family *usageFamily            `json:"family,omitempty"`
}

type usageContext struct {
	Tokens       uint64  `json:"tokens"`
	Window       *uint64 `json:"windowTokens,omitempty"`
	ObservedAtMs uint64  `json:"observedAtMs"`
}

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

func latestUsageContext(tail []byte, now uint64) *usageContext {
	lines := bytes.Split(tail, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if !utf8.Valid(lines[i]) {
			continue
		}
		info, recognized, valid := usageInfo(bytes.TrimSpace(lines[i]))
		if valid && recognized && info.Last.Total != nil && *info.Last.Total <= maxUsageInteger &&
			(info.Window == nil || *info.Window > 0 && *info.Window <= maxUsageInteger) {
			return &usageContext{Tokens: *info.Last.Total, Window: info.Window, ObservedAtMs: now}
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
	return tokens, validUsageTotals(tokens) && *total.All == tokens.InputTokens+tokens.OutputTokens
}

func validUsageTotals(value core.UsageTokens) bool {
	return value.CachedInputTokens <= value.InputTokens && value.InputTokens <= maxUsageInteger &&
		value.OutputTokens <= maxUsageInteger-value.InputTokens
}

func resumeUsageDocument(state *core.ResumeDriverState) map[string]json.RawMessage {
	fields := make(map[string]json.RawMessage)
	if state == nil || state.Version < 1 || state.Version > 6 || len(state.JSON) > maxUsageStateBytes ||
		json.Unmarshal([]byte(state.JSON), &fields) != nil || fields == nil {
		return make(map[string]json.RawMessage)
	}
	for key := range fields {
		switch key {
		case "model", "usage", "activity", "consumption", "observed", "noStartupIdle":
		default:
			return make(map[string]json.RawMessage)
		}
	}
	return fields
}

func readPreviousUsage(raw json.RawMessage) *usageCounterState {
	var stored struct {
		Value  map[string]json.RawMessage `json:"value"`
		Cursor *usageCursor               `json:"cursor"`
		Family *usageFamily               `json:"family"`
	}
	if json.Unmarshal(raw, &stored) != nil || stored.Cursor == nil {
		return nil
	}
	// Native version 4 can store model rows as compact tuples. They are
	// independent of the cumulative counter and are not used as cursor proof.
	rows, ok := readUsageRows(stored.Value["deltaByModel"])
	if !ok {
		return nil
	}
	delete(stored.Value, "deltaByModel")
	object, err := json.Marshal(stored.Value)
	var reading core.ConsumptionReading
	if err != nil || json.Unmarshal(object, &reading) != nil || !core.ValidUUID(reading.Epoch) ||
		reading.Sequence == 0 || reading.Sequence > maxUsageInteger ||
		reading.ObservedAtMs == 0 || reading.ObservedAtMs > maxUsageInteger ||
		!validUsageTotals(reading.UsageTokens) || reading.Gap && reading.Complete {
		return nil
	}
	if stored.Family != nil {
		f := stored.Family
		if f.Input > reading.InputTokens || f.Output > reading.OutputTokens || f.Cached > reading.CachedInputTokens ||
			!validUsageTotals(core.UsageTokens{InputTokens: f.Input, OutputTokens: f.Output, CachedInputTokens: f.Cached}) {
			return nil
		}
	}
	reading.DeltaByModel = rows
	return &usageCounterState{Value: reading, Cursor: stored.Cursor, Family: stored.Family}
}

func readUsageRows(raw json.RawMessage) ([]core.UsageModel, bool) {
	if raw == nil {
		return nil, true
	}
	var encoded []json.RawMessage
	if json.Unmarshal(raw, &encoded) != nil || len(encoded) > 4 {
		return nil, false
	}
	rows := make([]core.UsageModel, 0, len(encoded))
	for _, data := range encoded {
		var row core.UsageModel
		if len(data) > 0 && data[0] == '[' {
			var tuple []json.RawMessage
			if json.Unmarshal(data, &tuple) != nil || len(tuple) != 5 ||
				json.Unmarshal(tuple[0], &row.ModelID) != nil || json.Unmarshal(tuple[1], &row.InputTokens) != nil ||
				json.Unmarshal(tuple[2], &row.OutputTokens) != nil || json.Unmarshal(tuple[3], &row.CachedInputTokens) != nil ||
				json.Unmarshal(tuple[4], &row.CacheWriteTokens) != nil {
				return nil, false
			}
		} else if json.Unmarshal(data, &row) != nil {
			return nil, false
		}
		if !validUsageModel(row.ModelID) || !validUsageTotals(row.UsageTokens) ||
			row.CacheWriteTokens != nil && *row.CacheWriteTokens > row.InputTokens {
			return nil, false
		}
		rows = append(rows, row)
	}
	return rows, true
}

func nextUsageCounter(source *usageSource, previous *usageCounterState, legacy bool, now uint64) *usageCounterState {
	counts, complete, accepted := latestUsageTotals(source.tail)
	if accepted == nil {
		return nil
	}
	var value core.ConsumptionReading
	var carry *usageFamily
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
		reset = previous.Cursor.Device != source.cursor.Device || previous.Cursor.Inode != source.cursor.Inode ||
			previous.Cursor.Offset > source.cursor.Offset || counts.InputTokens < own.InputTokens ||
			counts.OutputTokens < own.OutputTokens || counts.CachedInputTokens < own.CachedInputTokens
		if !reset && own == counts && *previous.Cursor == source.cursor &&
			(previous.Value.Complete || !complete || carry != nil && carry.Incomplete) {
			return previous
		}
		if !reset {
			if previous.Value.Sequence == maxUsageInteger {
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
	if !validUsageTotals(counts) {
		return nil
	}
	if value.Epoch == "" {
		value.Epoch, value.Sequence = usageEpoch(), 1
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
	cursor := source.cursor
	return &usageCounterState{Value: value, Cursor: &cursor, Family: carry}
}

func usageEpoch() string {
	var raw [16]byte
	rand.Read(raw[:])
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	text := hex.EncodeToString(raw[:])
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}

func encodeNextUsage(fields map[string]json.RawMessage, context *usageContext, reading *usageCounterState) (*core.ResumeDriverState, *core.ConsumptionReading) {
	if context == nil && reading == nil {
		return nil, nil
	}
	if context != nil {
		var held usageContext
		if json.Unmarshal(fields["usage"], &held) != nil || held.Tokens != context.Tokens ||
			!sameUsageWindow(held.Window, context.Window) || held.ObservedAtMs == 0 || held.ObservedAtMs > context.ObservedAtMs {
			fields["usage"], _ = json.Marshal(context)
		}
	}
	var value *core.ConsumptionReading
	if reading == nil {
		delete(fields, "consumption")
	} else {
		fields["consumption"] = usageCounterDocument(reading)
		value = &reading.Value
	}
	for _, optional := range []string{"noStartupIdle", "observed", "consumption", ""} {
		version := uint16(1)
		for i, key := range []string{"model", "usage", "activity", "consumption", "observed", "noStartupIdle"} {
			if fields[key] != nil {
				version = uint16(i + 1)
			}
		}
		document, err := json.Marshal(fields)
		if err == nil && len(document) <= maxUsageStateBytes {
			return &core.ResumeDriverState{Version: version, JSON: string(document)}, value
		}
		if optional == "consumption" && reading != nil {
			compact := *reading
			for _, drop := range []func(*core.ConsumptionReading){
				func(v *core.ConsumptionReading) { v.Credits, v.ServiceTier = nil, nil },
				func(v *core.ConsumptionReading) { v.RateLimits = nil },
				func(v *core.ConsumptionReading) { v.DeltaByModel, v.ModelID = nil, nil },
				func(v *core.ConsumptionReading) { v.CacheWriteTokens = nil },
			} {
				drop(&compact.Value)
				fields["consumption"] = usageCounterDocument(&compact)
				document, err := json.Marshal(fields)
				if err == nil && len(document) <= maxUsageStateBytes {
					return &core.ResumeDriverState{Version: 4, JSON: string(document)}, &compact.Value
				}
			}
			value = nil
		}
		delete(fields, optional)
	}
	return nil, nil
}

func usageCounterDocument(reading *usageCounterState) json.RawMessage {
	counter := reading.Value
	rows := counter.DeltaByModel
	counter.DeltaByModel = nil
	encoded, _ := json.Marshal(counter)
	var value map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &value)
	if rows != nil {
		tuples := make([][5]any, 0, len(rows))
		for _, row := range rows {
			tuples = append(tuples, [5]any{row.ModelID, row.InputTokens, row.OutputTokens, row.CachedInputTokens, row.CacheWriteTokens})
		}
		value["deltaByModel"], _ = json.Marshal(tuples)
	}
	document := map[string]any{"value": value, "cursor": reading.Cursor}
	if reading.Family != nil {
		document["family"] = reading.Family
	}
	raw, _ := json.Marshal(document)
	return raw
}

func sameUsageWindow(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
