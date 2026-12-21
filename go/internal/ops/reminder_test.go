package ops

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Ports of staleness/tests.rs reminder and preflight tests, and reminder.rs.

func TestReminderContextChecksInputBeforeReadingTheCache(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	valid := `{"version":1,"identityId":"` + staleLead + `"}`
	for _, tc := range []struct {
		name, input string
		status      int
		want        string
	}{
		{"cold", valid, 0, `{"summary":null}`},
		{"extra field", strings.TrimSuffix(valid, "}") + `,"room":"other"}`, 2, ""},
		{"wrong version", strings.Replace(valid, ":1,", ":2,", 1), 2, ""},
		{"invalid identity", strings.Replace(valid, staleLead, "lead", 1), 2, ""},
		{"oversize", valid + strings.Repeat(" ", 64<<10), 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			status := ReminderContext(strings.NewReader(tc.input), &out, io.Discard, time.Now().Add(time.Second), nil)
			if status != tc.status || out.String() != tc.want {
				t.Fatalf("status %d output %q", status, out.String())
			}
		})
	}
}

func TestReminderContextWithoutAGroupOrAfterDeadlineWritesNothing(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	in := strings.NewReader(`{"version":1,"identityId":"` + staleLead + `"}`)
	var out strings.Builder
	if status := ReminderContext(in, &out, io.Discard, time.Time{}, nil); status != 0 || out.Len() != 0 || int64(in.Len()) != in.Size() {
		t.Fatalf("inherited group: status %d, unread %d, output %q", status, in.Len(), out.String())
	}
	if status := ReminderContext(in, &out, io.Discard, time.Now().Add(-time.Second), nil); status != 1 || out.Len() != 0 {
		t.Fatalf("expired context: status %d, output %q", status, out.String())
	}
}

func (f *staleFixture) claim(members []*Member, notes any, now uint64) *StaleReminder {
	observer := f.observer()
	defer observer.Close()
	_, reminder := observer.RecordForReminder(members, nil, &ProviderCache{document: Obj()}, notes, nil, now, staleLead)
	if reminder != nil && !observer.CommitClaim() {
		return nil
	}
	return reminder
}

