package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestInvalidDigestInputDoesNotCreateStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "unopened")
	server := Server{Root: home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}}
	input, _ := sessionFiles(t, []byte(`{"version":1,"operation":"digest.policy.show","input":{"identities":["not-an-id"]}}`))
	var output bytes.Buffer
	status, err := server.ServeOnce(input, &output)
	if err != nil || status != 1 || !strings.Contains(output.String(), "API_INPUT_INVALID") {
		t.Fatalf("invalid request = %d, %v, %s", status, err, output.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("invalid Digest input created storage: %v", err)
	}
}

func TestDigestSessionPersistsPolicyAndPreservesRevisionFault(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	const worker = "633631ab-fe10-45b3-832b-c76c9d0a97d6"
	const owner = "772ea84a-0238-4e82-935c-be14058d0729"
	now := uint64(time.Now().UnixMilli())
	err = store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: worker, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}, now); err != nil {
			return err
		}
		return tx.Identities().Insert(core.Identity{ID: owner, Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}, now)
	})
	closeErr := store.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed identities: %v, %v", err, closeErr)
	}

	until := now + 60_000
	write := fmt.Sprintf(`{"version":1,"operation":"digest.policy.set","input":{"identityId":%q,"ownerIdentityId":%q,"setterIdentityId":%q,"expectedRevision":0,"untilMs":%d,"maxHoldMs":1000}}`, worker, owner, owner, until)
	show := fmt.Sprintf(`{"version":1,"operation":"digest.policy.show","input":{"identities":[%q,%q]}}`, owner, worker)
	stats := fmt.Sprintf(`{"version":1,"operation":"digest.stats.show","input":{"identities":[%q]}}`, worker)
	input, output := sessionFiles(t, []byte(strings.Join([]string{write, write, show, stats, ""}, "\n")))
	server := Server{Root: root}
	status, err := server.ServeSession(input, output)
	bytes, readErr := os.ReadFile(output.Name())
	if err != nil || readErr != nil || status != 0 {
		t.Fatalf("session: %d, %v, %v", status, err, readErr)
	}
	lines := strings.Split(strings.TrimSuffix(string(bytes), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("session output = %q", bytes)
	}
	type policy struct {
		IdentityID                         string
		Revision, DigestUntilMs, MaxHoldMs uint64
		Active                             bool
		ActiveChecklist                    json.RawMessage
	}
	var current policy
	if err := json.Unmarshal([]byte(lines[0]), &current); err != nil || current.IdentityID != worker ||
		current.Revision != 1 || current.DigestUntilMs != until || !current.Active ||
		current.MaxHoldMs != 1000 || string(current.ActiveChecklist) != "null" {
		t.Fatalf("policy write = %s, %v", lines[0], err)
	}
	var rejected struct{ Error Fault }
	if err := json.Unmarshal([]byte(lines[1]), &rejected); err != nil || rejected.Error.Code != "DIGEST_REVISION_CONFLICT" {
		t.Fatalf("stale policy write = %s, %v", lines[1], err)
	}
	var policies struct{ Policies []policy }
	if err := json.Unmarshal([]byte(lines[2]), &policies); err != nil || len(policies.Policies) != 2 ||
		policies.Policies[0].IdentityID != owner || policies.Policies[0].Revision != 0 ||
		policies.Policies[1].IdentityID != worker || policies.Policies[1].Revision != 1 {
		t.Fatalf("policy read = %s, %v", lines[2], err)
	}
	if !strings.Contains(lines[3], `"oldestHeldAgeMs":null`) || !strings.Contains(lines[3], `"dueCount":0`) {
		t.Fatalf("Digest stats = %s", lines[3])
	}
}

type lowStatsStore struct {
	ports.DigestStore
	rows []core.DigestStats
}

func (s lowStatsStore) ReadStats(context.Context, core.DigestIdentityQuery) ([]core.DigestStats, error) {
	return s.rows, nil
}

