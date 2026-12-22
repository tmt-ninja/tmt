package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const whyIdentity = "11111111-1111-4111-8111-111111111111"

func orchRequest(fields string) []byte {
	return []byte(`{"version":1,"operation":"orchestration.read","input":` + fields + `}`)
}

func TestOrchestrationRejectsInvalidQueriesBeforeOpeningStorage(t *testing.T) {
	const subject = `"subject":{"kind":"identity","id":"` + whyIdentity + `"}`
	dir := filepath.Join(t.TempDir(), "absent")
	session := requestSession{root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}}
	for i, input := range []string{
		`{"view":"why"}`,
		`{"view":"plans","plan":" "}`,
		`{"view":"plans","plan":1}`,
		`{"view":"plans","plan":"Quiet","plan":"Shift"}`,
		`{"view":"plans","rangeDays":1}`,
		`{"view":"overview","rangeDays":2}`,
		`{"view":"overview","atMs":0}`,
		`{"view":"overview","memberQuery":" "}`,
		`{"view":"preview"}`,
		`{"view":"preview","candidate":{"id":"a","id":"b"}}`,
		`{"view":"overview","candidate":null}`,
		`{"view":"talks","atMs":1}`,
		`{"view":"talks","limit":0}`,
		`{"view":"talks","memberQuery":" "}`,
		`{"view":"talks","after":" "}`,
		`{"view":"routes","limit":257}`,
		`{"view":"routes","atMs":0}`,
		`{"view":"routes","atMs":9007199254740992}`,
		`{"view":"routes","after":"key","after":"other"}`,
		`{"view":"routes","after":"` + strings.Repeat("a", 161) + `"}`,
		`{"view":"jobs","limit":129}`,
		`{"view":"job","jobId":"j1"}`,
		`{"view":"job","jobId":"00000000-0000-0000-0000-000000000000"}`,
		`{"view":"job","jobId":"11111111-1111-4111-8111-111111111111","limit":1}`,
		`{"view":` + strings.Repeat(" ", 36_865) + `"plans"}`,
		`{"view":"why","subject":{"kind":"request","id":"` + whyIdentity + `"}}`,
		`{"view":"why","subject":{"kind":"identity","kind":"identity","id":"` + whyIdentity + `"}}`,
		`{"view":"why","subject":{"kind":"identity","id":"` + whyIdentity + `","name":"name"}}`,
		`{"view":"why",` + subject + `,"before":0}`,
		`{"view":"why",` + subject + `,"before":9007199254740992}`,
		`{"view":"why",` + subject + `,"limit":0}`,
		`{"view":"why",` + subject + `,"limit":101}`,
		`{"view":"why",` + subject + `,"rangeDays":1}`,
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			result, err := session.respond(orchRequest(input))
			var body struct{ Error Fault }
			if err != nil || result.Status != 1 || json.Unmarshal(result.Body, &body) != nil || body.Error.Code != "API_INPUT_INVALID" {
				t.Fatalf("result = %d %s, %v", result.Status, result.Body, err)
			}
		})
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid query touched storage: %v", err)
	}
}

func TestOrchestrationAdmitsNativeTalkAndRoutePages(t *testing.T) {
	for _, input := range []string{
		`{"view":"talks","memberQuery":"Worker","limit":256,"after":"previous:pair"}`,
		`{"view":"routes","atMs":1795878000000,"limit":1,"after":"previous:route"}`,
	} {
		if action := decodeOrchestration([]byte(input), 1795878000000); action == nil {
			t.Fatalf("valid orchestration query refused: %s", input)
		}
	}
}

