//go:build darwin || linux

// Package usage holds the first-party consumption state and source boundary.
package usage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const MaxInteger = 1<<53 - 1
const maxStateBytes = 4096

type ContextReading struct {
	Tokens       uint64  `json:"tokens"`
	Window       *uint64 `json:"windowTokens,omitempty"`
	ObservedAtMs uint64  `json:"observedAtMs"`
}

func ValidTotals(value core.UsageTokens) bool {
	return value.CachedInputTokens <= value.InputTokens && value.InputTokens <= MaxInteger &&
		value.OutputTokens <= MaxInteger-value.InputTokens
}

func Document(state *core.ResumeDriverState) map[string]json.RawMessage {
	fields := make(map[string]json.RawMessage)
	if state == nil || state.Version < 1 || state.Version > 6 || len(state.JSON) > maxStateBytes ||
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

func Previous(raw json.RawMessage) *core.UsageCounterState {
	var stored struct {
		Value  map[string]json.RawMessage `json:"value"`
		Cursor *core.UsageSourceCursor    `json:"cursor"`
		Family *core.UsageCounterCarry    `json:"family"`
	}
	if json.Unmarshal(raw, &stored) != nil || stored.Cursor == nil {
		return nil
	}
	if !stored.Cursor.Valid() {
		return nil
	}
	// Native version 4 can store model rows as compact tuples. They are
	// independent of the cumulative counter and are not used as cursor proof.
	rows, ok := ReadCounterModels(stored.Value["deltaByModel"])
	if !ok {
		return nil
	}
	delete(stored.Value, "deltaByModel")
	object, err := output.Marshal(stored.Value)
	var reading core.ConsumptionReading
	if err != nil || json.Unmarshal(object, &reading) != nil || !core.ValidUUID(reading.Epoch) ||
		reading.Sequence == 0 || reading.Sequence > MaxInteger ||
		reading.ObservedAtMs == 0 || reading.ObservedAtMs > MaxInteger ||
		!ValidTotals(reading.UsageTokens) || reading.Gap && reading.Complete {
		return nil
	}
	if stored.Family != nil {
		f := stored.Family
		if f.Input > reading.InputTokens || f.Output > reading.OutputTokens || f.Cached > reading.CachedInputTokens ||
			!ValidTotals(core.UsageTokens{InputTokens: f.Input, OutputTokens: f.Output, CachedInputTokens: f.Cached}) {
			return nil
		}
	}
	reading.DeltaByModel = rows
	return &core.UsageCounterState{Value: reading, Cursor: stored.Cursor, Family: stored.Family}
}

// ReadCounterModels decodes native compact model tuples or named rows.
func ReadCounterModels(raw []byte) ([]core.UsageModel, bool) {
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
			// Native State::read (:296-305): five members, or six with the
			// one-hour writes.
			if json.Unmarshal(data, &tuple) != nil || len(tuple) < 5 || len(tuple) > 6 ||
				json.Unmarshal(tuple[0], &row.ModelID) != nil || json.Unmarshal(tuple[1], &row.InputTokens) != nil ||
				json.Unmarshal(tuple[2], &row.OutputTokens) != nil || json.Unmarshal(tuple[3], &row.CachedInputTokens) != nil ||
				json.Unmarshal(tuple[4], &row.CacheWriteTokens) != nil {
				return nil, false
			}
			if len(tuple) == 6 {
				var long *uint64
				if json.Unmarshal(tuple[5], &long) != nil || long == nil {
					return nil, false
				}
				row.CacheWrite1hTokens = core.OneHourTokens(*long)
			}
		} else if jsonv2.Unmarshal(data, &row, jsonv2.RejectUnknownMembers(true)) != nil {
			return nil, false
		}
		if !ValidModel(row.ModelID) || !ValidTotals(row.UsageTokens) ||
			row.CacheWriteTokens != nil && *row.CacheWriteTokens > row.InputTokens || !LongWritesFit(row) {
			return nil, false
		}
		rows = append(rows, row)
	}
	return rows, true
}

func Epoch() string {
	var raw [16]byte
	rand.Read(raw[:])
	raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
	text := hex.EncodeToString(raw[:])
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}

