//go:build darwin || linux

package usage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Message is a normalized assistant usage record. IDs are hashes, never raw
// provider identifiers. The parser never returns record content.
type Message struct {
	ID, Request string
	Counts      core.UsageCounts
	CacheWrite  *uint64
	// CacheWrite1h is the part of CacheWrite written for one hour.
	CacheWrite1h core.OneHourTokens
	Model        *string
}

func HashID(id string) string {
	if len(id) == 0 || len(id) > 256 || strings.TrimSpace(id) == "" || strings.ContainsFunc(id, unicode.IsControl) {
		return ""
	}
	hash := sha256.Sum256([]byte(id))
	return hex.EncodeToString(hash[:])
}

// Appended follows the native append-only consumption cursor. It never charges
// historical records or reads past the fixed end of its admitted source.
func Appended(ctx context.Context, source *Source, previous *core.UsageCounterState, now uint64,
	parse func([]byte) (*Message, bool), tracksCacheWrite bool,
) *core.UsageCounterState {
	end := source.Cursor.Offset
	if uint64(len(source.Raw)) > end || now == 0 || now > MaxInteger {
		return nil
	}
	boundary := end == 0 || len(source.Raw) != 0 && source.Raw[len(source.Raw)-1] == '\n'
	if previous == nil {
		next := appendedBaseline(source, now, false, boundary)
		next.Value.Complete = boundary
		next.Value.DeltaByModel = []core.UsageModel{}
		if tracksCacheWrite {
			zero := uint64(0)
			next.Value.CacheWriteTokens = &zero
		}
		var latest *Message
		for line := range bytes.SplitAfterSeq(source.Tail, []byte{'\n'}) {
			if len(line) == 0 || line[len(line)-1] != '\n' {
				break
			}
			if ctx.Err() != nil {
				return nil
			}
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			if !utf8.Valid(line) {
				return nil
			}
			msg, valid := parse(line)
			if !valid {
				return nil
			}
			if msg != nil {
				latest = msg
			}
		}
		if ctx.Err() != nil || latest == nil && end > TailLimit {
			return nil
		}
		if latest != nil {
			next.Value.ModelID = latest.Model
			next.Cursor.Last, next.Cursor.Request, next.Cursor.Counts = latest.ID, latest.Request, &latest.Counts
		}
		return next
	}
	if now < previous.Value.ObservedAtMs || previous.Cursor == nil {
		return nil
	}
	old := *previous.Cursor
	if old.Device != source.Cursor.Device || old.Inode != source.Cursor.Inode ||
		end < old.Offset || end-old.Offset > uint64(len(source.Raw)) {
		return resetAppendedBaseline(source, previous, now, boundary)
	}
	if end == old.Offset && (previous.Value.Complete || !boundary) {
		return previous
	}
	next := *previous
	next.Cursor = &old
	next.Value.DeltaByModel = []core.UsageModel{}
	start := end - uint64(len(source.Raw))
	remaining := source.Raw[old.Offset-start:]
	var consumed uint64
	for line := range bytes.SplitAfterSeq(remaining, []byte{'\n'}) {
		if ctx.Err() != nil || len(line) == 0 || line[len(line)-1] != '\n' {
			break
		}
		consumed += uint64(len(line))
		if next.Cursor.Discard {
			next.Cursor.Discard = false
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if !utf8.Valid(line) {
			return resetAppendedBaseline(source, previous, now, boundary)
		}
		msg, valid := parse(line)
		if !valid || msg != nil && !appendMessage(&next, msg) {
			return resetAppendedBaseline(source, previous, now, boundary)
		}
	}
	complete := consumed == uint64(len(remaining))
	if consumed == 0 && complete == previous.Value.Complete {
		return previous
	}
	next.Cursor.Offset += consumed
	next.Value.Complete, next.Value.Gap = complete, false
	if complete {
		next.Value.IncompleteReason = nil
	}
	if next.Value.Sequence == MaxInteger {
		return nil
	}
	next.Value.Sequence++
	next.Value.ObservedAtMs = now
	return &next
}

func appendedBaseline(source *Source, now uint64, gap, boundary bool) *core.UsageCounterState {
	cursor := source.Cursor
	cursor.Discard = !boundary
	return &core.UsageCounterState{Cursor: &cursor, Value: core.ConsumptionReading{
		Epoch: Epoch(), Sequence: 1, ObservedAtMs: now, Complete: !gap, Gap: gap,
	}}
}

func resetAppendedBaseline(source *Source, previous *core.UsageCounterState, now uint64, boundary bool) *core.UsageCounterState {
	next := appendedBaseline(source, now, true, boundary)
	next.Value.RateLimits = previous.Value.RateLimits
	return next
}

func appendMessage(state *core.UsageCounterState, msg *Message) bool {
	cursor := state.Cursor
	if cursor.Last == msg.ID {
		return cursor.Request == msg.Request && cursor.Counts != nil && *cursor.Counts == msg.Counts
	}
	value := &state.Value
	value.InputTokens += msg.Counts.Input
	value.OutputTokens += msg.Counts.Output
	value.CachedInputTokens += msg.Counts.Cached
	if !ValidTotals(value.UsageTokens) {
		return false
	}
	value.CacheWriteTokens = addCache(value.CacheWriteTokens, msg.CacheWrite)
	value.ModelID = msg.Model
	value.DeltaByModel = groupMessage(value.DeltaByModel, msg)
	cursor.Last, cursor.Request, cursor.Counts = msg.ID, msg.Request, &msg.Counts
	return true
}

func groupMessage(rows []core.UsageModel, msg *Message) []core.UsageModel {
	if rows == nil || msg.Model == nil {
		return nil
	}
	for i := range rows {
		row := &rows[i]
		if row.ModelID != *msg.Model {
			continue
		}
		row.InputTokens += msg.Counts.Input
		row.OutputTokens += msg.Counts.Output
		row.CachedInputTokens += msg.Counts.Cached
		row.CacheWriteTokens = addCache(row.CacheWriteTokens, msg.CacheWrite)
		if !MergeLongWrites(row, msg.CacheWrite1h) {
			return nil
		}
		return rows
	}
	if len(rows) == 4 {
		return nil
	}
	return append(rows, core.UsageModel{ModelID: *msg.Model, UsageTokens: msg.Counts.Tokens(), CacheWriteTokens: msg.CacheWrite,
		CacheWrite1hTokens: msg.CacheWrite1h})
}

func addCache(a, b *uint64) *uint64 {
	if a == nil || b == nil {
		return nil
	}
	value := *a + *b
	return &value
}

// LatestContext searches the bounded tail without exposing content to callers.
func LatestContext(source *Source, now uint64, decode func([]byte) (uint64, bool)) *ContextReading {
	lines := bytes.Split(source.Tail, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		if !utf8.Valid(lines[i]) {
			continue
		}
		if tokens, ok := decode(lines[i]); ok && tokens <= MaxInteger {
			return &ContextReading{Tokens: tokens, ObservedAtMs: now}
		}
	}
	return nil
}