func (f *staleFixture) writeConfig(t *testing.T, text string) {
	if err := os.WriteFile(f.config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReminderRequiresEligibleAgeAndCommitsEachGenerationBeforeReturning(t *testing.T) {
	f := newStaleFixture(t)
	rows := staleMembers()
	if f.claim(rows, nil, 1000) != nil || f.claim(rows, nil, 61_000) != nil {
		t.Fatal("age alone qualified a row")
	}
	rows[1].Fields["pr_link"] = "https://example.com/1"
	if got := f.claim(rows, nil, 62_000); !reflect.DeepEqual(got, &StaleReminder{Members: []string{staleMember}}) {
		t.Fatal(got)
	}
	observer := f.observer()
	claimed := Path(observer.document, "members", staleMember, "claimed")
	observer.Close()
	if claimed != true {
		t.Fatal("not committed")
	}
	if f.claim(rows, nil, 63_000) != nil {
		t.Fatal("claimed twice")
	}
	rows[1].Fields["pr_link"] = "https://example.com/2"
	f.record(rows, nil, nil, 64_000)
	if f.claim(rows, nil, 65_000) != nil {
		t.Fatal("an ordinary observation dropped the claim")
	}
	rows[1].Fields["task"] = "new task"
	if f.claim(rows, nil, 66_000) != nil {
		t.Fatal("a new generation was already stale")
	}
	rows[1].Fields["pr_link"] = "https://example.com/3"
	if got := f.claim(rows, nil, 126_000); !reflect.DeepEqual(got, &StaleReminder{Members: []string{staleMember}}) {
		t.Fatal(got)
	}
}

func TestNoteClaimsAreIndependentAndRequireReadableCurrentLeadContent(t *testing.T) {
	f := newStaleFixture(t)
	rows := staleMembers()
	notesOnly := &StaleReminder{Notes: true}
	if f.claim(rows, staleNotes("one"), 1000) != nil || f.claim(rows, nil, 61_000) != nil {
		t.Fatal("claimed early")
	}
	if got := f.claim(rows, staleNotes("one"), 62_000); !reflect.DeepEqual(got, notesOnly) {
		t.Fatal(got)
	}
	f.record(rows, staleNotes("one"), nil, 63_000)
	if f.claim(rows, staleNotes("one"), 64_000) != nil || f.claim(rows, staleNotes("two"), 65_000) != nil {
		t.Fatal("claimed again")
	}
	if got := f.claim(rows, staleNotes("two"), 125_000); !reflect.DeepEqual(got, notesOnly) {
		t.Fatal(got)
	}
}

func TestNonleadDisabledAndContendedClaimsDoNotPublishOrConsumeAGeneration(t *testing.T) {
	f := newStaleFixture(t)
	rows := staleMembers()
	content := staleNotes("one")
	f.record(rows, content, nil, 1000)
	observer := f.observer()
	path := observer.path
	before, _ := os.ReadFile(path)
	if _, got := observer.RecordForReminder(rows, nil, &ProviderCache{document: Obj()}, content, nil, 61_000, staleMember); got != nil {
		t.Fatal(got)
	}
	unchanged := func() {
		t.Helper()
		if after, _ := os.ReadFile(path); string(after) != string(before) {
			t.Fatal("published")
		}
	}
	unchanged()
	f.settings.Enabled = false
	if f.claim(rows, content, 61_000) != nil {
		t.Fatal("disabled claimed")
	}
	unchanged()
	f.settings.Enabled = true
	owner := f.observer()
	if f.claim(rows, content, 61_000) != nil {
		t.Fatal("contender claimed")
	}
	unchanged()
	if _, got := owner.RecordForReminder(rows, nil, &ProviderCache{document: Obj()}, content, nil, 61_000, staleLead); !reflect.DeepEqual(got, &StaleReminder{Notes: true}) {
		t.Fatal(got)
	}
	unchanged() // The claim waits for its line to be published.
	if !owner.CommitClaim() || Path(readStalenessCache(path), "notes", "claimed") != true {
		t.Fatal("the committed claim did not reach the cache")
	}
}

func TestPreflightIsReadOnlyForColdOffFreshClaimedAndForeignObservations(t *testing.T) {
	f := newStaleFixture(t)
	f.writeConfig(t, "[squad.p.reminders]\nenabled = true\nstale_after = \"1m\"\n")
	directory := filepath.Join(f.root, "cache")
	due := func(lead string, now uint64) []reminderCandidate {
		return reminderCandidates(directory, lead, now, time.Now().Add(time.Second), reminderTrace{})
	}
	if len(due(staleLead, 61_000)) != 0 {
		t.Fatal("cold")
	}
	if _, err := os.Stat(directory); err == nil {
		t.Fatal("cold preflight created the cache")
	}
	rows, content := staleMembers(), staleNotes("one")
	f.record(rows, content, nil, 1000)
	owner := f.observer()
	before, _ := os.ReadFile(owner.path)
	if len(due(staleLead, 60_999)) != 0 || len(due(staleMember, 61_000)) != 0 {
		t.Fatal("fresh or foreign")
	}
	candidates := due(staleLead, 61_000)
	if len(candidates) != 1 || candidates[0].config != f.config || candidates[0].squad.RoomID != f.squad.RoomID {
		t.Fatal(candidates)
	}
	if after, _ := os.ReadFile(owner.path); string(after) != string(before) {
		t.Fatal("preflight wrote")
	}
	f.writeConfig(t, "[squad.p.reminders]\nenabled = false\n")
	if len(due(staleLead, 61_000)) != 0 {
		t.Fatal("current config did not override the cache")
	}
	f.writeConfig(t, "[squad.p.reminders]\nenabled = true\nstale_after = \"1m\"\n")
	owner.Close()
	if f.claim(rows, content, 61_000) == nil {
		t.Fatal("no claim")
	}
	if len(due(staleLead, 62_000)) != 0 {
		t.Fatal("claimed content left the cheap path")
	}
}

func TestPreflightRequiresActivityForRowsAndRejectsInvalidScopeTimeAndBudget(t *testing.T) {
	f := newStaleFixture(t)
	f.writeConfig(t, "[squad.p.reminders]\nenabled = true\nstale_after = \"1m\"\n")
	directory := filepath.Join(f.root, "cache")
	due := func(now uint64) []reminderCandidate {
		return reminderCandidates(directory, staleLead, now, time.Now().Add(time.Second), reminderTrace{})
	}
	rows := staleMembers()
	f.record(rows, nil, nil, 1000)
	if len(due(61_000)) != 0 {
		t.Fatal("a stale row alone is ineligible")
	}
	rows[1].Fields["pr_link"] = "https://example.com/1"
	f.record(rows, nil, nil, 61_000)
	if len(due(62_000)) != 1 || len(due(60_000)) != 0 {
		t.Fatal("activity or rollback")
	}
	if len(reminderCandidates(directory, staleLead, 62_000, time.Now(), reminderTrace{})) != 0 {
		t.Fatal("past the budget")
	}
	owner := f.observer()
	document := owner.document.Clone()
	path := owner.path
	owner.Close()
	Path(document, "source").(*Object).Set("roomId", "44444444-4444-4444-8444-444444444444")
	os.WriteFile(path, []byte(Encode(document)), 0o600)
	if len(due(62_000)) != 0 {
		t.Fatal("cache filename must match its scope")
	}
	os.WriteFile(path, []byte("broken"), 0o600)
	if len(due(62_000)) != 0 {
		t.Fatal("broken cache")
	}
}

func TestReminderLineRepresentsEveryClaimAndSanitizesNames(t *testing.T) {
	claim := &StaleReminder{Members: []string{strings.Repeat("悪\n\x1b[0m‮", 80), strings.Repeat("β", 80), "third"}, Notes: true}
	line := reminderLine(strings.Repeat("s", 24), claim, nil)
	if len([]rune(line)) > 240 || strings.IndexFunc(line, unicode.IsControl) >= 0 || strings.ContainsRune(line, '‮') ||
		!strings.Contains(line, "stale lead notes") || !strings.Contains(line, "3 stale member rows") || !strings.Contains(line, "+1 others") {
		t.Fatal(line)
	}
	if got := reminderLine("s", &StaleReminder{Members: []string{"\n‮"}}, nil); !strings.Contains(got, "unnamed member") {
		t.Fatal(got)
	}
}

func TestReminderRejectsRecreatedRoomBeforeReadingNotesOrPublishing(t *testing.T) {
	f := newStaleFixture(t)
	t.Setenv("XDG_CACHE_HOME", f.root)
	log := filepath.Join(f.root, "calls")
	t.Setenv("SESSION_LOG", log)
	owner := fakeTMT(t, `[ "$*" = "api --session" ] || exit 1
while IFS= read -r request; do
  printf '%s\n' "$request" >> "$SESSION_LOG"
  echo '{"room":{"id":"44444444-4444-4444-8444-444444444444","name":"squad-p"},"members":[]}'
done`).BoardReader()
	observed, members, claim, failure := observeReminder(owner, f.config, &f.squad, f.settings, nil, staleLead)
	observed.Close()
	if err := owner.CloseReader(); err != nil {
		t.Fatal(err)
	}
	if failure != nil || members != nil || claim != nil {
		t.Fatalf("replacement room: %+v %+v %v", members, claim, failure)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	request, err := Decode(raw)
	if err != nil || Path(request, "operation") != "rooms.roster" || Path(request, "input", "room") != "squad-p" {
		t.Fatalf("expected only the exact-name roster read: %q %v", raw, err)
	}
	observer := BeginStaleness(f.config, &f.squad, f.settings)
	defer observer.Close()
	if !observer.Active() {
		t.Fatal("reminder retained the cache lock")
	}
	if _, err := os.Stat(observer.path); !os.IsNotExist(err) {
		t.Fatalf("replacement room published cache: %v", err)
	}
}

// reminderCore serves the hook's four reads for one lead whose notes went
// stale two minutes ago. On end of input its session waits until the gate
// file exists, so the test decides when Core finishes shutting down.
func reminderCore(t *testing.T, f *staleFixture, gate string) (*Core, string) {
	t.Helper()
	pidFile := filepath.Join(f.root, "core.pid")
	t.Setenv("GLOBAL_CONFIG", filepath.Join(f.root, "config.toml"))
	t.Setenv("CORE_GATE", gate)
	t.Setenv("CORE_PID", pidFile)
	core := fakeTMT(t, `[ "$*" = "api --session" ] || exit 1
echo $$ > "$CORE_PID"
while IFS= read -r request; do
  case "$request" in
  *'"board.config"'*) printf '{"paths":{"global":"%s"}}\n' "$GLOBAL_CONFIG" ;;
  *'"rooms.roster"'*) echo '{"room":{"id":"`+f.squad.RoomID+`","name":"squad-p"},"members":[{"id":"`+staleLead+`","name":"Lead","lifetime":"saved","metadata":{"squad.p.role":"lead"}}]}' ;;
  *'"notes.read"'*) echo '{"identityId":"`+staleLead+`","content":"plan"}' ;;
  *'"requests.list"'*) echo '{"items":[]}' ;;
  *) exit 1 ;;
  esac
done
while [ -n "$CORE_GATE" ] && [ ! -e "$CORE_GATE" ]; do sleep 0.01; done`)
	t.Setenv("TMT_EXECUTABLE", core.executable)
	f.writeConfig(t, "[squad.p.reminders]\nenabled = true\nstale_after = \"1m\"\n")
	BeginStaleness(f.config, &f.squad, f.settings).Record([]*Member{testMember(staleLead, map[string]string{"role": "lead"})},
		nil, &ProviderCache{document: Obj()}, staleNotes("plan"), nil, nowMS()-125_000)
	return core, pidFile
}

func notesClaimed(t *testing.T, f *staleFixture) bool {
	t.Helper()
	observer := BeginStaleness(f.config, &f.squad, f.settings)
	defer observer.Close()
	return Path(readStalenessCache(observer.path), "notes", "claimed") == true
}

// #8241: Core's API session closed after the claim was committed. When that
// shutdown outlasted the hook budget, the expired hook published nothing, and
// the committed claim kept every later prompt from naming the reminder.
func TestReminderContextNeverCommitsAClaimItDoesNotPublish(t *testing.T) {
	// The expired close leaves the fake Core to its caller's group; only a
	// group leader would signal that whole group (stopInheritedChild).
	if sys.OwnsProcessGroup() {
		t.Fatal("this test must run outside a process group it leads")
	}
	f := newStaleFixture(t)
	t.Setenv("XDG_CACHE_HOME", f.root)
	gate := filepath.Join(f.root, "gate")
	_, pidFile := reminderCore(t, f, gate)
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		// The gate lets the fake Core's shutdown finish; the expired
		// close released that child to this process, which reaps it.
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
		raw, err := os.ReadFile(pidFile)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		child, _ := os.FindProcess(pid)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err != nil || pid <= 0 {
			t.Errorf("fake Core pid: %q %v", raw, err)
		} else if _, _, err := sys.WaitChildResult(ctx, child); err != nil {
			t.Errorf("fake Core %d was not reaped: %v", pid, err)
		}
	}
	t.Cleanup(release)
	input := `{"version":1,"identityId":"` + staleLead + `"}`
	var out, trace strings.Builder
	t.Setenv("TMT_OPS_REMINDER_DEBUG", "1")
	// Every read answers at once; only the session's shutdown crosses the deadline.
	status := ReminderContext(strings.NewReader(input), &out, &trace, time.Now().Add(time.Second), func() bool { return true })
	release()
	if !strings.Contains(trace.String(), "gate=observation-start") {
		t.Fatalf("the observation never started: %s", trace.String())
	}
	if status != 1 || out.Len() != 0 {
		t.Fatalf("expired hook: status %d output %q", status, out.String())
	}
	if notesClaimed(t, f) {
		t.Fatalf("an unpublished reminder was committed as claimed: %s", trace.String())
	}

	// The next prompt names it once; the one after finds it claimed.
	t.Setenv("CORE_GATE", "")
	want := `{"summary":"Squad p: stale lead notes. Review notes/task/state."}`
	for i, expected := range []string{want, `{"summary":null}`} {
		out.Reset()
		if status := ReminderContext(strings.NewReader(input), &out, io.Discard, time.Now().Add(5*time.Second), func() bool { return true }); status != 0 || out.String() != expected {
			t.Fatalf("prompt %d: status %d output %q", i+1, status, out.String())
		}
		if !notesClaimed(t, f) {
			t.Fatalf("prompt %d: the published reminder was not claimed", i+1)
		}
	}
}

// The group watchdog may fire between the answer and the claim: a hook that
// cannot keep running must not commit what Core will discard.
func TestReminderContextCommitsOnlyAfterStoppingTheWatchdog(t *testing.T) {
	f := newStaleFixture(t)
	t.Setenv("XDG_CACHE_HOME", f.root)
	reminderCore(t, f, "")
	input := `{"version":1,"identityId":"` + staleLead + `"}`
	var out strings.Builder
	if status := ReminderContext(strings.NewReader(input), &out, io.Discard, time.Now().Add(5*time.Second), func() bool { return false }); status != 1 {
		t.Fatalf("fired watchdog: status %d output %q", status, out.String())
	}
	if notesClaimed(t, f) {
		t.Fatal("a claim was committed after the watchdog fired")
	}
}
