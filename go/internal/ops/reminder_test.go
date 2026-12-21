package ops

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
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
			status := ReminderContext(strings.NewReader(tc.input), &out, io.Discard, time.Now().Add(time.Second))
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
	if status := ReminderContext(in, &out, io.Discard, time.Time{}); status != 0 || out.Len() != 0 || int64(in.Len()) != in.Size() {
		t.Fatalf("inherited group: status %d, unread %d, output %q", status, in.Len(), out.String())
	}
	if status := ReminderContext(in, &out, io.Discard, time.Now().Add(-time.Second)); status != 1 || out.Len() != 0 {
		t.Fatalf("expired context: status %d, output %q", status, out.String())
	}
}

func (f *staleFixture) claim(members []*Member, notes any, now uint64) *StaleReminder {
	_, reminder := f.observer().RecordForReminder(members, nil, &ProviderCache{document: Obj()}, notes, nil, now, staleLead)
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
	members, claim, failure := observeReminder(owner, f.config, &f.squad, f.settings, nil, staleLead)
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

func seedStaleReminderFixture(t *testing.T, cacheHome string) (configPath, cachePath string, squad Squad) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	root := t.TempDir()
	configPath = filepath.Join(root, "ops.toml")
	if err := os.WriteFile(configPath, []byte("[squad.p.reminders]\nenabled = true\nstale_after = \"1m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	squad = Squad{Name: "p", RoomID: "33333333-3333-4333-8333-333333333333"}
	settings := Reminders{Enabled: true, StaleAfter: time.Minute}
	dir := filepath.Join(cacheHome, "tmt-ops", "staleness")
	observer := beginStalenessIn(configPath, &squad, settings, dir)
	if !observer.Active() {
		t.Fatal("failed to initialize staleness cache")
	}
	cachePath = observer.path
	since := nowMS() - 125_000
	observer.Record(staleMembers(), nil, &ProviderCache{document: Obj()}, staleNotes("one"), nil, since)
	return configPath, cachePath, squad
}

func reminderFakeScript(configPath string, squad Squad, holdAfterEOF string) string {
	return `[ "$*" = "api --session" ] || exit 1
while IFS= read -r request; do
  case "$request" in
    *'"board.config"'*) printf '{"paths":{"global":"%s"}}\n' '` + configPath + `' ;;
    *'"rooms.roster"'*) printf '{"room":{"id":"` + squad.RoomID + `","name":"squad-p"},"members":[{"id":"` + staleLead + `","name":"Lead","lifetime":"saved","metadata":{"squad.p.lead.marker":"true"}}]}\n' ;;
    *'"notes.read"'*) printf '{"identityId":"` + staleLead + `","content":"one"}\n' ;;
    *'"requests.list"'*) printf '{"items":[],"more":false}\n' ;;
    *) exit 2 ;;
  esac
done
` + holdAfterEOF
}

func readNotesClaimed(t *testing.T, cachePath string) bool {
	t.Helper()
	doc := readStalenessCache(cachePath)
	if doc == nil {
		t.Fatalf("missing staleness cache at %s", cachePath)
	}
	claimed, _ := Path(doc, "notes", "claimed").(bool)
	return claimed
}

type summaryReadyGateWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	onReady func()
	fired   bool
}

func (w *summaryReadyGateWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	shouldFire := !w.fired && strings.Contains(w.buf.String(), "gate=summary-ready")
	if shouldFire {
		w.fired = true
	}
	w.mu.Unlock()
	if shouldFire && w.onReady != nil {
		w.onReady()
	}
	return n, err
}

func (w *summaryReadyGateWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestReminderContextEmitsSummaryCommittedBeforeDeadline(t *testing.T) {
	t.Setenv("TMT_OPS_REMINDER_DEBUG", "1")
	configPath, cachePath, squad := seedStaleReminderFixture(t, t.TempDir())
	core := fakeTMT(t, reminderFakeScript(configPath, squad, ""))
	t.Setenv("TMT_EXECUTABLE", core.executable)

	deadline := time.Now().Add(500 * time.Millisecond)
	var claimedAtReady bool
	diag := &summaryReadyGateWriter{onReady: func() {
		claimedAtReady = readNotesClaimed(t, cachePath)
		// Advance past deadline strictly after summary-ready and claim commit.
		if wait := time.Until(deadline); wait > 0 {
			time.Sleep(wait)
		}
		for time.Now().Before(deadline) {
		}
	}}
	in := `{"version":1,"identityId":"` + staleLead + `"}`
	var out strings.Builder
	status := ReminderContext(strings.NewReader(in), &out, diag, deadline)
	if !claimedAtReady || !readNotesClaimed(t, cachePath) {
		t.Fatalf("expected claim committed before summary-ready: atReady=%t final=%t diag=%q",
			claimedAtReady, readNotesClaimed(t, cachePath), diag.String())
	}
	if status != 0 || !strings.Contains(out.String(), "Squad p: stale lead notes") {
		t.Fatalf("committed claim dropped: status=%d stdout=%q diag=%q", status, out.String(), diag.String())
	}
	// A second prompt sees the committed claim and emits no duplicate.
	var out2 strings.Builder
	var diag2 strings.Builder
	status2 := ReminderContext(strings.NewReader(in), &out2, &diag2, time.Now().Add(2*time.Second))
	if status2 != 0 || out2.String() != `{"summary":null}` || !strings.Contains(diag2.String(), "claim=previously-claimed") {
		t.Fatalf("second prompt: status=%d stdout=%q diag=%q", status2, out2.String(), diag2.String())
	}
}

func TestReminderClosePastDeadlineDoesNotBurnClaim(t *testing.T) {
	t.Setenv("TMT_OPS_REMINDER_DEBUG", "1")
	configPath, cachePath, squad := seedStaleReminderFixture(t, t.TempDir())
	// Release the fake Core right after the test finishes if it is still holding.
	release := filepath.Join(t.TempDir(), "release")
	hold := `while [ ! -e '` + release + `' ]; do /bin/sleep 0.01; done`
	core := fakeTMT(t, reminderFakeScript(configPath, squad, hold))
	t.Setenv("TMT_EXECUTABLE", core.executable)

	deadline := time.Now().Add(500 * time.Millisecond)
	go func() {
		if wait := time.Until(deadline.Add(40 * time.Millisecond)); wait > 0 {
			time.Sleep(wait)
		}
		_ = os.WriteFile(release, nil, 0o600)
	}()
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	in := `{"version":1,"identityId":"` + staleLead + `"}`
	var out, diag strings.Builder
	status := ReminderContext(strings.NewReader(in), &out, &diag, deadline)
	if out.String() != "" && !strings.Contains(out.String(), `"summary":null`) {
		t.Fatalf("unexpected stdout while Core close stalled past deadline: status=%d stdout=%q diag=%q",
			status, out.String(), diag.String())
	}
	if strings.Contains(diag.String(), "gate=summary-ready") {
		t.Fatalf("logged summary-ready without committed claim: status=%d diag=%q", status, diag.String())
	}
	if readNotesClaimed(t, cachePath) {
		t.Fatalf("claim committed and burned before Core close finished: status=%d stdout=%q diag=%q",
			status, out.String(), diag.String())
	}
	// With a responsive Core, the unburned claim is delivered once.
	fastCore := fakeTMT(t, reminderFakeScript(configPath, squad, ""))
	t.Setenv("TMT_EXECUTABLE", fastCore.executable)
	var out2, diag2 strings.Builder
	status2 := ReminderContext(strings.NewReader(in), &out2, &diag2, time.Now().Add(2*time.Second))
	if status2 != 0 || !strings.Contains(out2.String(), "Squad p: stale lead notes") {
		t.Fatalf("unburned claim was not delivered: status=%d stdout=%q diag=%q", status2, out2.String(), diag2.String())
	}
}

func TestReminderBeforeClaimDeclinesWithoutMutatingCache(t *testing.T) {
	f := newStaleFixture(t)
	rows, content := staleMembers(), staleNotes("one")
	f.record(rows, content, nil, 1000)
	observer := f.observer()
	path := observer.path
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	_, got := observer.recordForReminder(rows, nil, &ProviderCache{document: Obj()}, content, nil, 61_000, staleLead, func() bool {
		called++
		return false
	})
	if called != 1 || got != nil {
		t.Fatalf("called=%d claim=%+v, want 1 and nil", called, got)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("cache mutated when beforeClaim returned false: err=%v", err)
	}
	check := f.observer()
	defer check.Close()
	if !check.Active() {
		t.Fatal("observer did not release lock after declined claim")
	}
}
