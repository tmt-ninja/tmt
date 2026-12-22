package orchestration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	planInputID    = "22222222-2222-4222-8222-222222222222"
	planInputNewID = "33333333-3333-4333-8333-333333333333"
	planInputSeat  = "10000000-0000-4000-8000-000000000001"
	planInput      = `{"id":"` + planInputID + `","name":"Quiet","revision":1,"priority":10,"enabled":true,"targets":[{"kind":"all"}],` +
		`"schedule":{"kind":"always"},"fields":{"sending":"leads"}}`
)

func writePlanInput(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlanInputFailureNamesItsFieldOrPosition(t *testing.T) {
	without := func(member string) string { return strings.Replace(planInput, member, "", 1) }
	with := func(old, replacement string) string { return strings.Replace(planInput, old, replacement, 1) }
	schedule := func(value string) string { return with(`{"kind":"always"}`, value) }
	fields := func(value string) string { return with(`{"sending":"leads"}`, value) }
	target := func(value string) string { return with(`{"kind":"all"}`, value) }
	members := func(value string) string { return with(`"fields":`, `"members":`+value+`,"fields":`) }
	weekly := func(old, replacement string) string {
		return schedule(strings.Replace(`{"kind":"weekly","anchorDate":"2026-12-21","intervalWeeks":1,"weekdays":[1,2],"start":"09:00","end":"17:00"}`, old, replacement, 1))
	}
	member := `{"identityId":"` + planInputSeat + `","fields":{}}`
	for _, tc := range []struct {
		name, body, field, reason string
		line, column              int
	}{
		{"empty", "", "", "empty", 1, 1},
		{"blank", " \n\t", "", "empty", 1, 1},
		{"truncated", "{\n  \"name\": ", "", "invalid-json", 2, 11},
		{"bad token", "{\n  \"näme\": nope}", "", "invalid-json", 2, 12},
		{"trailing data", planInput + "\n{}", "", "invalid-json", 2, 1},
		{"not an object", "[]", "", "wrong-type", 1, 1},
		{"null document", "null", "", "wrong-type", 1, 1},
		{"unknown", with(`"name"`, `"colour":1,"name"`), "colour", "unknown", 0, 0},
		{"unknown quoted", with(`"name"`, `"a b\u001b.c":1,"name"`), `["a b\x1b.c"]`, "unknown", 0, 0},
		{"unknown nested", fields(`{"state":"focus","mood":1}`), "fields.mood", "unknown", 0, 0},
		{"unknown in target", target(`{"kind":"all"},{"kind":"all","name":"x"}`), "targets[1].name", "unknown", 0, 0},
		{"duplicate", with(`"name"`, `"name":"A","name"`), "name", "duplicate", 0, 0},
		{"duplicate nested", target(`{"kind":"all"},{"kind":"all","kind":"all"}`), "targets[1].kind", "duplicate", 0, 0},
		{"duplicate below a numeric name", with(`"name"`, `"0":{"a":1,"a":2},"name"`), `["0"].a`, "duplicate", 0, 0},
		{"missing name", without(`"name":"Quiet",`), "name", "missing", 0, 0},
		{"missing priority", without(`"priority":10,`), "priority", "missing", 0, 0},
		{"missing enabled", without(`"enabled":true,`), "enabled", "missing", 0, 0},
		{"missing targets", without(`"targets":[{"kind":"all"}],`), "targets", "missing", 0, 0},
		{"missing schedule", without(`"schedule":{"kind":"always"},`), "schedule", "missing", 0, 0},
		{"missing fields", without(`,"fields":{"sending":"leads"}`), "fields", "missing", 0, 0},
		{"null id", with(`"`+planInputID+`"`, "null"), "id", "wrong-type", 0, 0},
		{"bad id", with(planInputID, "x"), "id", "invalid-value", 0, 0},
		{"blank name", with("Quiet", " "), "name", "invalid-value", 0, 0},
		{"number name", with(`"Quiet"`, "1"), "name", "wrong-type", 0, 0},
		{"text revision", with(`"revision":1`, `"revision":"1"`), "revision", "wrong-type", 0, 0},
		{"zero revision", with(`"revision":1`, `"revision":0`), "revision", "invalid-value", 0, 0},
		{"text priority", with(`10`, `"10"`), "priority", "wrong-type", 0, 0},
		{"null priority", with(`10`, `null`), "priority", "wrong-type", 0, 0},
		{"large priority", with(`10`, `9999999999`), "priority", "invalid-value", 0, 0},
		{"text enabled", with(`true`, `"true"`), "enabled", "wrong-type", 0, 0},
		{"object targets", with(`[{"kind":"all"}]`, `{}`), "targets", "wrong-type", 0, 0},
		{"no targets", target(""), "targets", "invalid-value", 0, 0},
		{"text target", target(`"all"`), "targets[0]", "wrong-type", 0, 0},
		{"target kind", target(`{"kind":"some"}`), "targets[0].kind", "invalid-value", 0, 0},
		{"target id", target(`{"kind":"identity","id":"x"}`), "targets[0].id", "invalid-value", 0, 0},
		{"target no pattern", target(`{"kind":"pattern"}`), "targets[0].pattern", "missing", 0, 0},
		{"target extra id", target(`{"kind":"all","id":"x"}`), "targets[0].id", "unknown", 0, 0},
		{"text schedule", schedule(`"always"`), "schedule", "wrong-type", 0, 0},
		{"schedule no kind", schedule(`{}`), "schedule.kind", "missing", 0, 0},
		{"schedule kind", schedule(`{"kind":"monthly"}`), "schedule.kind", "invalid-value", 0, 0},
		{"always with start", schedule(`{"kind":"always","start":"09:00"}`), "schedule.start", "unknown", 0, 0},
		{"once no end", schedule(`{"kind":"once","startMs":1}`), "schedule.endMs", "missing", 0, 0},
		{"once reversed", schedule(`{"kind":"once","startMs":2,"endMs":1}`), "schedule.endMs", "invalid-value", 0, 0},
		{"once at zero", schedule(`{"kind":"once","startMs":0,"endMs":1}`), "schedule.startMs", "invalid-value", 0, 0},
		{"daily weekdays", schedule(`{"kind":"daily","start":"09:00","end":"17:00","weekdays":[1]}`), "schedule.weekdays", "unknown", 0, 0},
		{"daily same", schedule(`{"kind":"daily","start":"09:00","end":"09:00"}`), "schedule.end", "invalid-value", 0, 0},
		{"daily all day", schedule(`{"kind":"daily","start":"09:00","end":"09:00","allDay":null}`), "schedule.allDay", "wrong-type", 0, 0},
		{"weekly start", weekly("09:00", "9am"), "schedule.start", "invalid-value", 0, 0},
		{"weekly end", weekly("17:00", "25:00"), "schedule.end", "invalid-value", 0, 0},
		{"weekly anchor", weekly("2026-12-21", "2026-02-30"), "schedule.anchorDate", "invalid-value", 0, 0},
		{"weekly interval", weekly(`"intervalWeeks":1`, `"intervalWeeks":3`), "schedule.intervalWeeks", "invalid-value", 0, 0},
		{"weekly repeated day", weekly("[1,2]", "[1,1]"), "schedule.weekdays", "invalid-value", 0, 0},
		{"weekly no days", weekly("[1,2]", "[]"), "schedule.weekdays", "invalid-value", 0, 0},
		{"weekly day names", weekly("[1,2]", `["Mon"]`), "schedule.weekdays", "wrong-type", 0, 0},
		{"state", fields(`{"state":"busy"}`), "fields.state", "invalid-value", 0, 0},
		{"receiving mode", fields(`{"receiving":{"mode":"later"}}`), "fields.receiving.mode", "invalid-value", 0, 0},
		{"receiving interval", fields(`{"receiving":{"mode":"batch","intervalMs":1}}`), "fields.receiving.intervalMs", "invalid-value", 0, 0},
		{"receiving extra interval", fields(`{"receiving":{"mode":"auto","intervalMs":60000}}`), "fields.receiving.intervalMs", "unknown", 0, 0},
		{"talk limit", fields(`{"talkLimit":0}`), "fields.talkLimit", "invalid-value", 0, 0},
		{"null members", members(`null`), "members", "wrong-type", 0, 0},
		{"member no fields", members(`[{"identityId":"` + planInputSeat + `"}]`), "members[0].fields", "missing", 0, 0},
		{"member twice", members(`[` + member + `,` + member + `]`), "members[1].identityId", "duplicate", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, failure := ReadCandidateFile(writePlanInput(t, tc.body))
			if failure == nil || failure.Code != "ORCH_INPUT_INVALID" || failure.Status != 1 || failure.Input == nil {
				t.Fatalf("failure = %+v", failure)
			}
			where := tc.field
			if tc.line != 0 {
				if at := failure.Input.Position; at == nil || at.Line != tc.line || at.Column != tc.column {
					t.Fatalf("position = %+v, want %d:%d", at, tc.line, tc.column)
				}
				where = "line "
			} else if failure.Input.Position != nil {
				t.Fatalf("position = %+v beside a field", failure.Input.Position)
			}
			if failure.Input.Field != tc.field || failure.Reason != tc.reason || !strings.Contains(failure.Message, "at "+where) {
				t.Fatalf("field %q, reason %q, message %q; want %q, %q", failure.Input.Field, failure.Reason, failure.Message, tc.field, tc.reason)
			}
		})
	}
	if _, failure := ReadCandidateFile(filepath.Join(t.TempDir(), "absent.json")); failure == nil || failure.Code != "ORCH_INPUT_INVALID" ||
		failure.Input == nil || failure.Input.Field != "--file" || failure.Reason != "unreadable" {
		t.Fatalf("absent file = %+v", failure)
	}
}