// Mirrors the native Why journal ordering, uncertainty and read-only cursor assertions.
func TestWhyReadsTransactionalEventsAndPreservesUncertainty(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, home.DatabaseName)
	session := requestSession{root: home.Root{Dir: dir, Database: dbPath}}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	const subject = `"subject":{"kind":"identity","id":"` + whyIdentity + `"}`
	read := func(fields string) orchestration.JournalView {
		t.Helper()
		result, err := session.respond(orchRequest(`{"view":"why",` + subject + fields + `}`))
		var page orchestration.JournalView
		if err != nil || result.Status != 0 || json.Unmarshal(result.Body, &page) != nil {
			t.Fatalf("result = %d %s, %v", result.Status, result.Body, err)
		}
		return page
	}
	empty := read("")
	if empty.SchemaVersion != 1 || empty.Subject.ID != whyIdentity || empty.Items == nil || len(empty.Items) != 0 || empty.NextBefore != nil ||
		!empty.Coverage.LiveProducers || empty.Coverage.HistoryComplete ||
		!reflect.DeepEqual(empty.Coverage.Producers, []string{"receiving_hold", "digest_claim", "digest_settlement", "route_restricted",
			"route_grant", "talk_limit", "talk_resumed", "talk_hold_expired"}) {
		t.Fatalf("empty page = %+v", empty)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UnixMilli()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, pair := range [][2]string{{"block", "held"}, {"delay", "held"}, {"send", "uncertain"}, {"jobRun", "completed"}} {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO orchestration_decisions
			(recorded_ms,expires_ms,subject_kind,subject_id,recipient_id,action,outcome,reason,configuration_revision,time_zone,sources)
			VALUES(?,?,'identity',?,?,?,?,'fixture_transition',4,'Asia/Tokyo','[]')`,
			now, now+60_000, whyIdentity, whyIdentity, pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cursor := func() uint64 {
		t.Helper()
		var value uint64
		if err := db.QueryRowContext(t.Context(), "SELECT value FROM change_cursor WHERE id=1").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := cursor()
	first := read(`,"limit":2`)
	if len(first.Items) != 2 || first.Items[0].Action != "jobRun" || first.Items[1].Outcome != "uncertain" ||
		first.NextBefore == nil || *first.NextBefore != first.Items[1].ID {
		t.Fatalf("first page = %+v", first)
	}
	second := read(fmt.Sprintf(`,"before":%d`, *first.NextBefore))
	if len(second.Items) != 2 || second.Items[0].Action != "delay" || second.Items[1].Action != "block" || second.NextBefore != nil {
		t.Fatalf("second page = %+v", second)
	}
	entry := second.Items[0]
	if entry.ActorID != nil || entry.RecipientID == nil || string(*entry.RecipientID) != whyIdentity ||
		entry.Subject != empty.Subject || entry.Sources == nil || len(entry.Sources) != 0 ||
		entry.Reason != "fixture_transition" || entry.ConfigurationRevision != 4 || entry.TimeZone != "Asia/Tokyo" ||
		entry.RecordedAtMs != uint64(now) || second.ObservedAtMs-second.Coverage.RetainedAfterMs != second.Coverage.RetentionMs ||
		cursor() != before {
		t.Fatalf("journal evidence = %+v, coverage = %+v", entry, second.Coverage)
	}
}

func TestPlansAPIUsesNativeScheduleFields(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, home.DatabaseName)
	session := requestSession{root: home.Root{Dir: dir, Database: dbPath}}
	if fault := session.open(t.Context()); fault != nil {
		t.Fatal(fault)
	}
	defer session.close()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if _, err := db.ExecContext(t.Context(), `INSERT INTO orchestration_plans VALUES
		('11111111-1111-4111-8111-111111111111','Quiet',1,1,1,
		'{"kind":"daily","start":"08:00","end":"14:00","allDay":false}','{"receiving":{"mode":"direct"}}');
		INSERT INTO orchestration_plan_targets VALUES
		('11111111-1111-4111-8111-111111111111',0,'{"kind":"all"}');`); err != nil {
		t.Fatal(err)
	}
	result, err := session.respond(orchRequest(`{"view":"plans","plan":"Quiet"}`))
	var body struct {
		Plans []struct {
			Schedule map[string]any
			Fields   map[string]any
		}
	}
	if err != nil || result.Status != 0 || json.Unmarshal(result.Body, &body) != nil || len(body.Plans) != 1 {
		t.Fatalf("plans response = %d %s, %v", result.Status, result.Body, err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(`{"kind":"weekly","anchorDate":"1969-12-29","intervalWeeks":1,"weekdays":[1,2,3,4,5,6,7],"start":"08:00","end":"14:00","allDay":false}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(body.Plans[0].Schedule, want) ||
		!reflect.DeepEqual(body.Plans[0].Fields["receiving"], map[string]any{"mode": "direct"}) {
		t.Fatalf("native schedule fields = %s", result.Body)
	}
}

// asRecordedUser stands in for the caller check the CLI wires up.
func asRecordedUser(context.Context, *storage.Storage, *string) (*core.JobActor, *core.RequestFailure) {
	return &core.JobActor{RecordedUser: true}, nil
}

func TestSquadJobMessagePriority(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	session := requestSession{root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}, jobActor: asRecordedUser}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	write := func(status int, input string) []byte {
		t.Helper()
		r, err := session.respond([]byte(`{"version":1,"operation":"orchestration.write","input":` + input + `}`))
		if err != nil || r.Status != status {
			t.Fatalf("job write %s: %d %s %v", input, r.Status, r.Body, err)
		}
		return r.Body
	}
	const candidate = `"candidate":{"squadRoomId":"11111111-1111-4111-8111-111111111111","message":"check","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0},`
	const add = `{"kind":"job.addSquad","pausedBy":"person",` + candidate
	for _, invalid := range []string{`"priority":"high"`, `"priority":""`, `"priority":"normal","lowMaxWaitMs":30000`, `"priority":"low","lowMaxWaitMs":29999`, `"priority":"low","lowMaxWaitMs":3600001`} {
		write(1, `{"phase":"preview","mutation":`+add+invalid+`}}}`)
	}
	apply := func(mutation string) []byte {
		t.Helper()
		preview := write(0, `{"phase":"preview","mutation":`+mutation+`}`)
		var p struct {
			ConfigurationRevision, PreviewAtMs uint64
			PreviewDigest                      string
		}
		if err := json.Unmarshal(preview, &p); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"phase":"apply","mutation":%s,"expectedConfigurationRevision":%d,"previewAtMs":%d,"previewDigest":%q,"consent":true}`, mutation, p.ConfigurationRevision, p.PreviewAtMs, p.PreviewDigest)
		if strings.Contains(mutation, `"lowMaxWaitMs":31000`) {
			if got := write(1, strings.Replace(body, `"lowMaxWaitMs":31000`, `"lowMaxWaitMs":32000`, 1)); !bytes.Contains(got, []byte("ORCH_CONFLICT")) {
				t.Fatalf("stale consent: %s", got)
			}
		}
		return write(0, body)
	}
	added := apply(add + `"priority":"low","lowMaxWaitMs":31000}}`)
	var doc struct {
		Job struct {
			ID         string
			Revision   uint64
			Definition struct {
				Priority     string
				LowMaxWaitMs *uint64
			}
		}
	}
	if err := json.Unmarshal(added, &doc); err != nil || doc.Job.Definition.Priority != "low" || doc.Job.Definition.LowMaxWaitMs == nil || *doc.Job.Definition.LowMaxWaitMs != 31000 {
		t.Fatalf("added: %s %v", added, err)
	}
	shown, err := session.respond(orchRequest(fmt.Sprintf(`{"view":"job","jobId":%q}`, doc.Job.ID)))
	var detail struct {
		Job struct {
			Definition struct {
				Priority     string
				LowMaxWaitMs uint64
			}
		}
	}
	if err != nil || shown.Status != 0 || json.Unmarshal(shown.Body, &detail) != nil || detail.Job.Definition.Priority != "low" || detail.Job.Definition.LowMaxWaitMs != 31000 {
		t.Fatalf("job detail: %s %v", shown.Body, err)
	}
	updated := apply(fmt.Sprintf(`{"kind":"job.set","jobId":%q,"revision":%d,%s"priority":"urgent"}}`, doc.Job.ID, doc.Job.Revision, candidate))
	if !bytes.Contains(updated, []byte(`"priority":"urgent"`)) {
		t.Fatalf("set: %s", updated)
	}
	list, err := session.respond(orchRequest(`{"view":"jobs"}`))
	if err != nil || list.Status != 0 || !bytes.Contains(list.Body, []byte(`"priority":"urgent"`)) || bytes.Contains(list.Body, []byte("lowMaxWaitMs")) {
		t.Fatalf("jobs: %s %v", list.Body, err)
	}
}

func TestJobWriteAPIRejectsUnapprovedAndStalePublication(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	session := requestSession{root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}, jobActor: asRecordedUser}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})

	const mutation = `{"kind":"job.add","candidate":{"message":" exact \u0000雪 ","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}}`
	call := func(status int, input string) []byte {
		t.Helper()
		result, err := session.respond([]byte(`{"version":1,"operation":"orchestration.write","input":` + input + `}`))
		if err != nil || result.Status != status {
			t.Fatalf("write = (%d) %s, want (%d), error = %v", result.Status, result.Body, status, err)
		}
		return result.Body
	}
	unapproved := call(1, `{"phase":"apply","mutation":`+mutation+`,"expectedConfigurationRevision":0,"previewAtMs":1,"previewDigest":"`+strings.Repeat("1", 64)+`","consent":false}`)
	if !bytes.Contains(unapproved, []byte(`"code":"API_INPUT_INVALID"`)) {
		t.Fatalf("unapproved = %s", unapproved)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("unapproved write opened storage: %v", err)
	}

	body := call(0, `{"phase":"preview","mutation":`+mutation+`}`)
	var preview struct {
		ConfigurationRevision uint64
		PreviewAtMs           uint64
		PreviewDigest         string
		RequiresConsent       bool
	}
	if err := json.Unmarshal(body, &preview); err != nil || !preview.RequiresConsent || preview.PreviewDigest == "" {
		t.Fatalf("preview = %s, error = %v", body, err)
	}
	query := fmt.Sprintf(`{"phase":"apply","mutation":%s,"expectedConfigurationRevision":%d,"previewAtMs":%d,"previewDigest":%q,"consent":true}`,
		mutation, preview.ConfigurationRevision, preview.PreviewAtMs, preview.PreviewDigest)
	first := call(0, query)
	if !bytes.Contains(first, []byte(`"displayId":"j1"`)) {
		t.Fatalf("first publication = %s", first)
	}
	stale := call(1, query)
	if !bytes.Contains(stale, []byte(`"code":"ORCH_CONFLICT"`)) {
		t.Fatalf("stale publication = %s", stale)
	}
	list, err := session.respond(orchRequest(`{"view":"jobs"}`))
	var page struct {
		Jobs []struct{ DisplayID string }
	}
	if err != nil || list.Status != 0 || json.Unmarshal(list.Body, &page) != nil || len(page.Jobs) != 1 || page.Jobs[0].DisplayID != "j1" {
		t.Fatalf("jobs after stale publication = (%d) %s, error = %v", list.Status, list.Body, err)
	}
}

// The same consent document is accepted byte for byte by native's
// orchestration/write.rs::resume. In particular an empty release still
// persists the window in storage/orchestration/sending.rs::release_person_holds.
func TestTalkResumePreviewApplyMatchesNative(t *testing.T) {
	const (
		request     core.RequestID = "req_33333333-3333-4333-8333-333333333333"
		expiredHold core.RequestID = "req_44444444-4444-4444-8444-444444444444"
	)
	a, b := core.IdentityID(whyIdentity), core.IdentityID("22222222-2222-4222-8222-222222222222")
	ctx := t.Context()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UnixMilli()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		for _, member := range []core.Identity{
			{ID: a, Name: "Alice", CanonicalName: "alice", Lifetime: core.LifetimeSaved},
			{ID: b, Name: "Bob", CanonicalName: "bob", Lifetime: core.LifetimeSaved},
		} {
			if err := tx.Identities().Insert(member, uint64(now-10_000)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, digestTestClock(now-5000))
	for _, id := range []core.RequestID{request, expiredHold} {
		_, err := service.Prepare(ctx, core.PrepareRequest{
			RequestID: id, AttemptID: core.AttemptID("a_" + string(id)), Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &a}, Recipient: &b,
			Route:   core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &b},
			Message: "retained prompt", ExpiresAtMs: uint64(now + 3600_000), RetentionDays: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "INSERT INTO orchestration_talk_holds(request_id,from_id,to_id,held_ms) VALUES(?,?,?,?),(?,?,?,?)",
		request, a, b, now-3000, expiredHold, a, b, now-2000); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE request_attempts SET expires_at_ms=? WHERE request_id=?", now-1000, expiredHold); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	session := requestSession{root: root}
	defer session.close()
	mutation := fmt.Sprintf(`{"kind":"talks.resume","aId":%q,"bId":%q}`, a, b)
	call := func(input string, status int) []byte {
		t.Helper()
		envelope := []byte(`{"version":1,"operation":"orchestration.write","input":` + input + "}")
		response, err := session.respond(envelope)
		if err != nil || response.Status != status {
			t.Fatalf("Go status %d: %s, %v", response.Status, response.Body, err)
		}
		return response.Body
	}
	preview := func(releases int) orchestration.TalkResumePreview {
		t.Helper()
		result := call(`{"phase":"preview","mutation":`+mutation+"}", 0)
		var p orchestration.TalkResumePreview
		if err := json.Unmarshal(result, &p); err != nil || p.Releases != releases || !p.RequiresConsent {
			t.Fatalf("preview = %s, %v", result, err)
		}
		return p
	}
	apply := func(p orchestration.TalkResumePreview) []byte {
		input := fmt.Sprintf(`{"phase":"apply","mutation":%s,"expectedConfigurationRevision":%d,"previewAtMs":%d,"previewDigest":%q,"consent":true}`,
			mutation, p.ConfigurationRevision, p.PreviewAtMs, p.PreviewDigest)
		return call(input, 0)
	}
	first := preview(1)
	if len(first.Held) != 2 || first.Held[0].RequestID != request || first.Held[1].State != "expired_unsent" {
		t.Fatalf("held = %+v", first.Held)
	}
	result := apply(first)
	if !bytes.Contains(result, []byte(`"released":["`+string(request)+`"]`)) {
		t.Fatalf("live release = %s", result)
	}
	// Move both persisted windows to a fixed earlier stamp so the next
	// check cannot pass merely because the first and second calls share a millisecond.
	paths := []string{root.Database}
	for _, path := range paths {
		conn, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.ExecContext(ctx, "UPDATE orchestration_talk_resumes SET resumed_ms=1")
		if closeErr := conn.Close(); err != nil || closeErr != nil {
			t.Fatalf("set window fixture %s: %v, %v", path, err, closeErr)
		}
	}
	second := preview(0)
	result = apply(second)
	if !bytes.Contains(result, []byte(`"changed":false`)) || !bytes.Contains(result, []byte(`"released":[]`)) {
		t.Fatalf("empty release = %s", result)
	}
	checkRows := func(path string) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var window uint64
		if err := db.QueryRowContext(ctx, "SELECT resumed_ms FROM orchestration_talk_resumes WHERE first_id=? AND second_id=?", a, b).Scan(&window); err != nil || window < second.PreviewAtMs {
			t.Fatalf("zero release did not restart the window in %s: stamp %d, preview %d, %v", path, window, second.PreviewAtMs, err)
		}
		var status, reason string
		var recipientRevision, settled, expires, recorded, revision uint64
		if err := db.QueryRowContext(ctx, `SELECT a.status,a.recipient_attention_revision,a.settled_at_ms,
   a.expires_at_ms,d.recorded_ms,d.reason,d.configuration_revision FROM request_attempts a
   JOIN orchestration_decisions d ON d.subject_id=a.request_id WHERE a.request_id=?`, request).
			Scan(&status, &recipientRevision, &settled, &expires, &recorded, &reason, &revision); err != nil ||
			status != "queued" || recipientRevision != 1 || settled != recorded || settled < first.PreviewAtMs ||
			expires != settled+core.RequestMinExpiryMs || reason != "talk_resumed" || revision != 0 {
			t.Fatalf("durable release in %s: %s %d %d %d %d %s %d, %v", path, status, recipientRevision, settled, expires, recorded, reason, revision, err)
		}
		var remaining string
		if err := db.QueryRowContext(ctx, "SELECT request_id FROM orchestration_talk_holds").Scan(&remaining); err != nil || remaining != string(expiredHold) {
			t.Fatalf("retained expired hold in %s: %q, %v", path, remaining, err)
		}
	}
	for _, path := range paths {
		checkRows(path)
	}
}

func TestRouteAllowPreviewApplyMatchesNative(t *testing.T) {
	ctx := t.Context()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	a, b := core.IdentityID(whyIdentity), core.IdentityID("22222222-2222-4222-8222-222222222222")
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().UnixMilli())
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		for _, member := range []core.Identity{
			{ID: a, Name: "Zulu", CanonicalName: "zulu", Lifetime: core.LifetimeSaved},
			{ID: b, Name: "Alpha", CanonicalName: "alpha", Lifetime: core.LifetimeSaved},
		} {
			if err := tx.Identities().Insert(member, now); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SyncReceiving(ctx, core.DigestReceivingWrite{Enabled: true, Default: core.OrchReceiving{Mode: core.OrchReceivingAuto}}); err != nil {
		t.Fatal(err)
	}
	changed, err := store.UpdateOrchestration(ctx, func(state core.OrchStoredState) (core.OrchSnapshot, error) {
		next := state.Snapshot
		next.Revision++
		next.Leads = []core.IdentityID{a}
		next.Plans = []core.OrchPlan{{ID: "33333333-3333-4333-8333-333333333333", Name: "Night <雪>", Revision: 1, Priority: 1, Enabled: true,
			Schedule: core.OrchPlanSchedule{Kind: "always"}, Targets: []core.OrchTarget{{Kind: "all"}},
			Fields: core.OrchPolicyFields{State: new(core.OrchState("low")), Sending: new(core.OrchSending("paused")),
				Receiving: new(core.OrchReceiving{Mode: core.OrchReceivingDirect}), TalkLimitPresent: true},
		}}
		return next, nil
	})
	if err != nil || !changed {
		t.Fatalf("publish fixture plan: %v, %v", changed, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	paths := []string{root.Database}
	// Protect native preview reconstruction from ambient calendar selection.
	for _, path := range paths {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, "UPDATE orchestration_settings SET time_zone='UTC'")
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("set zone %s: %v, %v", path, err, closeErr)
		}
	}
	session := requestSession{root: root}
	defer session.close()
	until := now + 600_000
	mutation := fmt.Sprintf(`{"kind":"route.allow","fromId":%q,"toId":%q,"untilMs":%d,"actorId":%q}`, a, b, until, a)
	call := func(input string, status int, compare bool) []byte {
		t.Helper()
		envelope := []byte(`{"version":1,"operation":"orchestration.write","input":` + input + "}")
		response, err := session.respond(envelope)
		if err != nil || response.Status != status {
			t.Fatalf("Go status %d: %s, %v", response.Status, response.Body, err)
		}
		return response.Body
	}
	preview := func() orchestration.RouteAllowPreview {
		t.Helper()
		data := call(`{"phase":"preview","mutation":`+mutation+"}", 0, false)
		var p orchestration.RouteAllowPreview
		if err := json.Unmarshal(data, &p); err != nil || p.PreviewDigest == "" || !p.RequiresConsent || len(p.Changes) != 0 {
			t.Fatalf("preview %s: %v", data, err)
		}
		return p
	}
	apply := func(p orchestration.RouteAllowPreview, status int) []byte {
		t.Helper()
		return call(fmt.Sprintf(`{"phase":"apply","mutation":%s,"consent":true,"previewAtMs":%d,"previewDigest":%q,"expectedConfigurationRevision":%d}`,
			mutation, p.PreviewAtMs, p.PreviewDigest, p.ConfigurationRevision), status, true)
	}
	old := preview()
	// A higher plan masks both base modes. Keep the revision fixed so only the
	// hidden receiving input can invalidate the approved digest.
	for _, path := range paths {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, `UPDATE digest_receiving_settings SET settings=json_set(settings,'$.defaultReceiving.mode','direct') WHERE id=1`)
		if closeErr := db.Close(); err != nil || closeErr != nil {
			t.Fatalf("change hidden base %s: %v, %v", path, err, closeErr)
		}
	}
	if data := apply(old, 1); !bytes.Contains(data, []byte(`"code":"ORCH_CONFLICT"`)) {
		t.Fatalf("missed hidden base drift: %s", data)
	}
	fresh := preview()
	// The lower-priority setting is absent from the effective view.
	if !reflect.DeepEqual(fresh.Before.Members, old.Before.Members) || fresh.PreviewDigest == old.PreviewDigest {
		t.Fatal("changed hidden base leaked through effective policy or escaped the digest")
	}
	if data := apply(fresh, 0); !bytes.Contains(data, []byte(`"changed":true`)) {
		t.Fatalf("apply: %s", data)
	}
	if data := apply(preview(), 0); !bytes.Contains(data, []byte(`"changed":false`)) {
		t.Fatalf("no-op: %s", data)
	}
	for _, path := range paths {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		var from, to, actor string
		var end, revision uint64
		err = db.QueryRowContext(ctx, `SELECT g.from_id,g.to_id,g.granted_by,g.until_ms,s.revision
   FROM orchestration_route_grants g CROSS JOIN orchestration_settings s`).Scan(&from, &to, &actor, &end, &revision)
		if closeErr := db.Close(); err != nil || closeErr != nil || from != string(a) || to != string(b) ||
			actor != string(a) || end != until || revision != 2 {
			t.Fatalf("grant in %s: %q %q %q until=%d revision=%d (%v, %v)", path, from, to, actor, end, revision, err, closeErr)
		}
	}
}

