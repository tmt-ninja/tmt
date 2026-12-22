package orchestration

import (
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDecodeCandidateNamesNestedMembers(t *testing.T) {
	const member = `10000000-0000-4000-8000-000000000001`
	const base = `{"id":"22222222-2222-4222-8222-222222222222","name":"Night","revision":1,"priority":1,` +
		`"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`
	if _, err := DecodeCandidate([]byte(base)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, new, field, reason string }{
		{`"fields":{}`, `"fields":{"receiving":{"mode":"batch","intervalMs":1}}`, "fields.receiving.intervalMs", "whole minutes"},
		{`"fields":{}`, `"fields":{"talkLimit":0}`, "fields.talkLimit", "positive integer"},
		{`"fields":{}`, `"fields":{},"members":[{"identityId":"` + member + `","fields":{"routine":"go"}}]`, "members[0].fields.routine", "expected one of"},
		{`"fields":{}`, `"fields":{},"members":null`, "members", "expected a list"},
		{`{"kind":"all"}`, `{"kind":"all"},{"kind":"all","kind":"all"}`, "targets[1].kind", "duplicate field"},
		{`{"kind":"always"}`, `{"kind":"once","startMs":2,"endMs":1}`, "schedule.endMs", "after startMs"},
		{`{"kind":"always"}`, `{"kind":"weekly","start":"01:00","end":"02:00","anchorDate":"2026-01-05","intervalWeeks":1,"weekdays":[1,1]}`,
			"schedule.weekdays", "distinct days"},
		{`{"kind":"always"}`, `{"kind":"always","start":"01:00"}`, "schedule.start", "unknown field"},
		{`"fields":{}}`, `"fields":{}} {}`, "file", "unexpected data"},
	} {
		_, err := DecodeCandidate([]byte(strings.Replace(base, tc.old, tc.new, 1)))
		var input *core.OrchInputError
		if !errors.As(err, &input) || !errors.Is(err, core.ErrOrchInput) ||
			input.Field != tc.field || !strings.Contains(input.Reason, tc.reason) {
			t.Errorf("%s: got %v, want %s: %s", tc.new, err, tc.field, tc.reason)
		}
	}
}
