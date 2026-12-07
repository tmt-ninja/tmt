package api

import (
	jsonv2 "encoding/json/v2"
	"testing"
)

// Results a script reads from `tmt api`, in native's written member order:
// api/forms.rs :177 and api/skills.rs remove :128-132. Encoded as the package
// answers, with encoding/json/v2, where a nil list is [] as native prints it.
func TestOpsResultsFollowNativeMemberOrder(t *testing.T) {
	for _, row := range []struct {
		name string
		got  any
		want string
	}{
		{"forms.answer", formAnswered{"form_1", true}, `{"formId":"form_1","delivered":true}`},
		{"skills.remove", skillsRemoved{"ops", []string{"a"}, []string{}}, `{"owner":"ops","removed":["a"],"kept":[]}`},
		{"skills.remove, nil lists", skillsRemoved{Owner: "ops"}, `{"owner":"ops","removed":[],"kept":[]}`},
	} {
		body, err := jsonv2.Marshal(row.got)
		if err != nil || string(body) != row.want {
			t.Errorf("%s: %s (%v), want %s", row.name, body, err, row.want)
		}
	}
}