// The API never saves a check whose evaluator nobody resolved, and it stores
// what the program that serves it resolved.
func TestJobWriteAPIResolvesTheEvaluator(t *testing.T) {
	const named, byDefault, scriptOnly = `,"evaluator":{"name":"codex","timeoutMs":30000}`, `,"evaluator":{"timeoutMs":30000}`, ``
	resolver := func(*storage.Storage) orchestration.EvaluatorResolver {
		return func(_ context.Context, e core.JobCheckEvaluator) (core.JobCheckEvaluator, *core.RequestFailure) {
			e.Name, e.Model, e.Effort = "codex", "gpt-6-luna", "low"
			return e, nil
		}
	}
	for name, tc := range map[string]struct {
		evaluator string
		resolve   func(*storage.Storage) orchestration.EvaluatorResolver
		stored    string // empty when the save is refused
	}{
		"no resolver, named":       {named, nil, ""},
		"no resolver, default":     {byDefault, nil, ""},
		"no resolver, script only": {scriptOnly, nil, "null"},
		"resolver, named":          {named, resolver, `{"name":"codex","model":"gpt-6-luna","effort":"low"}`},
		"resolver, default":        {byDefault, resolver, `{"name":"codex","model":"gpt-6-luna","effort":"low"}`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "store")
			session := Server{Root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}, JobActor: asRecordedUser, ResolveEvaluators: tc.resolve}.newRequestSession()
			t.Cleanup(func() {
				if err := session.close(); err != nil {
					t.Error(err)
				}
			})
			call := func(request []byte) SessionResponse {
				t.Helper()
				result, err := session.respond(request)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			write := func(input string) SessionResponse {
				return call([]byte(`{"version":1,"operation":"orchestration.write","input":` + input + `}`))
			}
			mutation := `{"kind":"job.add","candidate":{"kind":"check","message":"rule","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0},"check":{"probe":{"lang":"sh","code":"echo ok","timeoutMs":1000}` + tc.evaluator + `}}}`
			apply := func(revision, at uint64, digest string) SessionResponse {
				return write(fmt.Sprintf(`{"phase":"apply","mutation":%s,"expectedConfigurationRevision":%d,"previewAtMs":%d,"previewDigest":%q,"consent":true}`, mutation, revision, at, digest))
			}
			previewed := write(`{"phase":"preview","mutation":` + mutation + `}`)
			var preview struct {
				ConfigurationRevision, PreviewAtMs uint64
				PreviewDigest                      string
			}
			applied := SessionResponse{}
			if tc.stored == "" {
				applied = apply(0, uint64(time.Now().UnixMilli()), strings.Repeat("1", 64))
				for _, result := range []SessionResponse{previewed, applied} {
					if result.Status == 0 || !bytes.Contains(result.Body, []byte(`"EVALUATOR_UNAVAILABLE"`)) {
						t.Fatalf("not refused: (%d) %s", result.Status, result.Body)
					}
				}
			} else {
				if err := json.Unmarshal(previewed.Body, &preview); err != nil || previewed.Status != 0 {
					t.Fatalf("preview = (%d) %s, %v", previewed.Status, previewed.Body, err)
				}
				if applied = apply(preview.ConfigurationRevision, preview.PreviewAtMs, preview.PreviewDigest); applied.Status != 0 {
					t.Fatalf("apply = (%d) %s", applied.Status, applied.Body)
				}
			}
			var page struct {
				Jobs []struct{ Evaluator json.RawMessage }
			}
			listed := call(orchRequest(`{"view":"jobs"}`))
			if err := json.Unmarshal(listed.Body, &page); err != nil {
				t.Fatalf("jobs = %s, %v", listed.Body, err)
			}
			if tc.stored == "" {
				if len(page.Jobs) != 0 {
					t.Fatalf("a refused job was saved: %s", listed.Body)
				}
				return
			}
			if len(page.Jobs) != 1 {
				t.Fatalf("jobs = %s", listed.Body)
			}
			got := string(page.Jobs[0].Evaluator)
			if got == "" {
				got = "null"
			}
			if got != tc.stored {
				t.Fatalf("stored evaluator = %s, want %s", got, tc.stored)
			}
		})
	}
}
