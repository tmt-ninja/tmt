package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// exampleFile is the file that a help page shows.
func exampleFile(t *testing.T, page string) string {
	t.Helper()
	return helpSection(t, page, "Example file")
}

func helpSection(t *testing.T, page, title string) string {
	t.Helper()
	text := helpStyleCodes.Replace(helpPages()[page])
	_, text, found := strings.Cut(text, "\n"+title+":\n")
	text, _, ended := strings.Cut(text, "\n\n")
	if !found || !ended {
		t.Fatalf("the help of %s has no section %s", page, title)
	}
	return text
}

// The files that the help shows are saved as they are, but for the agent's ID.
func TestHelpExampleFilesWork(t *testing.T) {
	w := newOrchPlanWorld(t)
	w.write(exampleFile(t, "orch plan add"))
	if saved := w.json(0, "orch", "plan", "add", "--file", w.file, "--yes"); saved["changed"] != true {
		t.Fatalf("plan = %v", saved)
	}
	id := w.json(0, "identity", "create", "Worker")["identity"].(map[string]any)["id"].(string)
	for _, title := range []string{"Example file", "Example check file"} {
		w.write(fillExample(t, helpSection(t, "orch job add", title), "<ID of the agent, from "+flavor.Binary+" identity ls --json>", id))
		if saved := w.json(0, "orch", "job", "add", "--file", w.file, "--identity", "Worker", "--yes"); saved["changed"] != true {
			t.Fatalf("%s = %v", title, saved)
		}
	}
}

// The help names every field that a job file can have, and no other one.
func TestHelpNamesEveryFieldOfAJobFile(t *testing.T) {
	text := helpSection(t, "orch job add", "Fields")
	documented := map[string]bool{}
	for line := range strings.Lines(text) {
		names, _, _ := strings.Cut(strings.TrimSpace(line), "  ")
		for name := range strings.FieldsFuncSeq(names, func(r rune) bool { return r == ',' || r == ' ' }) {
			documented[name[strings.LastIndex(name, ".")+1:]] = true
		}
	}
	fields := map[string]bool{}
	var collect func(reflect.Type)
	collect = func(value reflect.Type) {
		for value.Kind() == reflect.Pointer {
			value = value.Elem()
		}
		if value.Kind() != reflect.Struct {
			return
		}
		for field := range value.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name != "" && name != "-" {
				fields[name] = true
			}
			collect(field.Type)
		}
	}
	collect(reflect.TypeFor[orchestration.JobCandidate]())
	// A file gives the budget in dollars, and may name a script in place of its text.
	delete(fields, "maxBudgetMicroUsd")
	fields["maxBudgetUsd"], fields["file"] = true, true
	for name := range fields {
		if !documented[name] && !regexp.MustCompile(`\b`+name+`\b`).MatchString(text) {
			t.Errorf("the help does not name %s", name)
		}
	}
	for name := range documented {
		if name != "or" && name != "every" && name != "cron" && !fields[name] {
			t.Errorf("the help names %s, which no job file has", name)
		}
	}
}

// One table for what a refused or empty orch command tells a person.
func TestOrchSaysWhyAndWhatToDoNext(t *testing.T) {
	w := newOrchPlanWorld(t)
	w.json(0, "identity", "create", "Worker")
	missing := filepath.Join(t.TempDir(), "missing.json")
	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		status int
		want   string
		args   []string
	}{
		{1, `"yesterday" is not a time`, []string{"orch", "--at", "yesterday"}},
		{1, "req_…", []string{"orch", "why", "wk"}},
		{1, "two different agents", []string{"orch", "route", "allow", "Worker", "Worker", "--until", "1h"}},
		{1, `"5" needs a unit, for example 5m or 1h`, []string{"orch", "route", "allow", "Worker", "Worker", "--until", "5"}},
		{1, `"5" needs a unit, for example 5m or 1h`, []string{"orch", "focus", "Worker", "5"}},
		{1, `"soon" is not a time`, []string{"orch", "focus", "Worker", "soon"}},
		{1, `"5" needs a unit`, []string{"talk", "Worker", "hello", "--priority", "low", "--max-wait", "5"}},
		{3, "No plan is named nope", []string{"orch", "plan", "show", "nope"}},
		{3, "There is no job j9", []string{"orch", "job", "show", "j9"}},
		{1, "there is no such file", []string{"orch", "job", "add", "--file", missing}},
		{1, "there is no such file", []string{"orch", "plan", "add", "--file", missing}},
		{1, "message is missing", []string{"orch", "job", "add", "--file", empty}},
		{0, "No jobs yet", []string{"orch", "job", "ls"}},
	} {
		var stdout, stderr bytes.Buffer
		status := w.cli.run(t.Context(), test.args, &stdout, &stderr)
		if text := stdout.String() + stderr.String(); status != test.status || !strings.Contains(text, test.want) {
			t.Errorf("%q = %d %q, want %d with %q", test.args, status, text, test.status, test.want)
		}
	}
}

