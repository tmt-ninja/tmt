package orchestration

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"maps"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const orchConfigInputLimit = PlanDocumentLimit + 8192

type RouteAllow struct {
	Kind    string           `json:"kind"`
	FromID  core.IdentityID  `json:"fromId"`
	ToID    core.IdentityID  `json:"toId"`
	UntilMs uint64           `json:"untilMs"`
	ActorID *core.IdentityID `json:"actorId,omitempty"`
}

func (m RouteAllow) valid() bool {
	return m.Kind == "route.allow" && canonicalOrchID(string(m.FromID)) && canonicalOrchID(string(m.ToID)) &&
		m.UntilMs > 0 && core.ValidJSSafeInteger(m.UntilMs) &&
		(m.ActorID == nil || canonicalOrchID(string(*m.ActorID)))
}

func DecodeRouteAllow(data jsontext.Value) (RouteAllow, *JobApplyConsent, bool) {
	if len(data) > orchConfigInputLimit {
		return RouteAllow{}, nil, false
	}
	raw, apply, ok := decodeOrchWriteEnvelope(data)
	var m RouteAllow
	if !ok || raw.Kind() != '{' || !readStrict(raw, &m) || !m.valid() {
		return RouteAllow{}, nil, false
	}
	return m, apply, true
}

type RouteAllowPreview struct {
	SchemaVersion         uint8           `json:"schemaVersion"`
	ConfigurationRevision uint64          `json:"configurationRevision"`
	PreviewAtMs           uint64          `json:"previewAtMs"`
	TimeZone              string          `json:"timeZone"`
	Mutation              RouteAllow      `json:"mutation"`
	Before                OverviewView    `json:"before"`
	After                 OverviewView    `json:"after"`
	Changes               []PreviewChange `json:"changes"`
	ValidUntilMs          *uint64         `json:"validUntilMs"`
	RequiresConsent       bool            `json:"requiresConsent"`
	PreviewDigest         string          `json:"previewDigest,omitempty"`
}

type RouteAllowResult struct {
	SchemaVersion         uint8             `json:"schemaVersion"`
	Changed               bool              `json:"changed"`
	ConfigurationRevision uint64            `json:"configurationRevision"`
	RequiresConsent       bool              `json:"requiresConsent"`
	Preview               RouteAllowPreview `json:"preview"`
}

type routeAllowStore interface {
	ReadPolicySnapshot(context.Context, core.OrchSnapshotQuery) (core.OrchSnapshotPage, error)
	ports.OrchConfigWriter
}

func (p RouteAllowPreview) Approval() JobApplyConsent {
	return JobApplyConsent{Revision: p.ConfigurationRevision, AtMs: p.PreviewAtMs, Digest: p.PreviewDigest}
}

func PreviewRouteAllow(ctx context.Context, reader ports.OrchReader, m RouteAllow, at uint64) (RouteAllowPreview, *core.RequestFailure) {
	page, err := reader.ReadPolicySnapshot(ctx, core.OrchSnapshotQuery{})
	if err != nil {
		return RouteAllowPreview{}, readFailure(err)
	}
	calendar, err := LoadCalendar(page.Policy.TimeZone)
	if err != nil {
		return RouteAllowPreview{}, readFailure(err)
	}
	preview, _, failure := prepareRouteAllow(page, calendar, m, at)
	if failure != nil {
		return RouteAllowPreview{}, failure
	}
	return preview, boundReadOutput(preview)
}

func ApplyRouteAllow(ctx context.Context, store routeAllowStore, m RouteAllow, approved JobApplyConsent, clock func() uint64) (RouteAllowResult, *core.RequestFailure) {
	if !m.valid() || approved.AtMs == 0 || !core.ValidJSSafeInteger(approved.AtMs) ||
		!core.ValidJSSafeInteger(approved.Revision) || !validJobDigest(approved.Digest) {
		return RouteAllowResult{}, readFailure(core.ErrOrchInput)
	}
	// Resolve the zone before the writer, then compare its configured selection
	// in the locked state. The preview itself is always recomputed under lock.
	observed, err := store.ReadPolicySnapshot(ctx, core.OrchSnapshotQuery{})
	if err != nil {
		return RouteAllowResult{}, readFailure(err)
	}
	calendar, err := LoadCalendar(observed.Policy.TimeZone)
	if err != nil {
		return RouteAllowResult{}, readFailure(err)
	}
	var result RouteAllowResult
	_, err = store.UpdateOrchestration(ctx, func(current core.OrchStoredState) (core.OrchSnapshot, error) {
		now := clock()
		if now == 0 || !core.ValidJSSafeInteger(now) || approved.AtMs > now {
			return core.OrchSnapshot{}, core.ErrOrchInput
		}
		if current.Snapshot.Revision != approved.Revision || !reflect.DeepEqual(current.Snapshot.TimeZone, observed.Policy.TimeZone) {
			return core.OrchSnapshot{}, orchConfigConflict()
		}
		page := core.OrchSnapshotPage{Policy: current.Snapshot, IdentityIDs: current.IdentityIDs}
		preview, next, failure := prepareRouteAllow(page, calendar, m, approved.AtMs)
		if failure != nil {
			return core.OrchSnapshot{}, failure
		}
		if preview.PreviewDigest != approved.Digest || preview.ValidUntilMs != nil && now >= *preview.ValidUntilMs {
			return core.OrchSnapshot{}, orchConfigConflict()
		}
		result = RouteAllowResult{SchemaVersion: 1, Changed: next.Revision != current.Snapshot.Revision,
			ConfigurationRevision: next.Revision, Preview: preview}
		if failure := boundReadOutput(result); failure != nil {
			return core.OrchSnapshot{}, failure
		}
		return next, nil
	})
	if err != nil {
		return RouteAllowResult{}, readFailure(err)
	}
	return result, nil
}

