package ops

import (
	"testing"
	"time"
)

// Ports of idle_alert/tests.rs assessment and annotation cases.
const idleNow = 1_800_000_000_000

var idleSetting = IdleAlert{Enabled: true, After: 30 * time.Minute}

func idleSince(since int64) any {
	return Obj("state", "idle", "sinceMs", Num(since), "lastActivityMs", Num(since))
}

func idleMember(id string, lead bool, fields map[string]string, activity any) *Member {
	member := testMember(id, fields)
	member.LeadMarker = &lead
	member.Seen = Obj("id", id, "session", Obj("activity", activity))
	return member
}

func assessAt(member *Member, setting IdleAlert, now uint64) (idleOver, bool) {
	return assessIdle(member, setting, now, map[string]bool{}, waitingFromInbox(false, nil))
}

func TestIdleAssessmentMatchesNative(t *testing.T) {
	since := int64(idleNow - 30*60_000)
	worker := idleMember("w1", false, map[string]string{}, idleSince(since))
	if _, ok := assessAt(worker, idleSetting, idleNow-1); ok {
		t.Fatal("before threshold")
	}
	if over, ok := assessAt(worker, idleSetting, idleNow); !ok || over != (idleOver{sinceMS: uint64(since)}) {
		t.Fatal(over)
	}
	old := int64(idleNow - 3_600_000)
	for _, activity := range []string{`{"state":"working","sinceMs":1799996400000}`, `{"state":"waiting","sinceMs":1799996400000}`, `{"state":"ended","sinceMs":1799996400000,"lastActivityMs":1799996400000}`, `{"state":"unknown"}`, `{"state":"idle"}`, `{"state":"idle","sinceMs":"soon"}`, `{"state":"idle","sinceMs":9007199254740993}`, `{"state":"IDLE","sinceMs":1799996400000}`, `null`} {
		value, _ := Decode([]byte(activity))
		if _, ok := assessAt(idleMember("w1", false, map[string]string{}, value), idleSetting, idleNow); ok {
			t.Errorf("%s over", activity)
		}
	}
	if _, ok := assessAt(idleMember("w1", false, map[string]string{}, idleSince(idleNow+60_000)), idleSetting, idleNow); ok {
		t.Fatal("future")
	}
	excepted := func(fields map[string]string) idleException {
		over, ok := assessAt(idleMember("w1", false, fields, idleSince(old)), idleSetting, idleNow)
		if !ok || over.sinceMS != uint64(old) {
			t.Fatalf("%v not over", fields)
		}
		return over.excepted
	}
	for fields, want := range map[*map[string]string]idleException{
		{"pending": "approve the plan"}: "pending", {"state": "hold"}: "hold", {"state": "HOLD"}: "hold",
		{"state": "hold", "pending": "x"}: "pending", {"pending": ""}: "", {"pending": "  "}: "", {"state": "holding"}: "", {"task": "hold"}: "",
	} {
		if got := excepted(*fields); got != want {
			t.Errorf("%v = %q", *fields, got)
		}
	}
}

func TestIdleAnnotationPublishesSettingAndMarks(t *testing.T) {
	since := int64(idleNow - 3_600_000)
	members := []*Member{
		idleMember("l1", true, map[string]string{}, idleSince(since)),
		idleMember("w1", false, map[string]string{}, idleSince(since)),
		idleMember("w2", false, map[string]string{"pending": "ok?"}, idleSince(since-1)),
		idleMember("w3", false, map[string]string{}, idleSince(idleNow-60_000)),
		idleMember("w4", false, map[string]string{}, Obj("state", "working", "sinceMs", Num(since))),
	}
	overs := idleOvers(members, idleSetting, idleNow, map[string]bool{}, waitingFromInbox(false, nil))
	document := mustDecode(t, `{"squad":{"name":"product","lead":{"id":"l1","name":"lead"}},"sections":[{"title":null,"rows":[{"id":"w1"},{"id":"w2"},{"id":"w3"},{"id":"w4"}]}]}`)
	annotateIdle(document, idleSetting, overs)
	want := `{"squad":{"name":"product","lead":{"id":"l1","name":"lead","idleAlert":{"state":"over","sinceMs":1799996400000}},"idleAlert":{"enabled":true,"afterMs":1800000}},"sections":[{"title":null,"rows":[{"id":"w1","idleAlert":{"state":"over","sinceMs":1799996400000}},{"id":"w2","idleAlert":{"state":"excepted","reason":"pending","sinceMs":1799996399999}},{"id":"w3"},{"id":"w4"}]}]}`
	if got := Encode(document); got != want {
		t.Fatal(got)
	}
	for seconds, want := range map[int]string{300: "5m", 1800: "30m", 5400: "90m", 7200: "2h", 86400: "24h", 301: "301s"} {
		if got := idleThreshold(time.Duration(seconds) * time.Second); got != want {
			t.Errorf("%d = %s", seconds, got)
		}
	}
}
