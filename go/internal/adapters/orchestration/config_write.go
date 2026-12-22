package orchestration

import (
	"context"
	json "encoding/json/v2"
	"maps"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// ConfigMutation is one native orchestration/write.rs OrchMutationDocument
// other than route.allow and talks.resume: its wire document and the
// changed_snapshot branch it applies at the preview instant.
type ConfigMutation interface {
	valid() bool
	// change returns the normalized document (native write.rs normalized)
	// and the changed snapshot.
	change(before core.OrchSnapshot, at uint64) (ConfigMutation, core.OrchSnapshot, error)
}

// FocusSet is native focus.set.
type FocusSet struct {
	Kind       string          `json:"kind"`
	IdentityID core.IdentityID `json:"identityId"`
	StartMs    uint64          `json:"startMs"`
	EndMs      uint64          `json:"endMs"`
}

func (m FocusSet) valid() bool {
	return m.Kind == "focus.set" && canonicalOrchID(string(m.IdentityID)) && core.ValidOrchFocusWindow(m.StartMs, m.EndMs)
}

func (m FocusSet) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	after, err := core.ChangeOrchFocus(before, m.IdentityID, &core.OrchTimeSlot{StartMs: m.StartMs, EndMs: m.EndMs})
	return m, after, err
}

// FocusClear is native focus.clear.
type FocusClear struct {
	Kind       string          `json:"kind"`
	IdentityID core.IdentityID `json:"identityId"`
}

func (m FocusClear) valid() bool {
	return m.Kind == "focus.clear" && canonicalOrchID(string(m.IdentityID))
}

func (m FocusClear) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	after, err := core.ChangeOrchFocus(before, m.IdentityID, nil)
	return m, after, err
}

// LeadsSet is native leads.set; an empty list clears the leads.
type LeadsSet struct {
	Kind        string            `json:"kind"`
	IdentityIDs []core.IdentityID `json:"identityIds"`
	ActorID     *core.IdentityID  `json:"actorId,omitempty"`
}

func (m LeadsSet) valid() bool {
	return m.Kind == "leads.set" && m.IdentityIDs != nil && len(m.IdentityIDs) <= core.OrchMaxMembers &&
		!slices.ContainsFunc(m.IdentityIDs, func(id core.IdentityID) bool { return !canonicalOrchID(string(id)) }) &&
		(m.ActorID == nil || canonicalOrchID(string(*m.ActorID)))
}

func (m LeadsSet) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	after, err := core.ChangeOrchLeads(before, m.ActorID, m.IdentityIDs)
	return m, after, err
}

// PlanAdd is native plan.add.
type PlanAdd struct {
	Kind      string       `json:"kind"`
	Candidate PlanDocument `json:"candidate"`
	plan      core.OrchPlan
}

// NewPlanAdd adds a candidate decoded from its file (orch_candidate_file).
func NewPlanAdd(plan core.OrchPlan) (PlanAdd, error) {
	document, err := PlanWireDocument(plan)
	return PlanAdd{Kind: "plan.add", Candidate: document, plan: plan}, err
}

func (m PlanAdd) valid() bool { return m.Kind == "plan.add" }

func (m PlanAdd) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	after, err := core.AddOrchPlan(before, m.plan)
	if slices.ContainsFunc(before.Plans, func(p core.OrchPlan) bool { return p.ID == m.plan.ID }) {
		return m, after, locateConflict(err, planDuplicate("id"))
	}
	return m, after, locateConflict(err, planCollision(before.Plans, m.plan))
}

// PlanSet is native plan.set; Plan selects by UUID or exact name and is
// normalized to the selected plan's ID.
type PlanSet struct {
	Kind      string       `json:"kind"`
	Plan      string       `json:"plan"`
	Candidate PlanDocument `json:"candidate"`
	plan      core.OrchPlan
}