func Encode(fields map[string]json.RawMessage, context *ContextReading, reading *core.UsageCounterState) (*core.ResumeDriverState, *core.ConsumptionReading) {
	if context == nil && reading == nil {
		return nil, nil
	}
	if context != nil {
		var held ContextReading
		if json.Unmarshal(fields["usage"], &held) != nil || held.Tokens != context.Tokens ||
			!sameUsageWindow(held.Window, context.Window) || held.ObservedAtMs == 0 || held.ObservedAtMs > context.ObservedAtMs {
			fields["usage"], _ = output.Marshal(context)
		}
	}
	var value *core.ConsumptionReading
	if reading == nil {
		delete(fields, "consumption")
	} else {
		fields["consumption"] = CounterDocument(reading)
		value = &reading.Value
	}
	for _, optional := range []string{"noStartupIdle", "observed", "consumption", ""} {
		version := uint16(1)
		for i, key := range []string{"model", "usage", "activity", "consumption", "observed", "noStartupIdle"} {
			if fields[key] != nil {
				version = uint16(i + 1)
			}
		}
		document, err := output.Marshal(fields)
		if err == nil && len(document) <= maxStateBytes {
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
				fields["consumption"] = CounterDocument(&compact)
				document, err := output.Marshal(fields)
				if err == nil && len(document) <= maxStateBytes {
					return &core.ResumeDriverState{Version: 4, JSON: string(document)}, &compact.Value
				}
			}
			value = nil
		}
		delete(fields, optional)
	}
	return nil, nil
}

func CounterDocument(reading *core.UsageCounterState) json.RawMessage {
	counter := reading.Value
	rows := counter.DeltaByModel
	counter.DeltaByModel = nil
	encoded, _ := output.Marshal(counter)
	var value map[string]json.RawMessage
	_ = json.Unmarshal(encoded, &value)
	if rows != nil {
		value["deltaByModel"], _ = output.Marshal(CounterModelTuples(rows))
	}
	document := map[string]any{"value": value, "cursor": reading.Cursor}
	if reading.Family != nil {
		document["family"] = reading.Family
	}
	raw, _ := output.Marshal(document)
	return raw
}

func sameUsageWindow(a, b *uint64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
func ValidModel(model string) bool {
	return len(model) > 0 && len(model) <= 128 && model[0] != '-' &&
		!strings.ContainsFunc(model, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:/[]@", r))
		})
}

// CounterModelTuples is the native compact attribution representation
// (State::document :323-343): five members, and a sixth, the one-hour
// writes, only when it is not zero.
func CounterModelTuples(rows []core.UsageModel) [][]any {
	tuples := make([][]any, 0, len(rows))
	for _, row := range rows {
		tuple := []any{row.ModelID, row.InputTokens, row.OutputTokens, row.CachedInputTokens, row.CacheWriteTokens}
		if row.CacheWrite1hTokens != 0 {
			tuple = append(tuple, uint64(row.CacheWrite1hTokens))
		}
		tuples = append(tuples, tuple)
	}
	return tuples
}

// LongWritesFit is native ModelUsage::long_writes_fit
// (consumption/attribution.rs:40-46): one-hour writes are part of a known
// write count.
func LongWritesFit(row core.UsageModel) bool {
	return row.CacheWrite1hTokens == 0 || row.CacheWriteTokens != nil && uint64(row.CacheWrite1hTokens) <= *row.CacheWriteTokens
}

// MergeLongWrites is the one-hour half of native ModelUsage::merge
// (:57-62), called after the write counts are merged into row: the parts
// add up under a known write count, and without one there is nothing for
// them to be part of. False is native's overflow.
func MergeLongWrites(row *core.UsageModel, incoming core.OneHourTokens) bool {
	if row.CacheWriteTokens == nil {
		row.CacheWrite1hTokens = 0
		return true
	}
	if uint64(incoming) > MaxUint64-uint64(row.CacheWrite1hTokens) {
		return false
	}
	row.CacheWrite1hTokens += incoming
	return true
}

// MaxUint64 bounds the checked additions native makes on u64 counts.
const MaxUint64 = ^uint64(0)