func prepareRouteAllow(page core.OrchSnapshotPage, calendar Calendar, m RouteAllow, at uint64) (RouteAllowPreview, core.OrchSnapshot, *core.RequestFailure) {
	if !m.valid() || at == 0 || !core.ValidJSSafeInteger(at) {
		return RouteAllowPreview{}, core.OrchSnapshot{}, readFailure(core.ErrOrchInput)
	}
	candidate, err := core.ChangeOrchRouteGrant(page.Policy,
		core.OrchRouteGrant{FromID: m.FromID, ToID: m.ToID, UntilMs: m.UntilMs, GrantedBy: m.ActorID}, at)
	if err != nil {
		return RouteAllowPreview{}, core.OrchSnapshot{}, readFailure(err)
	}
	before, failure := overview(page, calendar, at, 1, nil, at)
	if failure != nil {
		return RouteAllowPreview{}, core.OrchSnapshot{}, failure
	}
	current := page.Policy
	page.Policy = candidate
	after, failure := overview(page, calendar, at, 1, nil, at)
	if failure != nil {
		return RouteAllowPreview{}, core.OrchSnapshot{}, failure
	}
	// Native hashes the installed command name regardless of the Go flavor.
	if before.EmptyState != nil {
		const hint = "Base only. Create a plan with tmt orch plan add --help; personal focus: tmt orch focus --help."
		before.EmptyState, after.EmptyState = new(hint), new(hint)
	}
	preview := RouteAllowPreview{SchemaVersion: 1, ConfigurationRevision: current.Revision, PreviewAtMs: at,
		TimeZone: calendar.Name(), Mutation: m, Before: before, After: after, Changes: changedMembers(before.Members, after.Members), RequiresConsent: true}
	for _, members := range [][]OverviewMember{before.Members, after.Members} {
		for _, member := range members {
			if end := member.NextChangeAtMs; end != nil && (preview.ValidUntilMs == nil || *end < *preview.ValidUntilMs) {
				preview.ValidUntilMs = end
			}
		}
	}
	preview.PreviewDigest, err = routeAllowDigest(preview, current)
	if err != nil {
		return RouteAllowPreview{}, core.OrchSnapshot{}, readFailure(core.ErrOrchInput)
	}
	return preview, candidate, nil
}

func routeAllowDigest(preview RouteAllowPreview, current core.OrchSnapshot) (string, error) {
	type baseInput struct {
		IdentityID core.IdentityID   `json:"identityId"`
		Revision   uint64            `json:"revision"`
		Receiving  receivingDocument `json:"receiving"`
	}
	inputs := make([]baseInput, 0, len(current.BaseReceiving))
	for _, id := range slices.Sorted(maps.Keys(current.BaseReceiving)) {
		inputs = append(inputs, baseInput{IdentityID: id, Revision: current.DigestRevision, Receiving: receivingDocument(current.BaseReceiving[id])})
	}
	guard := struct {
		Preview        RouteAllowPreview `json:"preview"`
		ConfiguredZone *string           `json:"configuredTimeZone"`
		DigestEnabled  bool              `json:"digestEnabled"`
		DigestRevision uint64            `json:"digestRevision"`
		BaseReceiving  []baseInput       `json:"baseReceiving"`
	}{preview, current.TimeZone, current.DigestEnabled, current.DigestRevision, inputs}
	data, err := json.Marshal(guard)
	if err != nil {
		return "", err
	}
	return framedOrchDigest("tmt-orchestration-preview-v1", data), nil
}

func DefaultRouteAllowUntil(ctx context.Context, reader ports.OrchReader, from core.IdentityID, at uint64) (uint64, *core.RequestFailure) {
	page, calendar, _, err := overviewSnapshot(ctx, reader, OverviewQuery{}, at)
	if err != nil {
		return 0, readFailure(err)
	}
	effective, err := core.ResolveOrchEffective(page.Policy, from, at, calendar)
	if err != nil {
		return 0, readFailure(err)
	}
	end := at + core.OrchMaxGrantMs
	if effective.NextChangeAtMs != nil {
		end = min(end, *effective.NextChangeAtMs)
	}
	return end, nil
}

func orchConfigConflict() *core.RequestFailure {
	return &core.RequestFailure{Code: "ORCH_CONFLICT",
		Message: "Not saved: the settings changed at the same moment, or another plan has this name or priority. Run the command again.", Status: 5}
}
