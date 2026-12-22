package orchestration

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDecodeCandidateForAddGeneratesIDAndRevision1(t *testing.T) {
	raw := jsontext.Value(`{
		"name": "Night quiet",
		"priority": 10,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`)
	plan, err := DecodeCandidateForAdd(raw)
	if err != nil {
		t.Fatalf("DecodeCandidateForAdd failed: %v", err)
	}
	if !canonicalOrchID(plan.ID) {
		t.Fatalf("generated ID %q is not a canonical non-nil UUID", plan.ID)
	}
	if plan.Revision != 1 {
		t.Fatalf("revision = %d, want 1", plan.Revision)
	}
	if plan.Name != "Night quiet" || plan.Priority != 10 || !plan.Enabled {
		t.Fatalf("unexpected plan fields: %+v", plan)
	}
	second, err := DecodeCandidateForAdd(raw)
	if err != nil {
		t.Fatalf("second DecodeCandidateForAdd failed: %v", err)
	}
	if second.ID == plan.ID {
		t.Fatalf("expected distinct generated IDs, both were %q", plan.ID)
	}
	// Strict DecodeCandidate (used by plan set / preview) still requires id and revision.
	if _, err := DecodeCandidate(raw); err == nil {
		t.Fatal("DecodeCandidate accepted plan without id and revision")
	} else {
		var failure *core.RequestFailure
		if !errors.As(err, &failure) || failure.Code != "ORCH_INPUT_INVALID" || failure.Field != "id" || failure.Reason != "missing" {
			t.Fatalf("DecodeCandidate error = %#v, want ORCH_INPUT_INVALID field=id reason=missing", err)
		}
	}
}

func TestDecodeCandidateForAddAcceptsCompleteAndRejectsWrongRevision(t *testing.T) {
	const id = "22222222-2222-4222-8222-222222222222"
	complete := jsontext.Value(`{
		"id": "` + id + `",
		"name": "Complete",
		"revision": 1,
		"priority": 5,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`)
	plan, err := DecodeCandidateForAdd(complete)
	if err != nil {
		t.Fatalf("complete plan rejected: %v", err)
	}
	if plan.ID != id || plan.Revision != 1 {
		t.Fatalf("got id=%q rev=%d, want id=%q rev=1", plan.ID, plan.Revision, id)
	}

	wrongRev := jsontext.Value(strings.Replace(string(complete), `"revision": 1`, `"revision": 2`, 1))
	_, err = DecodeCandidateForAdd(wrongRev)
	var failure *core.RequestFailure
	if !errors.As(err, &failure) || failure.Code != "ORCH_INPUT_INVALID" || failure.Field != "revision" ||
		failure.Changed == nil || *failure.Changed {
		t.Fatalf("wrong revision error = %#v, want ORCH_INPUT_INVALID field=revision changed=false", err)
	}
}