func NewPlanSet(selector string, plan core.OrchPlan) (PlanSet, error) {
	document, err := PlanWireDocument(plan)
	return PlanSet{Kind: "plan.set", Plan: selector, Candidate: document, plan: plan}, err
}

func (m PlanSet) valid() bool { return m.Kind == "plan.set" }

func (m PlanSet) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	selected, failure := selectPlans(before.Plans, &m.Plan)
	if failure != nil {
		return nil, core.OrchSnapshot{}, failure
	}
	current := selected[0]
	if m.plan.ID != current.ID {
		return nil, core.OrchSnapshot{}, &core.OrchInputProblem{Field: "id", Reason: "invalid", Expected: "the selected plan's id"}
	}
	if m.plan.Revision != current.Revision {
		return nil, core.OrchSnapshot{}, core.ErrOrchConflict
	}
	m.Plan = current.ID
	after, err := core.SetOrchPlan(before, current.Revision, m.plan)
	return m, after, locateConflict(err, planCollision(before.Plans, m.plan))
}

func planDuplicate(field string) *core.OrchInputProblem {
	return &core.OrchInputProblem{Field: field, Reason: "duplicate", Expected: "a " + field + " no other plan uses"}
}

// planCollision names the field of candidate that another plan already holds.
func planCollision(plans []core.OrchPlan, candidate core.OrchPlan) *core.OrchInputProblem {
	for _, plan := range plans {
		switch {
		case plan.ID == candidate.ID:
		case plan.Name == candidate.Name:
			return planDuplicate("name")
		case plan.Priority == candidate.Priority:
			return planDuplicate("priority")
		}
	}
	return nil
}

// locateConflict adds the colliding field to a plan conflict.
func locateConflict(err error, problem *core.OrchInputProblem) error {
	if err != core.ErrOrchConflict || problem == nil {
		return err
	}
	failure := *core.ErrOrchConflict
	failure.Input = problem
	return &failure
}

// PlanRemove is native plan.rm, normalized like PlanSet.
type PlanRemove struct {
	Kind string `json:"kind"`
	Plan string `json:"plan"`
}

func (m PlanRemove) valid() bool { return m.Kind == "plan.rm" }

func (m PlanRemove) change(before core.OrchSnapshot, _ uint64) (ConfigMutation, core.OrchSnapshot, error) {
	selected, failure := selectPlans(before.Plans, &m.Plan)
	if failure != nil {
		return nil, core.OrchSnapshot{}, failure
	}
	m.Plan = selected[0].ID
	after, err := core.RemoveOrchPlan(before, selected[0].ID, selected[0].Revision)
	return m, after, err
}

// ConfigPreview is native orchestration_write's Preview document, the same
// shape as RouteAllowPreview with this mutation.
type ConfigPreview struct {
	SchemaVersion         uint8           `json:"schemaVersion"`
	ConfigurationRevision uint64          `json:"configurationRevision"`
	PreviewAtMs           uint64          `json:"previewAtMs"`
	TimeZone              string          `json:"timeZone"`
	Mutation              ConfigMutation  `json:"mutation"`
	Before                OverviewView    `json:"before"`
	After                 OverviewView    `json:"after"`
	Changes               []PreviewChange `json:"changes"`
	ValidUntilMs          *uint64         `json:"validUntilMs"`
	RequiresConsent       bool            `json:"requiresConsent"`
	PreviewDigest         string          `json:"previewDigest,omitempty"`
}

// ConfigResult is native orchestration_write's Apply document.
type ConfigResult struct {
	SchemaVersion         uint8         `json:"schemaVersion"`
	Changed               bool          `json:"changed"`
	ConfigurationRevision uint64        `json:"configurationRevision"`
	RequiresConsent       bool          `json:"requiresConsent"`
	Preview               ConfigPreview `json:"preview"`
}

func (p ConfigPreview) Approval() JobApplyConsent {
	return JobApplyConsent{Revision: p.ConfigurationRevision, AtMs: p.PreviewAtMs, Digest: p.PreviewDigest}
}

