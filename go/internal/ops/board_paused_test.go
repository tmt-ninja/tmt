package ops

import "testing"

func TestAMemberThatCanGoOnIsNeverUnknown(t *testing.T) {
	row := func(presence, state string, resume any) *Object {
		return Obj("presence", presence, "resume", resume, "session", Obj("activity", Obj("state", state)))
	}
	for _, tc := range []struct {
		name string
		row  *Object
		want string
	}{
		{"suspended", row("active", "paused", nil), "paused"},
		{"terminal gone", row("offline", "unknown", Obj("session", "s")), "ended"},
		{"never ran", row("offline", "unknown", nil), "unknown"},
		{"nothing known", row("active", "unknown", Obj("session", "s")), "unknown"},
	} {
		if got := (MemberActivity{Activity: ObservedActivityOf(tc.row)}).label(false, 0).state; got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
