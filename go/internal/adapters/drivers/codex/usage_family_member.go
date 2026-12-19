//go:build darwin || linux

package codex

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"math"
	"os"
	"slices"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// familyMemberGrowth reads only the bounded interval after a retained cursor.
// It reports the complete-record end when the interval contains no token event.
func familyMemberGrowth(file *os.File, cursor core.UsageSourceCursor) (uint64, string) {
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Device != cursor.Device || info.Inode != cursor.Inode || info.Size < cursor.Offset || info.Size > math.MaxInt64 {
		return 0, "child-unreadable"
	}
	size := info.Size - cursor.Offset
	if size > usage.TailLimit {
		return 0, "child-backlog"
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(io.NewSectionReader(file, int64(cursor.Offset), int64(size)), data); err != nil {
		return 0, "child-unreadable"
	}
	whole := bytes.LastIndexByte(data, '\n') + 1
	data = data[:whole]
	if !utf8.Valid(data) {
		return 0, "child-unreadable"
	}
	var sawTokens bool
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var event struct {
			Kind *string `json:"type"`
		}
		if json.Unmarshal(line, &event) != nil || event.Kind == nil {
			return 0, "child-unreadable"
		}
		if *event.Kind == "event_msg" {
			info, tokens, _ := usageInfo(line)
			if tokens {
				if _, ok := usageTokens(info); !ok {
					return 0, "child-usage-unreadable"
				}
				sawTokens = true
			}
		}
	}
	if sawTokens {
		return 0, "child-unreadable"
	}
	return cursor.Offset + uint64(whole), ""
}

const (
	familyMemberLimit = 1024
	familyEdgeLimit   = 64
	familyReadLimit   = 64
)

// departedFamilyMembers includes each retained descendant of any session
// that now belongs to a different seat, before the caller opens any of them.
func departedFamilyMembers(members []core.UsageFamilyMember, others map[string]bool) map[string]bool {
	departed := make(map[string]bool)
	for _, member := range members {
		if others[member.Child] {
			departed[member.Child] = true
		}
	}
	for {
		before := len(departed)
		for _, member := range members {
			if departed[member.Parent] {
				departed[member.Child] = true
			}
		}
		if len(departed) == before {
			return departed
		}
	}
}

func familyCounts(tokens core.UsageTokens) core.UsageCounts {
	return core.UsageCounts{Input: tokens.InputTokens, Output: tokens.OutputTokens, Cached: tokens.CachedInputTokens}
}

func familyAddCounts(a, b core.UsageCounts) (core.UsageCounts, bool) {
	result := core.UsageCounts{Input: a.Input + b.Input, Output: a.Output + b.Output, Cached: a.Cached + b.Cached}
	return result, result.Valid()
}

func familyCovers(current, old core.UsageCounts) bool {
	return current.Input >= old.Input && current.Output >= old.Output && current.Cached >= old.Cached
}

func familyMemberContribution(m core.UsageFamilyMember) core.UsageCounts {
	total := familyCounts(m.State.Value.UsageTokens)
	input := total.Input - min(total.Input, m.Base.Input)
	return core.UsageCounts{Input: input, Output: total.Output - min(total.Output, m.Base.Output),
		Cached: min(input, total.Cached-min(total.Cached, m.Base.Cached))}
}

func familyKeepCounter(state core.UsageCounterState) core.UsageCounterState {
	state.Value.RateLimits = nil
	state.Value.Credits = nil
	if !state.Value.Complete {
		state.Value.ModelID = nil
	}
	state.Value.ServiceTier = nil
	state.Value.DeltaByModel = nil
	state.Family = nil
	return state
}

func familyMergeRows(rows, more []core.UsageModel) []core.UsageModel {
	if rows == nil {
		return slices.Clone(more)
	}
	merged := slices.Clone(rows)
	for _, row := range more {
		if !addUsageDelta(&merged, &row.ModelID, row.UsageTokens, core.UsageTokens{}, row.CacheWriteTokens, new(uint64)) {
			return nil
		}
		for _, combined := range merged {
			if !usage.ValidTotals(combined.UsageTokens) {
				return nil
			}
		}
	}
	return merged
}