func TestDigestStatsOptionalLowFields(t *testing.T) {
	const id = "633631ab-fe10-45b3-832b-c76c9d0a97d6"
	action := decodeDigest("digest.stats.show", []byte(`{"identities":["`+id+`"]}`), 1000)
	for _, tc := range []struct {
		stats core.DigestStats
		extra string
	}{
		{core.DigestStats{}, ""},
		{core.DigestStats{LowCount: 1, LowDeadlineMs: new(uint64(31000))}, `,"lowCount":1,"lowDeadlineMs":31000,"oldestNonLowAtMs":null`},
		{core.DigestStats{LowCount: 2, LowDeadlineMs: new(uint64(31000)), OldestNonLowAtMs: new(uint64(900))}, `,"lowCount":2,"lowDeadlineMs":31000,"oldestNonLowAtMs":900`},
	} {
		row := tc.stats
		row.IdentityID, row.ObservedAtMs = id, 1000
		row.HeldCount = row.LowCount
		if row.OldestNonLowAtMs != nil {
			row.HeldCount++
		}
		doc, err := action(t.Context(), lowStatsStore{rows: []core.DigestStats{row}})
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(doc)
		want := fmt.Sprintf(`{"stats":[{"identityId":%q,"heldCount":%d,"oldestHeldAgeMs":null,"deliveredDigests":0,"dueCount":0,"nextEligibleAtMs":null,"observedAtMs":1000%s}]}`, id, row.HeldCount, tc.extra)
		if err != nil || string(wire) != want {
			t.Fatalf("got %s, %v, want %s", wire, err, want)
		}
	}
}

func TestDisciplineHistoryOnly(t *testing.T) {
	d := &core.DisciplineHistory{Selected: "team/a", Result: "no_space", Skipped: []string{"team/b"}}
	page := core.DigestHistoryPage{Checklists: []core.DigestHistoryRecord{{Discipline: d}, {}}}
	wire, err := json.Marshal(historyDocument("seat", page))
	if err != nil || strings.Count(string(wire), `"discipline"`) != 1 || !strings.Contains(string(wire), `"discipline":{"selected":"team/a","result":"no_space","skipped":["team/b"]}`) {
		t.Fatalf("history=%s %v", wire, err)
	}
}

func TestDigestChecklistReadKeepsSummaryCountsOnly(t *testing.T) {
	const id = core.IdentityID("633631ab-fe10-45b3-832b-c76c9d0a97d6")
	checklist := core.DigestChecklistID("772ea84a-0238-4e82-935c-be14058d0729")
	const request = core.RequestID("req_09175482-a733-409c-b94e-05f93de8e1a8")
	selected := &core.DigestChecklist{
		ID: checklist, State: core.DigestStateDelivered, Projection: core.DigestProjectionIncomingSummary,
		Summary: &core.DigestSummaryCounts{IncomingCount: 2, UrgentCount: 1},
	}
	prompt := "first\r\nsecond\u202e line"
	page := core.DigestChecklistPage{SelectedChecklist: selected, Total: 2, Items: []core.DigestItem{{
		DigestItemEvidence: core.DigestItemEvidence{Sequence: 4, CreatedAtMs: 50}, RequestID: request,
		Source: core.DigestSourceIncoming, Prompt: &prompt,
		Reply: &core.DigestReplyProof{Receipt: "v2_fixture"},
	}}}
	query := core.DigestChecklistQuery{IdentityID: id, ChecklistID: &checklist, Limit: 1}
	wire, err := json.Marshal(checklistPageDocument(query, page))
	if err != nil || string(wire) != `{"identityId":"633631ab-fe10-45b3-832b-c76c9d0a97d6","checklistId":"772ea84a-0238-4e82-935c-be14058d0729","projection":"incoming_summary","incomingCount":2,"urgentCount":1,"items":[],"total":2,"remaining":0,"nextAfter":null}` {
		t.Fatalf("settled summary = %s, %v", wire, err)
	}
	page.SelectedChecklist = nil
	wire, err = json.Marshal(checklistPageDocument(query, page))
	if err != nil || !strings.Contains(string(wire), `"nextAfter":4`) || !strings.Contains(string(wire), `"remaining":1`) ||
		!strings.Contains(string(wire), `"preview":"first second  line"`) ||
		!strings.Contains(string(wire), `"inspectCommand":"`+flavor.Binary+` result `+string(request)+` --json"`) ||
		!strings.Contains(string(wire), `"replyCommand":"`+flavor.Binary+` reply `+string(request)+` --receipt v2_fixture --message \u003ctext\u003e"`) {
		t.Fatalf("ordinary page = %s, %v", wire, err)
	}
	page.Items[0].RemoteDevice = "Phone"
	page.Items[0].Prompt = new("[remote: Example]")
	wire, err = json.Marshal(checklistPageDocument(query, page))
	if err != nil || !strings.Contains(string(wire), `"remoteDevice":"Phone"`) || !strings.Contains(string(wire), `"preview":"[remote: Example]"`) {
		t.Fatalf("remote checklist = %s, %v", wire, err)
	}
	long := strings.Repeat("界", 161)
	if got := digestPreview(&long); got != strings.Repeat("界", 160) {
		t.Fatalf("Unicode preview = %q", got)
	}
}