func TestDecodeCandidateForAddFieldErrors(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantField  string
		wantReason string
	}{
		{
			name:       "empty file",
			raw:        "   \n\t ",
			wantField:  "file",
			wantReason: "empty",
		},
		{
			name:       "invalid json",
			raw:        `{"name": "Quiet", "priority": }`,
			wantField:  "line 1, column 31",
			wantReason: "invalid json",
		},
		{
			name:       "duplicate json key",
			raw:        `{"name":"A","name":"B","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantField:  "name",
			wantReason: "duplicate",
		},
		{
			name:       "unknown top-level field",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{},"extra":true}`,
			wantField:  "extra",
			wantReason: "unknown field",
		},
		{
			name:       "unknown nested schedule field",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always","extra":1},"fields":{}}`,
			wantField:  "schedule.extra",
			wantReason: "unknown field",
		},
		{
			name:       "missing schedule",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"fields":{}}`,
			wantField:  "schedule",
			wantReason: "missing",
		},
		{
			name:       "wrong type priority",
			raw:        `{"name":"A","priority":"high","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantField:  "priority",
			wantReason: "expected integer",
		},
		{
			name:       "wrong type enabled",
			raw:        `{"name":"A","priority":1,"enabled":"yes","targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantField:  "enabled",
			wantReason: "expected boolean",
		},
		{
			name:       "invalid schedule kind",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"monthly"},"fields":{}}`,
			wantField:  "schedule.kind",
			wantReason: "must be always, once, daily, or weekly",
		},
		{
			name:       "invalid schedule daily start",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"25:00","end":"17:00"},"fields":{}}`,
			wantField:  "schedule.start",
			wantReason: "must be HH:MM",
		},
		{
			name:       "invalid schedule once endMs before startMs",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"once","startMs":2000,"endMs":1000},"fields":{}}`,
			wantField:  "schedule.endMs",
			wantReason: "must be after startMs",
		},
		{
			name:       "invalid target id",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"identity","id":"bad"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantField:  "targets[0].id",
			wantReason: "must be a canonical non-nil UUID",
		},
		{
			name:       "invalid fields receiving intervalMs",
			raw:        `{"name":"A","priority":1,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"receiving":{"mode":"batch","intervalMs":1000}}}`,
			wantField:  "fields.receiving.intervalMs",
			wantReason: "must be positive whole minutes up to 24 hours",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeCandidateForAdd(jsontext.Value(tc.raw))
			var failure *core.RequestFailure
			if !errors.As(err, &failure) {
				t.Fatalf("err = %v, want *core.RequestFailure", err)
			}
			if failure.Code != "ORCH_INPUT_INVALID" {
				t.Errorf("code = %q, want ORCH_INPUT_INVALID", failure.Code)
			}
			if failure.Field != tc.wantField {
				t.Errorf("field = %q, want %q (message: %s)", failure.Field, tc.wantField, failure.Message)
			}
			if failure.Reason != tc.wantReason {
				t.Errorf("reason = %q, want %q (message: %s)", failure.Reason, tc.wantReason, failure.Message)
			}
			if failure.Changed == nil || *failure.Changed {
				t.Errorf("changed = %v, want false", failure.Changed)
			}
			if !strings.Contains(failure.Message, tc.wantField) {
				t.Errorf("message %q does not name field %q", failure.Message, tc.wantField)
			}
		})
	}
}

func TestReadPlanAddCandidateFileEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, failure := ReadPlanAddCandidateFile(path)
	if failure == nil || failure.Code != "ORCH_INPUT_INVALID" || failure.Field != "file" || failure.Reason != "empty" ||
		failure.Changed == nil || *failure.Changed {
		t.Fatalf("empty file failure = %#v, want ORCH_INPUT_INVALID field=file reason=empty changed=false", failure)
	}
}

type planConfigStore struct {
	state  core.OrchStoredState
	writes int
}

func (s *planConfigStore) ReadPolicySnapshot(context.Context, core.OrchSnapshotQuery) (core.OrchSnapshotPage, error) {
	return core.OrchSnapshotPage{Policy: s.state.Snapshot, IdentityIDs: s.state.IdentityIDs}, nil
}

func (s *planConfigStore) UpdateOrchestration(_ context.Context, build func(core.OrchStoredState) (core.OrchSnapshot, error)) (bool, error) {
	next, err := build(s.state)
	if err != nil {
		return false, err
	}
	changed := next.Revision != s.state.Snapshot.Revision
	s.state.Snapshot = next
	if changed {
		s.writes++
	}
	return changed, nil
}

