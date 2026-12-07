package api

import (
	"encoding/json"
	"testing"
)

// Results a script reads from `tmt api`, in native's written member order:
// api/forms.rs :177 and api/skills.rs remove :128-132.
func TestOpsResultsFollowNativeMemberOrder(t *testing.T) {
	for _, row := range []struct {
		name string
		got  any
		want string
	}{
		{"forms.answer", formAnswered{"form_1", true}, `{"formId":"form_1","delivered":true}`},
		{"skills.remove", skillsRemoved{"ops", []string{"a"}, []string{}}, `{"owner":"ops","removed":["a"],"kept":[]}`},
	} {
		body, err := json.Marshal(row.got)
		if err != nil || string(body) != row.want {
			t.Errorf("%s: %s (%v), want %s", row.name, body, err, row.want)
		}
	}
}