func TestDigestRulesAcrossAPISessions(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	const owner = "772ea84a-0238-4e82-935c-be14058d0729"
	const team = "11111111-1111-4111-8111-111111111111"
	err = store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: owner, Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		yes := "true"
		if _, err := tx.Identities().ApplyMetadata(owner, []core.MetadataChange{{Key: "user", Value: &yes}}); err != nil {
			return err
		}
		_, err := tx.Rooms().Put(team, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{owner}})
		return err
	})
	if closeErr := store.Close(); err != nil || closeErr != nil {
		t.Fatalf("%v %v", err, closeErr)
	}
	preview := false
	server := Server{Root: root, RuleActor: func(_ context.Context, _ *storage.Storage, readOnly bool) storage.RuleActor {
		preview = readOnly
		return storage.RuleActor{ID: owner}
	}}
	call := func(op, input, want string) string {
		t.Helper()
		in, _ := sessionFiles(t, []byte(fmt.Sprintf(`{"version":1,"operation":"digest.rules.%s","input":%s}`, op, input)))
		var buf bytes.Buffer
		status, err := server.ServeOnce(in, &buf)
		if err != nil || status != 0 || !strings.Contains(buf.String(), want) {
			t.Fatalf("%s: %d %v %s", op, status, err, buf.String())
		}
		return buf.String()
	}
	call("set", `{"id":"poll","team":"core","ifRevision":0,"reason":"Measure","rule":{"trigger":{"kind":"hook","tool":"shell","matcher":"polling"}}}`, `"enabled":false`)
	call("show", `{"id":"poll","team":"core"}`, `"unsupportedDrivers":["agy"]`)
	pinned := `{"team":"core","teamId":"` + team + `"}`
	before := time.Now().UnixMilli()
	wire := call("counts", pinned, `"matches":null`)
	var projection struct {
		Team    string           `json:"teamId"`
		From    int64            `json:"fromMs"`
		Through int64            `json:"throughMs"`
		Items   []map[string]any `json:"items"`
	}
	decoder := json.NewDecoder(strings.NewReader(wire))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&projection); err != nil || projection.Team != team || projection.Through < before || projection.Through > time.Now().UnixMilli() || projection.Through-projection.From != 86400000 || len(projection.Items) != 1 {
		t.Fatalf("unexpected server window or team %s: %v", wire, err)
	}
	item := projection.Items[0]
	if len(item) != 9 || item["id"] != "poll" || item["kind"] != "hook" || item["revision"] != float64(1) {
		t.Fatal(wire)
	}
	for _, k := range []string{"matches", "matchingSeats", "run", "queued", "skipped", "lastRunMs"} {
		if value, ok := item[k]; !ok || value != nil {
			t.Fatal(wire)
		}
	}
	if !preview {
		t.Fatal("counts must not reconcile the binding")
	}
	prefix := strings.TrimSuffix(pinned, "}")
	for _, input := range []string{
		`{"team":"core"}`, `{"teamId":"` + team + `"}`, prefix + `,"seat":"owner"}`,
		prefix + `,"windowMs":1}`, prefix + `,"sinceMs":0}`, prefix + `,"id":"poll"}`, prefix + `,"throughMs":1}`,
	} {
		in, _ := sessionFiles(t, []byte(`{"version":1,"operation":"digest.rules.counts","input":`+input+`}`))
		var buf bytes.Buffer
		if status, err := server.ServeOnce(in, &buf); err != nil || status == 0 || !strings.Contains(buf.String(), "API_INPUT_INVALID") {
			t.Fatalf("counts %s: %d %v %s", input, status, err, buf.String())
		}
	}
	call("set", `{"id":"ping","team":"core","ifRevision":0,"reason":"Check reminders","rule":{"trigger":{"kind":"discipline","mode":"passive"},"output":{"prompt":"Use notifications."}}}`, `"revision":1`)
	call("set", `{"id":"ping","team":"core","seat":"owner","ifRevision":1,"reason":"Fewer reminders","rule":{"trigger":{"n":10}}}`, `"trigger.n":"seat"`)
	call("evaluate", `{"id":"ping","team":"core","ifRevision":2,"event":{"kind":"discipline","id":"m10","count":10}}`, `"wouldAct":"deliver"`)
	call("revert", `{"id":"ping","team":"core","seat":"owner","ifRevision":2,"reason":"Restore cadence"}`, `"n":5`)
	call("history", `{"id":"ping","team":"core","seat":"owner"}`, `"reason":"Fewer reminders"`)
	if preview {
		t.Fatal("ordinary caller path changed")
	}
	call("show", `{"id":"ping","team":"core","seat":"owner","dryRun":true}`, `"applicable":true`)
	if !preview {
		t.Fatal("preview reconciles caller")
	}
	call("delete", `{"team":"core","id":"poll","reason":"Retired","ifRevision":1}`, `"operation":"delete"`)
	call("counts", pinned, `"items":[]`)
}