// A change and a preview start with their one fact, not with a table of our own words.
func TestOrchChangesSayTheirOneFact(t *testing.T) {
	w := newOrchPlanWorld(t)
	for _, name := range []string{"Alice", "Bob"} {
		w.json(0, "identity", "create", name)
	}
	id := w.json(0, "identity", "ls")["identities"].([]any)[0].(map[string]any)["id"].(string)
	plan := filepath.Join(t.TempDir(), "plan.json")
	job := filepath.Join(t.TempDir(), "job.json")
	for path, text := range map[string]string{
		plan: `{"id":"22222222-2222-4222-8222-222222222222","name":"Shift","revision":1,"priority":2,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{"state":"focus"}}`,
		job:  `{"ownerIdentityId":"` + id + `","message":"Look.","schedule":{"kind":"at","zone":"UTC","at":"09:00"}}`,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.json(0, "orch", "job", "add", "--file", job, "--identity", "Alice", "--yes")
	for _, test := range []struct {
		want string
		args []string
	}{
		{"No message between Alice and Bob waits. Their talk limit starts again.\nNot saved. To do it, run the same command again with --yes.\n",
			[]string{"orch", "talks", "resume", "Alice", "Bob"}},
		{"No message between Alice and Bob waits. Their talk limit starts again.\n✓ Saved\n",
			[]string{"orch", "talks", "resume", "Alice", "Bob", "--yes"}},
		{"Only a preview, nothing is saved. It changes now: ", []string{"orch", "preview", "--file", plan}},
		{"Change j1 of Alice.\n✓ Nothing to save: it is already like this\n",
			[]string{"orch", "job", "edit", "j1", "--file", job, "--identity", "Alice", "--yes"}},
		{"Clock\n  state  stopped\n", []string{"tick", "status"}},
	} {
		var stdout, stderr bytes.Buffer
		status := w.cli.run(t.Context(), test.args, &stdout, &stderr)
		if text := stdout.String() + stderr.String(); status != 0 || !strings.HasPrefix(text, test.want) {
			t.Errorf("%q = %d\n got %q\nwant %q", test.args, status, text, test.want)
		}
	}
}

func TestJobSendNamesTheJobAndItsMessage(t *testing.T) {
	preview := orchestration.JobRunPreview{DisplayID: "j1", Message: "Look.", OperationID: "f920fb75-63a9-42eb-b9e0-680a678fb1f3"}
	var out bytes.Buffer
	if err := printOrchJobSendPreview(&out, preview); err != nil {
		t.Fatal(err)
	}
	if err := (orchJobSendReport{preview: preview, run: &orchestration.JobRunView{}}).Human(&out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "Send j1 once now.\n  message  Look.\n✓ Accepted j1\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Focus is saved on an installation where Digest never ran, and says what is
// still missing.
func TestFocusWorksBeforeTheFirstDigest(t *testing.T) {
	w := newOrchPlanWorld(t)
	t.Setenv("PATH", t.TempDir())
	id := w.json(0, "identity", "create", "Worker")["identity"].(map[string]any)["id"].(string)
	var stdout, stderr bytes.Buffer
	if status := w.cli.run(t.Context(), []string{"orch", "focus", "Worker", "2h", "--yes"}, &stdout, &stderr); status != 0 ||
		!strings.Contains(stdout.String(), "Worker gets only urgent messages until ") ||
		!strings.Contains(stdout.String(), flavor.Binary+" extension install digest") || strings.Contains(stdout.String(), "saved false") {
		t.Fatalf("focus = %d %q %q", status, &stdout, &stderr)
	}
	var stored int
	if err := w.db.QueryRowContext(t.Context(), "SELECT count(*) FROM orchestration_focus WHERE identity_id=?", id).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("stored focus = %d, %v", stored, err)
	}
	if again := w.json(0, "orch", "focus", "Worker", "off", "--yes"); again["changed"] != true {
		t.Fatalf("off = %v", again)
	}
}

func TestDurationProblemNamesTheUnit(t *testing.T) {
	if got := orchDuration("40d", core.OrchMaxFocusMs); got != 0 {
		t.Fatal(got)
	}
	if text := durationProblem("1.5", "x"); !strings.Contains(text, "needs a unit") {
		t.Fatal(text)
	}
	if text := durationProblem("", "Use 5m."); !strings.Contains(text, "Use 5m.") {
		t.Fatal(text)
	}
	if !json.Valid([]byte(exampleFile(t, "orch plan add"))) {
		t.Fatal("the plan example is not JSON")
	}
}

// The member itself, a lead of its squad, any agent with a lead's rights and
// the user may set a focus time.
func TestFocusRightsAreTheMemberLeadsAndTheUser(t *testing.T) {
	w := newOrchPlanWorld(t)
	ids := map[string]core.IdentityID{}
	for _, name := range []string{"Worker", "Boss", "PM", "Other"} {
		ids[name] = core.IdentityID(w.json(0, "identity", "create", name)["identity"].(map[string]any)["id"].(string))
	}
	w.json(0, "room", "create", "squad-one")
	for _, name := range []string{"Worker", "Boss"} {
		w.json(0, "room", "join", "squad-one", "--identity", name)
	}
	w.json(0, "identity", "meta", "set", "squad.one.lead.marker", "true", "--identity", "Boss")
	w.json(0, "orch", "leads", "set", "PM", "--yes")
	root, err := home.Resolve(os.LookupEnv, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	withOrchStore(t.Context(), root, func(store orchStore, now uint64) output.Report {
		if failure := admitFocus(t.Context(), store, nil, ids["Worker"], "Worker", now); failure != nil {
			t.Errorf("the user: %+v", failure)
		}
		for name, allowed := range map[string]bool{"Worker": true, "Boss": true, "PM": true, "Other": false} {
			failure := admitFocus(t.Context(), store, new(ids[name]), ids["Worker"], "Worker", now)
			if (failure == nil) != allowed {
				t.Errorf("%s: %+v", name, failure)
			}
			if failure != nil && !strings.Contains(failure.Message, "only Worker itself, its lead Boss, another agent with a lead's rights or the user") {
				t.Errorf("message = %q", failure.Message)
			}
		}
		return whyReport{}
	})
}
