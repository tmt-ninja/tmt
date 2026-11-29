package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type opsRecentResponseItem struct {
	ResponseID    string          `json:"responseId"`
	Text          string          `json:"text"`
	EndedMs       uint64          `json:"endedMs"`
	Provider      string          `json:"provider"`
	Truncated     bool            `json:"truncated"`
	OriginalBytes uint64          `json:"originalBytes"`
	SessionID     *string         `json:"sessionId,omitempty"`
	RequestID     *core.RequestID `json:"requestId,omitempty"`
	InputBatchID  *string         `json:"inputBatchId,omitempty"`
}

type opsResponseCoverage struct {
	OlderDropped     bool    `json:"olderDropped"`
	DroppedThroughMs *uint64 `json:"droppedThroughMs,omitempty"`
}

type opsResponseCapture struct {
	Enabled bool `json:"enabled"`
}

type opsRecentResponseDocument struct {
	IdentityID core.IdentityID         `json:"identityId"`
	Items      []opsRecentResponseItem `json:"items"`
	Coverage   opsResponseCoverage     `json:"coverage"`
	NextBefore *uint64                 `json:"nextBefore,omitempty"`
	Capture    *opsResponseCapture     `json:"capture,omitempty"`
}

func (s *requestSession) respondOpsRecentResponses(ctx context.Context, request Request, now uint64) (any, *Fault) {
	input, ok := decodeOpsRecentResponses(request.Input)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	page, err := s.store.ReadRecentResponses(ctx, core.RecentResponseQuery{
		IdentityID: input.identityID, Limit: input.limit, Before: input.before, NowMs: now,
	})
	if err != nil {
		return nil, unavailable()
	}
	return projectOpsRecentResponses(input.identityID, page), nil
}

func projectOpsRecentResponses(id core.IdentityID, page core.RecentResponsePage) opsRecentResponseDocument {
	result := opsRecentResponseDocument{
		IdentityID: id, Items: make([]opsRecentResponseItem, 0, len(page.Items)), NextBefore: page.NextBefore,
		Coverage: opsResponseCoverage{OlderDropped: page.DroppedThroughMs != nil, DroppedThroughMs: page.DroppedThroughMs},
		Capture:  opsCaptureStatus(page.RememberedDriver),
	}
	for _, row := range page.Items {
		result.Items = append(result.Items, projectOpsRecentResponse(row))
	}
	return result
}

func projectOpsRecentResponse(row core.RecentResponseItem) opsRecentResponseItem {
	return opsRecentResponseItem{
		ResponseID: "rsp_" + strconv.FormatUint(row.Sequence, 10),
		Text:       row.Text, EndedMs: row.EndedMs, Provider: row.Provider, Truncated: row.Truncated,
		OriginalBytes: row.OriginalBytes, SessionID: row.SessionID, RequestID: row.RequestID, InputBatchID: row.InputBatchID,
	}
}

func opsCaptureStatus(driver *core.DriverName) *opsResponseCapture {
	if driver == nil {
		return nil
	}
	switch *driver {
	case core.DriverClaude:
		return &opsResponseCapture{Enabled: claude.HasSetupStopObserver()}
	case core.DriverCodex:
		return &opsResponseCapture{Enabled: codex.HasSetupStopObserver()}
	case "agy":
		return &opsResponseCapture{Enabled: agy.HasSetupStopObserver()}
	case "pi":
		// Per-launch providers do not use an installed Stop entry.
		return &opsResponseCapture{Enabled: true}
	default:
		return nil
	}
}

const opsResponsesRecent = "responses.recent"

type opsRecentResponsesInput struct {
	identityID core.IdentityID
	limit      uint64
	before     *uint64
}

// Native responses::decode distinguishes absence from null, including before=0.
func decodeOpsRecentResponses(raw jsontext.Value) (opsRecentResponsesInput, bool) {
	var wire struct {
		IdentityID core.IdentityID `json:"identityId"`
		Limit      jsontext.Value  `json:"limit"`
		Before     jsontext.Value  `json:"before"`
	}
	if !decodeObject(raw, &wire) || !validOpsReferenceID(string(wire.IdentityID)) {
		return opsRecentResponsesInput{}, false
	}
	result := opsRecentResponsesInput{identityID: wire.IdentityID, limit: 10}
	if wire.Limit != nil && (wire.Limit.Kind() != '0' ||
		json.Unmarshal(wire.Limit, &result.limit) != nil || result.limit == 0 || result.limit > 50) {
		return opsRecentResponsesInput{}, false
	}
	if wire.Before != nil {
		var before uint64
		if wire.Before.Kind() != '0' ||
			json.Unmarshal(wire.Before, &before) != nil || !core.ValidJSSafeInteger(before) {
			return opsRecentResponsesInput{}, false
		}
		result.before = &before
	}
	return result, true
}
