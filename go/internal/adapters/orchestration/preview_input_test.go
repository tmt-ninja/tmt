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

const testPlanUUID = "22222222-2222-4222-8222-222222222222"
const testIdentityUUID = "11111111-1111-4111-8111-111111111111"

func requireInvalidPlanField(t *testing.T, err error, wantField, wantReason string) {
	t.Helper()
	var failure *core.RequestFailure
	if !errors.As(err, &failure) {
		t.Fatalf("error = %T (%v), want *core.RequestFailure", err, err)
	}
	if failure.Code != "ORCH_INPUT_INVALID" || failure.Status != 1 {
		t.Fatalf("failure = %+v, want ORCH_INPUT_INVALID status 1", failure)
	}
	if failure.Changed == nil || *failure.Changed {
		t.Fatalf("failure.Changed = %v, want false", failure.Changed)
	}
	if failure.Field != wantField {
		t.Fatalf("failure.Field = %q, want %q (message: %q)", failure.Field, wantField, failure.Message)
	}
	if failure.Reason != wantReason {
		t.Fatalf("failure.Reason = %q, want %q (message: %q)", failure.Reason, wantReason, failure.Message)
	}
	if !strings.Contains(failure.Message, wantField) {
		t.Fatalf("failure.Message = %q does not name field %q", failure.Message, wantField)
	}
}