// Only a new plan may leave its id and revision to Core.
func TestNewPlanFileFillsItsIDAndRevision(t *testing.T) {
	id, revision := `"id":"`+planInputID+`",`, `"revision":1,`
	bare := strings.Replace(strings.Replace(planInput, id, "", 1), revision, "", 1)
	for body, want := range map[string]string{
		bare:                                  planInputNewID,
		planInput:                             planInputID,
		strings.Replace(planInput, id, "", 1): planInputNewID,
		strings.Replace(planInput, revision, "", 1): planInputID,
	} {
		plan, failure := ReadNewPlanFile(writePlanInput(t, body), planInputNewID)
		if failure != nil || plan.ID != want || plan.Revision != 1 || plan.Name != "Quiet" {
			t.Fatalf("%s = %+v, %v", body, plan, failure)
		}
	}
	if _, failure := ReadNewPlanFile(writePlanInput(t, strings.Replace(planInput, revision, `"revision":2,`, 1)), planInputNewID); failure == nil ||
		failure.Input == nil || failure.Input.Field != "revision" || failure.Reason != "invalid-value" {
		t.Fatalf("a new plan at revision 2 = %+v", failure)
	}
	for body, field := range map[string]string{bare: "id", strings.Replace(planInput, revision, "", 1): "revision"} {
		_, err := DecodeCandidate([]byte(body))
		var failure *core.RequestFailure
		if !errors.As(err, &failure) || failure.Input.Field != field || failure.Reason != "missing" {
			t.Fatalf("complete document without %s = %v", field, err)
		}
	}
}