func TestPlanAddPreviewApplySameIDAndConflictOnPlanChange(t *testing.T) {
	const at = uint64(1_800_000_000_000)
	tz := "UTC"
	store := &planConfigStore{
		state: core.OrchStoredState{
			Snapshot: core.OrchSnapshot{
				TimeZone: &tz,
				Identities: map[core.IdentityID]core.Name{
					"10000000-0000-4000-8000-000000000001": "Alice",
				},
			},
			IdentityIDs: []core.IdentityID{"10000000-0000-4000-8000-000000000001"},
		},
	}

	raw := jsontext.Value(`{
		"name": "Quiet",
		"priority": 10,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`)
	plan, err := DecodeCandidateForAdd(raw)
	if err != nil {
		t.Fatalf("DecodeCandidateForAdd: %v", err)
	}
	mutation, err := NewPlanAdd(plan)
	if err != nil {
		t.Fatalf("NewPlanAdd: %v", err)
	}

	preview, failure := PreviewConfig(t.Context(), store, mutation, at)
	if failure != nil {
		t.Fatalf("PreviewConfig: %#v", failure)
	}
	if store.writes != 0 || len(store.state.Snapshot.Plans) != 0 {
		t.Fatalf("preview mutated store: writes=%d plans=%d", store.writes, len(store.state.Snapshot.Plans))
	}
	previewMutation, ok := preview.Mutation.(PlanAdd)
	if !ok || previewMutation.Candidate.ID != plan.ID || previewMutation.Candidate.Revision != 1 {
		t.Fatalf("preview mutation = %#v, want PlanAdd id=%q rev=1", preview.Mutation, plan.ID)
	}

	// Simulate another plan change between preview and approval.
	other := plan
	other.ID = "33333333-3333-4333-8333-333333333333"
	other.Name = "Other"
	other.Priority = 20
	store.state.Snapshot, err = core.AddOrchPlan(store.state.Snapshot, other)
	if err != nil {
		t.Fatalf("AddOrchPlan other: %v", err)
	}
	if _, failure := ApplyConfig(t.Context(), store, mutation, preview.Approval(), func() uint64 { return at }); failure == nil || failure.Code != "ORCH_CONFLICT" {
		t.Fatalf("stale apply = %#v, want ORCH_CONFLICT", failure)
	}
	if store.writes != 0 || len(store.state.Snapshot.Plans) != 1 {
		t.Fatalf("conflicted apply mutated store: writes=%d plans=%d", store.writes, len(store.state.Snapshot.Plans))
	}

	// Fresh preview + apply saves the exact same generated ID.
	freshPreview, failure := PreviewConfig(t.Context(), store, mutation, at)
	if failure != nil {
		t.Fatalf("fresh PreviewConfig: %#v", failure)
	}
	result, failure := ApplyConfig(t.Context(), store, mutation, freshPreview.Approval(), func() uint64 { return at })
	if failure != nil || !result.Changed {
		t.Fatalf("fresh ApplyConfig = %+v, %#v", result, failure)
	}
	if store.writes != 1 || len(store.state.Snapshot.Plans) != 2 {
		t.Fatalf("apply store state: writes=%d plans=%d", store.writes, len(store.state.Snapshot.Plans))
	}
	var found bool
	for _, saved := range store.state.Snapshot.Plans {
		if saved.ID == plan.ID {
			found = true
			if saved.Revision != 1 {
				t.Fatalf("saved revision = %d, want 1", saved.Revision)
			}
		}
	}
	if !found {
		t.Fatalf("saved plans %+v do not contain generated ID %q", store.state.Snapshot.Plans, plan.ID)
	}

	// Duplicate plan name reports field "name" and reason "duplicate".
	dupPlan, err := DecodeCandidateForAdd(jsontext.Value(`{
		"name": "Quiet",
		"priority": 30,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`))
	if err != nil {
		t.Fatalf("DecodeCandidateForAdd dup: %v", err)
	}
	dupMut, err := NewPlanAdd(dupPlan)
	if err != nil {
		t.Fatalf("NewPlanAdd dup: %v", err)
	}
	_, failure = PreviewConfig(t.Context(), store, dupMut, at)
	if failure == nil || failure.Code != "ORCH_CONFLICT" || failure.Field != "name" || failure.Reason != "duplicate" ||
		failure.Changed == nil || *failure.Changed || !strings.Contains(failure.Message, "name") {
		t.Fatalf("duplicate name failure = %#v, want ORCH_CONFLICT field=name reason=duplicate changed=false", failure)
	}
}