// PreviewConfig is native orchestration_write Preview for m at at.
func PreviewConfig(ctx context.Context, store routeAllowStore, m ConfigMutation, at uint64) (ConfigPreview, *core.RequestFailure) {
	page, err := store.ReadPolicySnapshot(ctx, core.OrchSnapshotQuery{})
	if err != nil {
		return ConfigPreview{}, readFailure(err)
	}
	calendar, err := LoadCalendar(page.Policy.TimeZone)
	if err != nil {
		return ConfigPreview{}, readFailure(err)
	}
	preview, _, failure := prepareConfig(page, calendar, m, at)
	if failure != nil {
		return ConfigPreview{}, failure
	}
	return preview, boundReadOutput(preview)
}

// ApplyConfig is native orchestration_write Apply: the preview recomputed
// under the writer must match the approved revision, instant and digest.
func ApplyConfig(ctx context.Context, store routeAllowStore, m ConfigMutation, approved JobApplyConsent, clock func() uint64) (ConfigResult, *core.RequestFailure) {
	if !m.valid() || approved.AtMs == 0 || !core.ValidJSSafeInteger(approved.AtMs) ||
		!core.ValidJSSafeInteger(approved.Revision) || !validJobDigest(approved.Digest) {
		return ConfigResult{}, readFailure(core.ErrOrchInput)
	}
	observed, err := store.ReadPolicySnapshot(ctx, core.OrchSnapshotQuery{})
	if err != nil {
		return ConfigResult{}, readFailure(err)
	}
	calendar, err := LoadCalendar(observed.Policy.TimeZone)
	if err != nil {
		return ConfigResult{}, readFailure(err)
	}
	var result ConfigResult
	_, err = store.UpdateOrchestration(ctx, func(current core.OrchStoredState) (core.OrchSnapshot, error) {
		now := clock()
		if now == 0 || !core.ValidJSSafeInteger(now) || approved.AtMs > now {
			return core.OrchSnapshot{}, core.ErrOrchInput
		}
		if current.Snapshot.Revision != approved.Revision || !reflect.DeepEqual(current.Snapshot.TimeZone, observed.Policy.TimeZone) {
			return core.OrchSnapshot{}, orchConfigConflict()
		}
		page := core.OrchSnapshotPage{Policy: current.Snapshot, IdentityIDs: current.IdentityIDs}
		preview, next, failure := prepareConfig(page, calendar, m, approved.AtMs)
		if failure != nil {
			return core.OrchSnapshot{}, failure
		}
		focus, isFocus := m.(FocusSet)
		if preview.PreviewDigest != approved.Digest || preview.ValidUntilMs != nil && now >= *preview.ValidUntilMs ||
			isFocus && focus.EndMs <= now {
			return core.OrchSnapshot{}, orchConfigConflict()
		}
		// Native refuses receiving changes until the Digest tick has
		// published its settings (digest revision 0).
		if current.Snapshot.DigestRevision == 0 && (!sameFocus(current.Snapshot.Focus, next.Focus) ||
			!reflect.DeepEqual(receivingConfiguration(current.Snapshot), receivingConfiguration(next))) {
			return core.OrchSnapshot{}, &core.RequestFailure{Code: "ORCH_RECEIVING_UNAVAILABLE",
				Message: "The Digest tick has not published its settings yet; run " + flavor.Binary + " digest tick or install Digest.", Status: 1}
		}
		result = ConfigResult{SchemaVersion: 1, Changed: next.Revision != current.Snapshot.Revision,
			ConfigurationRevision: next.Revision, Preview: preview}
		if failure := boundReadOutput(result); failure != nil {
			return core.OrchSnapshot{}, failure
		}
		return next, nil
	})
	if err != nil {
		return ConfigResult{}, readFailure(err)
	}
	return result, nil
}

