package jobcalendar

import (
	"encoding/json"
	"strings"
	"testing"
)

// The schedule document is written in native's member order
// (orchestration/jobs.rs JobScheduleDocument: the kind tag, zone, then the
// kind's own members), and the form written before, with the same members in
// alphabetical order, still parses to the same schedule.
func TestScheduleDocumentFollowsNativeMemberOrderAndOldFormParses(t *testing.T) {
	from, on := "09:00", "weekdays"
	for _, row := range []struct {
		name   string
		input  ScheduleInput
		prefix string
		order  []string
	}{
		{"every", Every("2h", &from), `{"kind":"every","zone":"UTC","seconds":7200,"anchorMs":`, []string{`"anchorMs":`, `"from":`}},
		{"every, no from", Every("2h", nil), `{"kind":"every","zone":"UTC","seconds":7200,"anchorMs":`, []string{`"anchorMs":`, `"from":null}`}},
		{"at", At("09:30", &on), `{"kind":"at","zone":"UTC","at":`, []string{`"at":`, `"on":`}},
		{"cron", Cron("0 9 * * 1"), `{"kind":"cron","zone":"UTC","expression":"0 9 * * 1"}`, nil},
	} {
		schedule, err := Parse(row.input, "UTC", 1_796_000_000_000)
		if err != nil {
			t.Fatalf("%s: %v", row.name, err)
		}
		body, err := json.Marshal(schedule)
		if err != nil {
			t.Fatalf("%s: %v", row.name, err)
		}
		text, at := string(body), 0
		if !strings.HasPrefix(text, row.prefix) {
			t.Errorf("%s: %s, want prefix %s", row.name, text, row.prefix)
		}
		for _, piece := range row.order {
			next := strings.Index(text[at:], piece)
			if next < 0 {
				t.Fatalf("%s: no %s after offset %d in %s", row.name, piece, at, text)
			}
			at += next + len(piece)
		}
		// The form stored before this order: the same members, sorted.
		old, err := json.Marshal(schedule.Document())
		if err != nil {
			t.Fatal(err)
		}
		for form, stored := range map[string][]byte{"old": old, "new": body} {
			var restored Schedule
			if err := json.Unmarshal(stored, &restored); err != nil {
				t.Fatalf("%s: the %s form %s does not parse: %v", row.name, form, stored, err)
			}
			again, err := json.Marshal(&restored)
			if err != nil || string(again) != text {
				t.Errorf("%s: the %s form %s restored as %s (%v), want %s", row.name, form, stored, again, err, text)
			}
		}
	}
}
