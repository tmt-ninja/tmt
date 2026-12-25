package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

// One table for what a refusal tells a person: the reason, and what to do next.
func TestRefusalsSayWhyAndWhatToDoNext(t *testing.T) {
	squad := &Squad{Name: "one", RoomID: "room"}
	schedule := func(every string) *SquadError {
		_, err := ParseCronSchedule(jobcalendar.Every(every, nil), "UTC", 0)
		return err
	}
	field := func(pair string) *SquadError {
		_, err := parseFieldChange(squad, pair)
		return err
	}
	digest := func(text string) *SquadError {
		_, err := digestDuration(text)
		return err
	}
	one := "one"
	for _, test := range []struct {
		name string
		err  *SquadError
		want []string
	}{
		{"an agent that does not exist", agentMissing("nobody"), []string{"No agent is named nobody", "tmt ls"}},
		{"several squads", severalSquads("wk", []Squad{{Name: "a"}, {Name: "b"}}), []string{"a, b", "--squad a"}},
		{"a schedule without a unit", schedule("5"), []string{`"5" needs a unit`, "5m or 1h"}},
		{"a digest without a unit", digest("5"), []string{"with a unit", "30m"}},
		{"a digest that is too long", digest("30h"), []string{"up to 24h"}},
		{"a field name", field("Bad=1"), []string{"small letters"}},
		{"a squad name", squadNameInvalid("One"), []string{"'One'", "Use: one"}},
		{"a squad name in other letters", squadNameInvalid("團隊"), []string{"'團隊'", "start with a letter"}},
		{"a setting that does not exist", settingRefusal("nope", nil), []string{"no setting `nope`", "tmt ops squad config show"}},
		{"a squad's setting without a squad", settingRefusal("layout", nil), []string{"--squad <name>"}},
		{"a global setting with a squad", settingRefusal("tabs.hide", &one), []string{"Leave out --squad"}},
	} {
		if test.err == nil {
			t.Errorf("%s was not refused", test.name)
			continue
		}
		what, hint := test.err.human()
		for _, want := range test.want {
			if !strings.Contains(what+" "+hint, want) {
				t.Errorf("%s: %q does not say %q", test.name, what+" "+hint, want)
			}
		}
		for _, word := range []string{"recorded user", "roster", "caller", "bound", "Core"} {
			if strings.Contains(what+hint, word) {
				t.Errorf("%s: %q uses our own word %q", test.name, what+hint, word)
			}
		}
	}
	if text := priorityProblem(CronPriority{Priority: "normal"}); !strings.Contains(text, "only with --priority low") {
		t.Error(text)
	}
}

// A name may hold spaces and ";", so a command to copy quotes it.
func TestSuggestedCommandsQuoteNames(t *testing.T) {
	err := notInSquad("Not saved", &Squad{Name: "one"}, "a b; c")
	if want := "tmt ops squad add 'a b; c' --squad one"; !strings.Contains(err.Message, want) {
		t.Fatalf("%q does not suggest %q", err.Message, want)
	}
}

// A wrong name fails within about a second; an agent that is still starting is
// added once its name appears.
func TestAddLooksAgainForANameOnlyForAMoment(t *testing.T) {
	if startWait > time.Second {
		t.Fatalf("a wrong name costs %s", startWait)
	}
	root := t.TempDir()
	core := fakeTMT(t, `root=`+root+`
printf x >> "$root/looks"
if [ "$3" = late ] && [ "$(wc -c < "$root/looks")" -ge 2 ]; then
  printf '{"identity":{"id":"`+leadOne+`","name":"late","lifetime":"saved"}}\n'; exit 0
fi
printf '{"error":{"code":"NAME_NOT_FOUND","message":"none"}}\n'; exit 1
`)
	if member, _, err := startingIdentity(core, "late", time.Now().Add(time.Minute)); err != nil || member.id != leadOne {
		t.Fatalf("late = %+v, %v", member, err)
	}
	if _, _, err := startingIdentity(core, "wrong", time.Now()); err == nil || err.Code != "NAME_NOT_FOUND" {
		t.Fatalf("wrong = %v", err)
	}
}