func TestDecodeNewCandidateDefaultsAndExplicitFields(t *testing.T) {
	minimal := jsontext.Value(`{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"focus"}}`)
	first, err := DecodeNewCandidate(minimal)
	if err != nil {
		t.Fatalf("DecodeNewCandidate(minimal) failed: %v", err)
	}
	if !core.IsCanonicalIdentityID(first.ID) || !canonicalOrchID(first.ID) {
		t.Fatalf("generated ID %q is not a canonical non-nil v4 UUID", first.ID)
	}
	if first.Revision != 1 {
		t.Fatalf("default revision = %d, want 1", first.Revision)
	}
	second, err := DecodeNewCandidate(minimal)
	if err != nil {
		t.Fatalf("second DecodeNewCandidate(minimal) failed: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("expected distinct generated IDs, both were %q", first.ID)
	}

	complete := jsontext.Value(`{"id":"` + testPlanUUID + `","name":"Quiet","revision":1,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"focus"}}`)
	got, err := DecodeNewCandidate(complete)
	if err != nil {
		t.Fatalf("DecodeNewCandidate(complete) failed: %v", err)
	}
	if got.ID != testPlanUUID || got.Revision != 1 {
		t.Fatalf("complete plan = (%q, %d), want (%q, 1)", got.ID, got.Revision, testPlanUUID)
	}

	if _, err := DecodeCandidate(minimal); err == nil {
		t.Fatal("DecodeCandidate accepted missing id")
	} else {
		requireInvalidPlanField(t, err, "id", "missing")
	}

	noRev := jsontext.Value(`{"id":"` + testPlanUUID + `","name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"focus"}}`)
	if _, err := DecodeCandidate(noRev); err == nil {
		t.Fatal("DecodeCandidate accepted missing revision")
	} else {
		requireInvalidPlanField(t, err, "revision", "missing")
	}

	for _, tc := range []struct {
		name   string
		raw    string
		field  string
		reason string
	}{
		{"empty file", "", "file", "empty"},
		{"whitespace file", "  \n\t ", "file", "empty"},
		{"invalid json", `{"name":"Quiet",`, "line 1, column 17", "invalid_json"},
		{"multiline invalid json", "{\n  \"name\": \"Quiet\",\n  \"priority\": x\n}", "line 3, column 15", "invalid_json"},
		{"trailing content", `{"name":"Quiet"} extra`, "line 1, column 18", "invalid_json"},
		{"root array", `[]`, "$", "wrong_type"},
		{"root null", `null`, "$", "wrong_type"},
		{"unknown root field", `{"extra":1,"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "extra", "unknown"},
		{"duplicate root name", `{"name":"A","name":"B","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "name", "duplicate"},
		{"duplicate nested name", `{"name":"A","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always","kind":"once"},"fields":{}}`, "schedule.kind", "duplicate"},
		{"explicit null id", `{"id":null,"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "id", "wrong_type"},
		{"explicit empty id", `{"id":"","name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "id", "invalid"},
		{"explicit nil uuid", `{"id":"00000000-0000-0000-0000-000000000000","name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "id", "invalid"},
		{"explicit revision 0", `{"name":"Quiet","revision":0,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "revision", "invalid"},
		{"explicit revision 2", `{"name":"Quiet","revision":2,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "revision", "invalid"},
		{"explicit negative revision", `{"name":"Quiet","revision":-1,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "revision", "invalid"},
		{"explicit string revision", `{"name":"Quiet","revision":"1","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "revision", "wrong_type"},
		{"missing name", `{"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "name", "missing"},
		{"wrong type name", `{"name":123,"priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "name", "wrong_type"},
		{"missing priority", `{"name":"Quiet","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "priority", "missing"},
		{"wrong type priority string", `{"name":"Quiet","priority":"high","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "priority", "wrong_type"},
		{"wrong type priority float", `{"name":"Quiet","priority":1.5,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "priority", "wrong_type"},
		{"missing enabled", `{"name":"Quiet","priority":10,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "enabled", "missing"},
		{"wrong type enabled", `{"name":"Quiet","priority":10,"enabled":"yes","targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`, "enabled", "wrong_type"},
		{"missing targets", `{"name":"Quiet","priority":10,"enabled":true,"schedule":{"kind":"always"},"fields":{}}`, "targets", "missing"},
		{"empty targets", `{"name":"Quiet","priority":10,"enabled":true,"targets":[],"schedule":{"kind":"always"},"fields":{}}`, "targets", "invalid"},
		{"target unknown field", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all","extra":1}],"schedule":{"kind":"always"},"fields":{}}`, "targets[0].extra", "unknown"},
		{"target missing id", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"identity"}],"schedule":{"kind":"always"},"fields":{}}`, "targets[0].id", "missing"},
		{"missing schedule", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"fields":{}}`, "schedule", "missing"},
		{"schedule wrong type", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":[],"fields":{}}`, "schedule", "wrong_type"},
		{"schedule missing kind", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{},"fields":{}}`, "schedule.kind", "missing"},
		{"schedule invalid kind", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"monthly"},"fields":{}}`, "schedule.kind", "invalid"},
		{"schedule once missing startMs", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"once","endMs":2000},"fields":{}}`, "schedule.startMs", "missing"},
		{"schedule once end before start", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"once","startMs":2000,"endMs":1000},"fields":{}}`, "schedule.endMs", "invalid"},
		{"schedule daily invalid start", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"25:00","end":"17:00"},"fields":{}}`, "schedule.start", "invalid"},
		{"schedule daily equal start end", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"09:00","end":"09:00"},"fields":{}}`, "schedule.end", "invalid"},
		{"schedule daily null allDay", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"09:00","end":"17:00","allDay":null},"fields":{}}`, "schedule.allDay", "wrong_type"},
		{"schedule daily extra field", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"09:00","end":"17:00","weekdays":[1]},"fields":{}}`, "schedule.weekdays", "unknown"},
		{"schedule weekly invalid anchor", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-13-01","intervalWeeks":1,"weekdays":[1]},"fields":{}}`, "schedule.anchorDate", "invalid"},
		{"schedule weekly bad interval", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":3,"weekdays":[1]},"fields":{}}`, "schedule.intervalWeeks", "invalid"},
		{"schedule weekly empty weekdays", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[]},"fields":{}}`, "schedule.weekdays", "invalid"},
		{"schedule weekly duplicate weekday", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[1,1]},"fields":{}}`, "schedule.weekdays[1]", "duplicate"},
		{"schedule weekly wrong type weekday", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[1,"2"]},"fields":{}}`, "schedule.weekdays[1]", "wrong_type"},
		{"schedule weekly out of range weekday", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"weekly","start":"09:00","end":"17:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[8]},"fields":{}}`, "schedule.weekdays[0]", "invalid"},
		{"missing fields", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"}}`, "fields", "missing"},
		{"fields null", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":null}`, "fields", "wrong_type"},
		{"fields unknown", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"bogus":1}}`, "fields.bogus", "unknown"},
		{"receiving batch missing intervalMs", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"receiving":{"mode":"batch"}}}`, "fields.receiving.intervalMs", "missing"},
		{"receiving batch bad intervalMs", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"receiving":{"mode":"batch","intervalMs":30000}}}`, "fields.receiving.intervalMs", "invalid"},
		{"talkLimit wrong type", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"talkLimit":"5"}}`, "fields.talkLimit", "wrong_type"},
		{"duplicate member id", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{},"members":[{"identityId":"` + testIdentityUUID + `","fields":{}},{"identityId":"` + testIdentityUUID + `","fields":{}}]}`, "members[1].identityId", "duplicate"},
		{"member fields unknown", `{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{},"members":[{"identityId":"` + testIdentityUUID + `","fields":{"oops":true}}]}`, "members[0].fields.oops", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeNewCandidate(jsontext.Value(tc.raw)); err == nil {
				t.Fatalf("DecodeNewCandidate accepted %s", tc.raw)
			} else {
				requireInvalidPlanField(t, err, tc.field, tc.reason)
			}
		})
	}
}

func TestReadNewCandidateFileErrors(t *testing.T) {
	dir := t.TempDir()
	_, missing := ReadNewCandidateFile(filepath.Join(dir, "missing.json"))
	requireInvalidPlanField(t, missing, "file", "unreadable")

	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, empty := ReadNewCandidateFile(emptyPath)
	requireInvalidPlanField(t, empty, "file", "empty")
}

type fakeRouteAllowStore struct {
	state core.OrchStoredState
}

func (s *fakeRouteAllowStore) ReadPolicySnapshot(context.Context, core.OrchSnapshotQuery) (core.OrchSnapshotPage, error) {
	return core.OrchSnapshotPage{Policy: s.state.Snapshot, IdentityIDs: s.state.IdentityIDs}, nil
}

func (s *fakeRouteAllowStore) UpdateOrchestration(_ context.Context, fn func(core.OrchStoredState) (core.OrchSnapshot, error)) (bool, error) {
	next, err := fn(s.state)
	if err != nil {
		return false, err
	}
	s.state.Snapshot = next
	return true, nil
}

func TestPlanAddConflictWhenPlansChangeBetweenPreviewAndApproval(t *testing.T) {
	zone := "UTC"
	memberID := core.IdentityID(testIdentityUUID)
	store := &fakeRouteAllowStore{
		state: core.OrchStoredState{
			IdentityIDs: []core.IdentityID{memberID},
			Snapshot: core.OrchSnapshot{
				TimeZone:       &zone,
				DigestEnabled:  true,
				DigestRevision: 1,
				Identities:     map[core.IdentityID]core.Name{memberID: "Alice"},
			},
		},
	}
	plan, err := DecodeNewCandidate(jsontext.Value(`{"name":"Quiet","priority":10,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"sending":"paused"}}`))
	if err != nil {
		t.Fatal(err)
	}
	mutation, err := NewPlanAdd(plan)
	if err != nil {
		t.Fatal(err)
	}
	const at = uint64(1_800_000_000_000)
	preview, problem := PreviewConfig(t.Context(), store, mutation, at)
	if problem != nil {
		t.Fatalf("PreviewConfig failed: %+v", problem)
	}
	if preview.Mutation.(PlanAdd).Candidate.ID != plan.ID || preview.Mutation.(PlanAdd).Candidate.Revision != 1 {
		t.Fatalf("preview did not keep generated ID/revision: %+v", preview.Mutation)
	}
	if len(store.state.Snapshot.Plans) != 0 {
		t.Fatalf("preview mutated stored plans: %+v", store.state.Snapshot.Plans)
	}

	// Simulate another plan written between preview and approval.
	rival := plan
	rival.ID = "33333333-3333-4333-8333-333333333333"
	rival.Name = "Rival"
	rival.Priority = 20
	afterRival, err := core.AddOrchPlan(store.state.Snapshot, rival)
	if err != nil {
		t.Fatal(err)
	}
	store.state.Snapshot = afterRival

	_, problem = ApplyConfig(t.Context(), store, mutation, preview.Approval(), func() uint64 { return at + 1_000 })
	if problem == nil || problem.Code != "ORCH_CONFLICT" || problem.Status != 5 {
		t.Fatalf("ApplyConfig after concurrent plan change = %+v, want ORCH_CONFLICT status 5", problem)
	}
	if len(store.state.Snapshot.Plans) != 1 || store.state.Snapshot.Plans[0].ID != rival.ID {
		t.Fatalf("conflicted ApplyConfig altered stored plans: %+v", store.state.Snapshot.Plans)
	}
}
