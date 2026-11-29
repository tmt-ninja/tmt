//go:build darwin || linux

// Package usage holds the first-party consumption state and source boundary.
package usage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const MaxInteger = 1<<53 - 1
const maxStateBytes = 4096

type Cursor struct {
	Device  uint64  `json:"dev"`
	Inode   uint64  `json:"ino"`
	Offset  uint64  `json:"offset"`
	Last    string  `json:"last,omitempty"`
	Request string  `json:"request,omitempty"`
	Counts  *Counts `json:"counts,omitempty"`
	Discard bool    `json:"discard,omitempty"`
}

type Counts struct {
	Input  uint64 `json:"input"`
	Output uint64 `json:"output"`
	Cached uint64 `json:"cached"`
}

func (c Counts) Tokens() core.UsageTokens {
	return core.UsageTokens{InputTokens: c.Input, OutputTokens: c.Output, CachedInputTokens: c.Cached}
}

type Carry struct {
	Input      uint64 `json:"input"`
	Output     uint64 `json:"output"`
	Cached     uint64 `json:"cached"`
	Incomplete bool   `json:"incomplete,omitempty"`
}

type State struct {
	Value  core.ConsumptionReading `json:"value"`
	Cursor *Cursor                 `json:"cursor,omitempty"`
	Family *Carry                  `json:"family,omitempty"`
}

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

func Previous(raw json.RawMessage) *State {
	var stored struct {
		Value  map[string]json.RawMessage `json:"value"`
		Cursor *Cursor                    `json:"cursor"`
		Family *Carry                     `json:"family"`
	}
	if json.Unmarshal(raw, &stored) != nil || stored.Cursor == nil {
		return nil
	}
	cursor := stored.Cursor
	if (cursor.Last != "") != (cursor.Counts != nil) || cursor.Last == "" && cursor.Request != "" ||
		cursor.Last != "" && !validFingerprint(cursor.Last) || cursor.Request != "" && !validFingerprint(cursor.Request) ||
		cursor.Counts != nil && !ValidTotals(cursor.Counts.Tokens()) {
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
	return &State{Value: reading, Cursor: stored.Cursor, Family: stored.Family}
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
		if !ValidModel(row.ModelID) || !ValidTotals(row.UsageTokens) ||
			row.CacheWriteTokens != nil && *row.CacheWriteTokens > row.InputTokens {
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

func Encode(fields map[string]json.RawMessage, context *ContextReading, reading *State) (*core.ResumeDriverState, *core.ConsumptionReading) {
	if context == nil && reading == nil {
		return nil, nil
	}
	if context != nil {
		var held ContextReading
		if json.Unmarshal(fields["usage"], &held) != nil || held.Tokens != context.Tokens ||
			!sameUsageWindow(held.Window, context.Window) || held.ObservedAtMs == 0 || held.ObservedAtMs > context.ObservedAtMs {
			fields["usage"], _ = json.Marshal(context)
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
		document, err := json.Marshal(fields)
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
				document, err := json.Marshal(fields)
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

func CounterDocument(reading *State) json.RawMessage {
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
func ValidModel(model string) bool {
	return len(model) > 0 && len(model) <= 128 && model[0] != '-' &&
		!strings.ContainsFunc(model, func(r rune) bool {
			return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._:/[]@", r))
		})
}

func validFingerprint(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}