func prepareConfig(page core.OrchSnapshotPage, calendar Calendar, m ConfigMutation, at uint64) (ConfigPreview, core.OrchSnapshot, *core.RequestFailure) {
	if !m.valid() || at == 0 || !core.ValidJSSafeInteger(at) {
		return ConfigPreview{}, core.OrchSnapshot{}, readFailure(core.ErrOrchInput)
	}
	normalized, candidate, err := m.change(page.Policy, at)
	if err != nil {
		return ConfigPreview{}, core.OrchSnapshot{}, readFailure(err)
	}
	before, failure := overview(page, calendar, at, 1, nil, at)
	if failure != nil {
		return ConfigPreview{}, core.OrchSnapshot{}, failure
	}
	current := page.Policy
	page.Policy = candidate
	after, failure := overview(page, calendar, at, 1, nil, at)
	if failure != nil {
		return ConfigPreview{}, core.OrchSnapshot{}, failure
	}
	// Native hashes the installed command name regardless of the Go flavor.
	const hint = "Base only. Create a plan with tmt orch plan add --help; personal focus: tmt orch focus --help."
	if before.EmptyState != nil {
		before.EmptyState = new(hint)
	}
	if after.EmptyState != nil {
		after.EmptyState = new(hint)
	}
	preview := ConfigPreview{SchemaVersion: 1, ConfigurationRevision: current.Revision, PreviewAtMs: at,
		TimeZone: calendar.Name(), Mutation: normalized, Before: before, After: after,
		Changes: changedMembers(before.Members, after.Members), RequiresConsent: true}
	for _, members := range [][]OverviewMember{before.Members, after.Members} {
		for _, member := range members {
			if end := member.NextChangeAtMs; end != nil && (preview.ValidUntilMs == nil || *end < *preview.ValidUntilMs) {
				preview.ValidUntilMs = end
			}
		}
	}
	preview.PreviewDigest, err = configDigest(preview, current)
	if err != nil {
		return ConfigPreview{}, core.OrchSnapshot{}, readFailure(core.ErrOrchInput)
	}
	return preview, candidate, nil
}

// configDigest is routeAllowDigest's guard over this preview.
func configDigest(preview ConfigPreview, current core.OrchSnapshot) (string, error) {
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
		Preview        ConfigPreview `json:"preview"`
		ConfiguredZone *string       `json:"configuredTimeZone"`
		DigestEnabled  bool          `json:"digestEnabled"`
		DigestRevision uint64        `json:"digestRevision"`
		BaseReceiving  []baseInput   `json:"baseReceiving"`
	}{preview, current.TimeZone, current.DigestEnabled, current.DigestRevision, inputs}
	data, err := json.Marshal(guard)
	if err != nil {
		return "", err
	}
	return framedOrchDigest("tmt-orchestration-preview-v1", data), nil
}

func sameFocus(a, b []core.OrchFocus) bool {
	return len(a) == 0 && len(b) == 0 || reflect.DeepEqual(a, b)
}

// receivingConfiguration is native write.rs receiving_configuration: the
// plans as they affect receiving, without names, revisions, sending,
// routine or talk limits, dropping what is left empty.
func receivingConfiguration(snapshot core.OrchSnapshot) []core.OrchPlan {
	strip := func(fields core.OrchPolicyFields) core.OrchPolicyFields {
		fields.Sending, fields.Routine, fields.TalkLimitPresent, fields.TalkLimit = nil, nil, false, nil
		return fields
	}
	plans := []core.OrchPlan{}
	for _, plan := range snapshot.Plans {
		plan.Revision, plan.Name = 0, ""
		plan.Fields = strip(plan.Fields)
		members := map[core.IdentityID]core.OrchPolicyFields{}
		for id, fields := range plan.Members {
			if fields = strip(fields); fields != (core.OrchPolicyFields{}) {
				members[id] = fields
			}
		}
		plan.Members = members
		if plan.Fields != (core.OrchPolicyFields{}) || len(members) > 0 {
			plans = append(plans, plan)
		}
	}
	return plans
}
