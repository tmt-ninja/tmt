package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func testRoot(t testing.TB) home.Root {
	t.Helper()
	parent := t.TempDir()
	root, err := home.Resolve(func(key string) (string, bool) {
		if key == home.EnvHome {
			return filepath.Join(parent, "go ? # storage"), true
		}
		return "", false
	}, parent)
	if err != nil {
		t.Fatal(err)
	}
	// Most storage fixtures exercise the ordinary replacement opener.
	// Trial tests opt their private roots in explicitly.
	root.TrialNative = false
	return root
}

func BenchmarkOpenCurrentStorage(b *testing.B) {
	root := testRoot(b)
	openAndClose := func() {
		store, err := Open(b.Context(), root)
		if err != nil {
			b.Fatal(err)
		}
		if err := store.Close(); err != nil {
			b.Fatal(err)
		}
	}
	openAndClose() // Exclude first-run migrations and hook queue creation.
	b.ReportAllocs()
	for b.Loop() {
		openAndClose()
	}
}

func TestFTS5CheckLeavesTempSchemaUntouched(t *testing.T) {
	db, err := openSQLitePool(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := checkFTS5(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := conn.QueryRowContext(t.Context(), "PRAGMA temp.schema_version").Scan(&version); err != nil || version != 0 {
		t.Fatalf("temp schema version = %d, %v, want 0", version, err)
	}
}

func TestOpenCurrentSchema(t *testing.T) {
	root := testRoot(t)
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	assertHookQueueReady(t, filepath.Join(root.Dir, hookQueueFilename))

	for _, tc := range []struct{ query, want string }{
		{"PRAGMA journal_mode", "wal"},
		{"PRAGMA foreign_keys", "1"},
		{"PRAGMA synchronous", "1"},
		{"PRAGMA busy_timeout", "5000"},
		{"PRAGMA journal_size_limit", "4194304"},
		{"SELECT COUNT(*) FROM _migrations", "119"},
		{"SELECT name FROM _migrations WHERE version = 101", "mark confirmation-only replies quiet"},
		{"SELECT name FROM _migrations WHERE version = 102", "record capture-only replies by their typed text"},
		{"SELECT name FROM _migrations WHERE version = 103", "hold lines agents ask to type into another member's terminal"},
		{"SELECT name FROM _migrations WHERE version = 104", "retain explicitly kept sent messages independently of request expiry"},
		{"SELECT name FROM _migrations WHERE version = 105", "retain Remote device attribution separately from request text"},
		{"SELECT name FROM _migrations WHERE version = 106", "remember which provider sessions a usage ledger has sampled"},
		{"SELECT name FROM _migrations WHERE version = 107", "count settled checklist messages and retain discipline decisions"},
		{"SELECT name FROM _migrations WHERE version = 108", "adopt Digest priorities, rule revisions and rule events"},
		{"SELECT name FROM _migrations WHERE version = 109", "store message priority and low maximum wait on orchestration jobs"},
		{"SELECT name FROM _migrations WHERE version = 110", "index request turns by their start"},
		{"SELECT name FROM _migrations WHERE version = 111", "store the user's evaluator commands and default evaluator"},
		{"SELECT name FROM _migrations WHERE version = 112", "add check jobs, their approval and budget, and one run history"},
		{"SELECT name FROM _migrations WHERE version = 113", "keep the latest failed start of a scheduled job"},
		{"SELECT name FROM _migrations WHERE version = 114", "let the user lift the daily limits and the approval of check jobs"},
		{"SELECT name FROM _migrations WHERE version = 115", "record when a scheduled job was last changed"},
		{"SELECT name FROM _migrations WHERE version = 116", "remember a start whose identity text was not delivered"},
		{"SELECT name FROM _migrations WHERE version = 117", "keep the start options of a member"},
		{"SELECT name FROM _migrations WHERE version = 118", "record the program that a check run started"},
		{"SELECT name FROM _migrations WHERE version = 119", "give each waiting message its place in the conversation"},
		{"SELECT COUNT(*) FROM pragma_foreign_key_check", "0"},
	} {
		var got string
		if err := store.db.QueryRowContext(t.Context(), tc.query).Scan(&got); err != nil || got != tc.want {
			t.Errorf("%s = %q, %v, want %q", tc.query, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		path string
		want os.FileMode
	}{{root.Dir, 0o700}, {root.Database, 0o600}, {root.Database + "-wal", 0o600}, {root.Database + "-shm", 0o600}} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != tc.want {
			t.Errorf("mode of %s = %o, want %o", tc.path, info.Mode().Perm(), tc.want)
		}
	}

	writer, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	reopened, err := Open(ctx, root)
	if err != nil {
		t.Fatalf("current database must open while a writer holds it: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func previousSchemaRoot(t *testing.T) home.Root {
	t.Helper()
	root := testRoot(t)
	// Migrations also create a hook queue. Snapshot just the old Core DB
	// into a clean root so strict opener tests can detect provisioning.
	conn := predecessor(t, SchemaVersion-1)
	if err := secureDirectory(root.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "VACUUM INTO ?", root.Database); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root.Database, 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestJobPriorityMigration(t *testing.T) {
	ctx := t.Context()
	conn := predecessor(t, 108)
	execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms)
		VALUES('legacy',3,'check','{}','person',1)`)
	if err := migrateThrough(ctx, conn, 109); err != nil {
		t.Fatal(err)
	}
	var priority string
	var wait *uint64
	if err := conn.QueryRowContext(ctx, "SELECT priority,low_max_wait_ms FROM orchestration_jobs WHERE id='legacy' AND revision=3 AND message='check'").Scan(&priority, &wait); err != nil || priority != "normal" || wait != nil {
		t.Fatalf("legacy job %q %v: %v", priority, wait, err)
	}
	cursor := func() int64 {
		var n int64
		if err := conn.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := cursor()
	execMigrationTest(t, conn, "UPDATE orchestration_jobs SET priority='low'")
	execMigrationTest(t, conn, "UPDATE orchestration_jobs SET low_max_wait_ms=30000")
	execMigrationTest(t, conn, "UPDATE orchestration_jobs SET low_max_wait_ms=30000")
	if got := cursor(); got != before+2 {
		t.Fatalf("cursor advanced by %d", got-before)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE orchestration_jobs SET priority='normal'"); err == nil {
		t.Fatal("normal job accepted a low max wait")
	}
}

func TestCheckJobMigrationKeepsRunsSequenceAndCursor(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	conn := predecessor(t, 111)
	execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms)
		VALUES('job',1,'send','{}','person',1)`)
	for i := 1; i <= 4; i++ {
		execMigrationTest(t, conn, `INSERT INTO office_dispatch_operations(operation_id,intent_digest,receipt)
			VALUES(?,?,'{}')`, fmt.Sprintf("%036d", i), strings.Repeat("a", 64))
		execMigrationTest(t, conn, `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,operation_id,recorded_ms)
			VALUES('job',1,?1,?1,0,printf('%036d',?1),?1)`, i)
	}
	// A gap and a deleted newest run: neither ID may be used again.
	execMigrationTest(t, conn, "DELETE FROM orchestration_job_runs WHERE id IN (2,4)")
	readInt := func(query string) (got int64) {
		t.Helper()
		if err := conn.QueryRowContext(ctx, query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return got
	}
	const cursor = "SELECT value FROM change_cursor WHERE id=1"
	before := readInt(cursor)
	if err := migrateThrough(ctx, conn, 112); err != nil {
		t.Fatal(err)
	}
	if got := readInt(cursor); got != before {
		t.Fatalf("migration advanced the cursor from %d to %d", before, got)
	}
	if got := readInt(`SELECT count(*) FROM orchestration_job_runs WHERE id IN (1,3) AND id=slot_ms AND id=observed_slot_ms
		AND operation_id=printf('%036d',id) AND recorded_ms=id AND manual=0 AND outcome IS NULL`); got != 2 || readInt("SELECT count(*) FROM orchestration_job_runs") != 2 {
		t.Fatalf("migration changed stored runs: %d kept", got)
	}
	if got := readInt("SELECT count(*) FROM orchestration_jobs WHERE id='job' AND kind='message' AND check_definition IS NULL"); got != 1 {
		t.Fatal("existing job is not a message job")
	}
	if got := readInt("SELECT count(*) FROM pragma_foreign_key_check"); got != 0 {
		t.Fatalf("%d foreign key violations", got)
	}
	execMigrationTest(t, conn, `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome)
		VALUES('job',1,9,9,0,9,'running')`)
	if got := readInt("SELECT id FROM orchestration_job_runs WHERE slot_ms=9"); got != 5 {
		t.Fatalf("next run ID is %d, want 5", got)
	}
	for name, statement := range map[string]string{
		"second claim of a slot":           `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome) VALUES('job',1,9,9,0,9,'running')`,
		"message run without an operation": `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms) VALUES('job',1,10,10,0,9)`,
		"error without a code":             "UPDATE orchestration_job_runs SET outcome='error' WHERE id=5",
		"check without a definition":       "UPDATE orchestration_jobs SET kind='check'",
		"message with a check definition":  "UPDATE orchestration_jobs SET check_definition='{}'",
	} {
		if _, err := conn.ExecContext(ctx, statement); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	before = readInt(cursor)
	execMigrationTest(t, conn, "UPDATE orchestration_job_runs SET outcome='ok',finished_ms=10,result='{}',evaluator='a',evaluator_started=1,cost_micro_usd=5 WHERE id=5")
	if got := readInt(cursor); got != before+1 {
		t.Fatalf("settling a run advanced the cursor by %d", got-before)
	}
}

func TestCheckJobMigrationRefusesCustomRunHistoryUnchanged(t *testing.T) {
	for name, custom := range map[string]string{
		"column":        "ALTER TABLE orchestration_job_runs ADD COLUMN note TEXT",
		"index":         "CREATE INDEX custom_runs ON orchestration_job_runs(recorded_ms)",
		"other trigger": "CREATE TRIGGER custom_runs AFTER INSERT ON orchestration_jobs BEGIN DELETE FROM orchestration_job_runs; END",
		"missing index": "DROP INDEX orchestration_job_runs_job",
	} {
		t.Run(name, func(t *testing.T) {
			parallelStorageFixture(t)
			ctx := t.Context()
			conn := predecessor(t, 111)
			execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms)
				VALUES('job',1,'send','{}','person',1)`)
			execMigrationTest(t, conn, custom)
			state := func() (got string) {
				t.Helper()
				if err := conn.QueryRowContext(ctx, `SELECT (SELECT group_concat(name||COALESCE(sql,''),char(10)) FROM (SELECT name,sql FROM sqlite_schema ORDER BY name))
					||(SELECT value FROM change_cursor)||(SELECT count(*) FROM orchestration_jobs)`).Scan(&got); err != nil {
					t.Fatal(err)
				}
				return got
			}
			before := state()
			if err := migrateThrough(ctx, conn, 112); err == nil || !strings.Contains(err.Error(), "check job migration") {
				t.Fatalf("custom run history was not refused: %v", err)
			}
			if got, err := recordedThrough(ctx, conn); err != nil || got != 111 || state() != before {
				t.Fatalf("refusal changed the store: version %d, %v", got, err)
			}
			// The binary that made this store still opens it and records a run.
			if err := migrateThrough(ctx, conn, 111); err != nil {
				t.Fatal(err)
			}
			execMigrationTest(t, conn, "INSERT INTO office_dispatch_operations(operation_id,intent_digest,receipt) VALUES(?,?,'{}')", fmt.Sprintf("%036d", 1), strings.Repeat("a", 64))
			execMigrationTest(t, conn, `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,operation_id,recorded_ms)
				VALUES('job',1,1,1,0,?,1)`, fmt.Sprintf("%036d", 1))
		})
	}
}

func TestCheckJobMigrationKeepsSequenceOfEmptyHistory(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 111)
	execMigrationTest(t, conn, "INSERT INTO sqlite_sequence(name,seq) VALUES('orchestration_job_runs',7)")
	if err := migrateThrough(t.Context(), conn, 112); err != nil {
		t.Fatal(err)
	}
	var seq int
	if err := conn.QueryRowContext(t.Context(), "SELECT seq FROM sqlite_sequence WHERE name='orchestration_job_runs'").Scan(&seq); err != nil || seq != 7 {
		t.Fatalf("sequence = %d, %v; want 7", seq, err)
	}
}

func TestCheckLimitMigrationKeepsTheBudget(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 113)
	execMigrationTest(t, conn, "INSERT INTO orchestration_check_budget(id,daily_runs,daily_micro_usd) VALUES(1,0,500000)")
	execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms) VALUES('job',1,'send','{}','person',1)`)
	execMigrationTest(t, conn, `INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome) VALUES('job',1,9,9,0,9,'running')`)
	read := func(query string) (got string) {
		t.Helper()
		if err := conn.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return got
	}
	const cursor = "SELECT value FROM change_cursor WHERE id=1"
	before := read(cursor)
	if err := migrateThrough(t.Context(), conn, 114); err != nil {
		t.Fatal(err)
	}
	if got := read(cursor); got != before {
		t.Fatalf("migration advanced the cursor from %s to %s", before, got)
	}
	if got := read("SELECT daily_runs||' '||typeof(daily_runs)||' '||daily_micro_usd FROM orchestration_check_budget"); got != "0 integer 500000" {
		t.Fatalf("budget = %s", got)
	}
	// Nobody switched approval off, and no old run is marked.
	if got := read("SELECT (SELECT COUNT(*) FROM orchestration_check_approval_off)||' '||(SELECT SUM(without_approval) FROM orchestration_job_runs)"); got != "0 0" {
		t.Fatalf("defaults = %s", got)
	}
	for _, change := range []string{
		"UPDATE orchestration_check_budget SET daily_runs='unlimited'",
		"INSERT INTO orchestration_check_approval_off(id,probe_path,off_ms) VALUES(1,'/bin',1)",
		"UPDATE orchestration_check_approval_off SET off_ms=2",
		"DELETE FROM orchestration_check_approval_off",
	} {
		before := read("SELECT value+1 FROM change_cursor WHERE id=1")
		execMigrationTest(t, conn, change)
		if got := read(cursor); got != before {
			t.Errorf("%s: cursor %s, want %s", change, got, before)
		}
	}
}

func TestJobChangeMigrationKeepsJobs(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 114)
	execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms) VALUES('job',3,'send','{}','person',1)`)
	if err := migrateThrough(t.Context(), conn, 115); err != nil {
		t.Fatal(err)
	}
	var kept bool
	if err := conn.QueryRowContext(t.Context(), "SELECT revision=3 AND changed_ms IS NULL FROM orchestration_jobs WHERE id='job'").Scan(&kept); err != nil || !kept {
		t.Fatalf("the job changed: %t, %v", kept, err)
	}
	if _, err := conn.ExecContext(t.Context(), "UPDATE orchestration_jobs SET changed_ms=0"); err == nil {
		t.Fatal("an impossible time was stored")
	}
}

func TestCheckProcessMigrationKeepsRuns(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 117)
	execMigrationTest(t, conn, `INSERT INTO orchestration_jobs(id,revision,message,schedule,pause_by,pause_ms) VALUES('job',3,'send','{}','person',1);
		INSERT INTO orchestration_job_runs(job_id,revision,slot_ms,observed_slot_ms,manual,recorded_ms,outcome) VALUES('job',3,1,1,0,1,'running')`)
	if err := migrateThrough(t.Context(), conn, 118); err != nil {
		t.Fatal(err)
	}
	var kept bool
	if err := conn.QueryRowContext(t.Context(), "SELECT outcome='running' AND process_group IS NULL FROM orchestration_job_runs").Scan(&kept); err != nil || !kept {
		t.Fatalf("the run changed: %t, %v", kept, err)
	}
	if _, err := conn.ExecContext(t.Context(), "UPDATE orchestration_job_runs SET process_group=1"); err == nil {
		t.Fatal("an impossible group was stored")
	}
}

func TestCheckLimitMigrationRefusesACustomBudget(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 113)
	execMigrationTest(t, conn, "ALTER TABLE orchestration_check_budget ADD COLUMN note TEXT")
	if err := migrateThrough(t.Context(), conn, 114); err == nil || !strings.Contains(err.Error(), "customized orchestration_check_budget") {
		t.Fatalf("custom budget was not refused: %v", err)
	}
	if got, err := recordedThrough(t.Context(), conn); err != nil || got != 113 {
		t.Fatalf("version %d, %v", got, err)
	}
}

func TestStartTextMigrationKeepsEveryBinding(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 115)
	execMigrationTest(t, conn, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES('plain','plain','plain','saved','1','1'),('running','running','running','saved','1','1')`)
	execMigrationTest(t, conn, `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,
		server_start_time,pane_pid,bound_at,last_verified_at) VALUES('b1','plain','tmux','%1','s','/s',1,'x',2,'1','1')`)
	execMigrationTest(t, conn, `INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,
		server_start_time,pane_pid,bound_at,last_verified_at,runtime_state,last_transition,runtime_pid,runtime_start_identity,
		observed_provider_session_id,launch_owner_pid,launch_owner_start_identity)
		VALUES('b2','running','pty','%2','s','/s',1,'x',2,'1','1','running','started',7,'seven','session',6,'six')`)
	read := func(query string) (got string) {
		t.Helper()
		if err := conn.QueryRowContext(t.Context(), query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return got
	}
	columns := read("SELECT group_concat(name) FROM pragma_table_info('bindings')")
	rows := "SELECT json_group_array(json_array(" + columns + ")) FROM (SELECT * FROM bindings ORDER BY id)"
	before, cursor := read(rows), read("SELECT value FROM change_cursor WHERE id=1")
	if err := migrateThrough(t.Context(), conn, 116); err != nil {
		t.Fatal(err)
	}
	if after := read(rows); after != before {
		t.Fatalf("bindings changed\nbefore %s\nafter  %s", before, after)
	}
	if got := read("SELECT COUNT(*) FROM bindings WHERE start_text_owed IS NULL"); got != "2" {
		t.Fatalf("%s of 2 bindings owe nothing", got)
	}
	// What only hooks read moves no reader.
	execMigrationTest(t, conn, "UPDATE bindings SET start_text_owed='session' WHERE id='b2'")
	if got := read("SELECT value FROM change_cursor WHERE id=1"); got != cursor {
		t.Fatalf("cursor %s, want %s", got, cursor)
	}
}

func TestDisciplineMigration(t *testing.T) {
	ctx := t.Context()
	conn := predecessor(t, 106)
	execMigrationTest(t, conn, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES('seat','member','member','saved','1','1')`)
	execMigrationTest(t, conn, `INSERT INTO digest_counters(identity_id,delivered_digests) VALUES('seat',17)`)
	if err := migrateThrough(ctx, conn, 107); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT settled_messages FROM digest_counters WHERE identity_id='seat' AND delivered_digests=17").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	execMigrationTest(t, conn, "DELETE FROM identities WHERE id='seat'")
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM digest_counters").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// The last lazy provisioner used the same SQL as 108 (apart from its
// leading newline). Pin that provenance independently of the ledger name.
func legacyDigestSQL(t *testing.T) string {
	t.Helper()
	body, err := migrationSQL(108)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != "17167b08bf13e1b8572bb48d9f75f9825ae1d45316ca4279246494d42269dcdb" {
		t.Fatal("108 no longer matches the legacy Digest v1 DDL")
	}
	return body
}

func TestDigestMigrationFrom103(t *testing.T) {
	for _, installed := range []bool{false, true} {
		t.Run(fmt.Sprintf("installed=%t", installed), func(t *testing.T) {
			ctx := t.Context()
			root := testRoot(t)
			conn := openBaselineFixture(t, root)
			if err := migrateThrough(ctx, conn, 103); err != nil {
				t.Fatal(err)
			}
			if installed {
				execMigrationTest(t, conn, legacyDigestSQL(t))
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := openSQLite(root.Database)
			if err != nil {
				t.Fatal(err)
			}
			old := &Storage{db: db, path: root.Database}
			defer old.Close()
			rev := uint64(0)
			q := core.DigestRuleInput{Team: "core", Id: "checks", IfRevision: &rev, Reason: "first definition", Rule: &core.DigestRule{
				Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell", Pattern: "^gh pr checks"},
				Output:  core.DigestRuleOutput{Action: "warn", Message: "Use a watch."},
			}}
			call := func(store *Storage, op, want string) {
				t.Helper()
				v, err := store.DigestRules(ctx, op, q, bindingOwnerID, 1000000+rev)
				if err != nil {
					t.Fatal(op, err)
				}
				b, err := json.Marshal(v)
				if err != nil || !strings.Contains(string(b), want) {
					t.Fatalf("%s: %s, %v", op, b, err)
				}
			}
			if installed {
				editResumeFixture(t, old, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at) VALUES(?,'Alice','alice','saved','1','1')`, bindingOwnerID)
				putRoomFixture(t, old, testRoomID, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{bindingOwnerID}})
				editResumeFixture(t, old, "INSERT INTO orchestration_leads(identity_id) VALUES (?)", bindingOwnerID)
				editResumeFixture(t, old, `INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,wait_active,status,
					inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms)
					VALUES ('a1','r1','inbox','agent',0,'queued',0,0,1000,3601000,604801000),
 ('a2','r2','inbox','agent',0,'queued',0,0,2000,3602000,604802000)`)
				editResumeFixture(t, old, "INSERT INTO digest_priorities VALUES('r1','urgent','normal',1234),('r2','urgent','urgent',2000)")
				call(old, "set", `"revision":1`)
				rev++
				q.Rule = nil
				q.Mode = "enforce"
				q.Reason = "second definition"
				call(old, "set", `"revision":2`)
				rev++
				q.Event = &core.DigestRuleEvent{Kind: "hook", Id: "once", Tool: "shell", Command: "gh pr checks 1"}
				call(old, "evaluate", `"action":"warn"`)
			}
			before := roomFixtureCursor(t, old)
			if err := old.Close(); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s, err := Open(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				if version, err := s.SchemaVersion(ctx); err != nil || version != uint64(SchemaVersion) {
					t.Fatal(version, err)
				}
				if err := s.transact(ctx, true, func(r records) error { _, err := digestTables(r, true); return err }); err != nil {
					t.Fatal(err)
				}
				if installed {
					var id string
					if err := s.db.QueryRowContext(ctx, `SELECT attempt_id FROM digest_priorities JOIN request_attempts USING(request_id)
						WHERE request_id='r1' AND requested='urgent' AND effective='normal' AND eligible_ms=1234`).Scan(&id); err != nil || id != "a1" {
						t.Fatal(id, err)
					}
					if err := s.db.QueryRowContext(ctx, `SELECT attempt_id FROM digest_priorities JOIN request_attempts USING(request_id)
						WHERE request_id='r2' AND requested='urgent' AND effective='urgent' AND eligible_ms=2000`).Scan(&id); err != nil || id != "a2" {
						t.Fatal(id, err)
					}
					call(s, "history", "first definition")
					call(s, "history", "second definition")
					call(s, "evaluate", `"reason":"duplicate"`)
				}
				if got := roomFixtureCursor(t, s); got != before {
					t.Fatalf("cursor %d -> %d", before, got)
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDigestMigrationAtomicCreationAndAdoption(t *testing.T) {
	ctx := t.Context()
	conn := predecessor(t, 107)
	// Fail after CREATE, at the last step of 108. No Digest object may leak.
	execMigrationTest(t, conn, `CREATE TRIGGER refuse_108 BEFORE INSERT ON _migrations
		WHEN NEW.version=108 BEGIN SELECT RAISE(ABORT,'refuse ledger entry'); END`)
	before := storeImage(t, conn)
	if err := migrateThrough(ctx, conn, 108); err == nil || !strings.Contains(err.Error(), "refuse ledger entry") {
		t.Fatalf("expected ledger refusal, got %v", err)
	}
	if !slices.Equal(before, storeImage(t, conn)) {
		t.Fatal("failed ledger insertion left Digest objects")
	}
	execMigrationTest(t, conn, "DROP TRIGGER refuse_108")
	execMigrationTest(t, conn, legacyDigestSQL(t))
	read := func(query string) int64 {
		t.Helper()
		var n int64
		if err := conn.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const cursor = "SELECT value FROM change_cursor WHERE id=1"
	schema, changes := read("PRAGMA schema_version"), read("SELECT total_changes()")
	if err := migrateThrough(ctx, conn, 108); err != nil {
		t.Fatal(err)
	}
	if read("PRAGMA schema_version") != schema || read("SELECT total_changes()") != changes+1 || read("SELECT MAX(version) FROM _migrations") != 108 {
		t.Fatal("adoption must only insert the ledger row")
	}
	start := read(cursor)
	execMigrationTest(t, conn, `INSERT INTO digest_rule_revisions VALUES('team','rule',1,'actor',10,'initial','set','','{}');
		INSERT INTO digest_rule_events VALUES('team','rule',1,'seat','event',11,'miss','{}');
		UPDATE digest_rule_events SET outcome='miss';
		UPDATE digest_rule_events SET outcome='warn';
		DELETE FROM digest_rule_events;
		DELETE FROM digest_rule_revisions;`)
	if got := read(cursor) - start; got != 5 {
		t.Fatalf("cursor advanced by %d, want five real changes", got)
	}
}

func TestDigestMigrationRejectsIncompatibleStore(t *testing.T) {
	for _, tc := range []struct {
		version int
		change  string
	}{
		{103, "DROP TABLE digest_rule_events"},
		{107, "DROP INDEX digest_rule_events_window"},
		{107, "ALTER TABLE digest_priorities ADD COLUMN draft TEXT"},
		{107, "CREATE INDEX extra ON digest_rule_events(outcome)"},
		{107, "DROP TRIGGER digest_rule_events_advances_change_cursor_on_insert; CREATE TRIGGER digest_rule_events_advances_change_cursor_on_insert AFTER INSERT ON digest_rule_events BEGIN SELECT 1; END"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			ctx := t.Context()
			conn := predecessor(t, tc.version)
			execMigrationTest(t, conn, legacyDigestSQL(t))
			execMigrationTest(t, conn, tc.change)
			before := storeImage(t, conn)
			err := migrateThrough(ctx, conn, 108)
			var failure *MigrationError
			if !errors.As(err, &failure) || failure.Version != 108 || !IsIncompatibleSchema(err) {
				t.Fatalf("expected incompatible migration 108, got %v", err)
			}
			if !slices.Equal(before, storeImage(t, conn)) {
				t.Fatal("failed migration changed schema, ledger or stored rows")
			}
		})
	}
}

func TestHookFlusherRequiresCurrentSchema(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	seedCurrentStorage(t, root)

	flusher, err := OpenHookFlusher(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := flusher.Close(); err != nil {
		t.Fatal(err)
	}

	root = previousSchemaRoot(t)
	before, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	if flusher, err := OpenHookFlusher(ctx, root); flusher != nil || err == nil || !strings.Contains(err.Error(), "requires schema version 119, found 118") {
		if flusher != nil {
			_ = flusher.Close()
		}
		t.Fatalf("legacy flusher = %v, %v", flusher, err)
	}
	assertFootprintFile(t, root.Database, before)
}

func TestConcurrentFreshOpen(t *testing.T) {
	root := testRoot(t)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			store, err := Open(t.Context(), root)
			if err == nil {
				err = store.Close()
			}
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var count int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM _migrations").Scan(&count); err != nil || count != SchemaVersion {
		t.Fatalf("migration count = %d, %v", count, err)
	}
}

// Native storage/errors.rs maps both SQLite BUSY and LOCKED to Busy.
func TestIsBusyRecognizesRawSQLiteAndWrappedErrors(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "contention.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE TABLE sample(n); INSERT INTO sample VALUES (1), (2)"); err != nil {
		t.Fatal(err)
	}
	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer holder.ExecContext(ctx, "ROLLBACK")
	_, busy := db.ExecContext(ctx, "INSERT INTO sample VALUES (3)")
	rows, err := holder.QueryContext(ctx, "SELECT n FROM sample")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("active SQLite statement has no row: %v", rows.Err())
	}
	_, locked := holder.ExecContext(ctx, "DROP TABLE sample")
	_, unrelated := holder.ExecContext(ctx, "SELECT * FROM missing_table")

	for _, tc := range []struct {
		err  error
		code int
		want bool
	}{
		{err: busy, code: sqlite3.SQLITE_BUSY, want: true},
		{err: locked, code: sqlite3.SQLITE_LOCKED, want: true},
		{err: unrelated, code: sqlite3.SQLITE_ERROR},
	} {
		var raw *sqlite.Error
		if !errors.As(tc.err, &raw) || raw.Code()&0xff != tc.code {
			t.Fatalf("raw SQLite result = %v, want code %d", tc.err, tc.code)
		}
		if got := IsBusy(tc.err); got != tc.want {
			t.Errorf("IsBusy(SQLite code %d) = %t, want %t", tc.code, got, tc.want)
		}
	}
	if !IsBusy(fmt.Errorf("open: %w", &BusyError{cause: context.DeadlineExceeded})) ||
		IsBusy(context.DeadlineExceeded) || IsBusy(errors.New("database is locked")) || IsBusy(nil) {
		t.Fatal("IsBusy did not distinguish a wrapped BusyError from unrelated errors")
	}
}

func TestOpenStalledMigrationReturnsTypedBusy(t *testing.T) {
	root := testRoot(t)
	ctx := t.Context()
	if err := os.MkdirAll(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := configureWAL(ctx, conn); err != nil {
		t.Fatal(err)
	}
	if err := migrateThrough(ctx, conn, 1); err != nil {
		t.Fatal(err)
	}
	holder, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()

	wait, cancel := context.WithTimeout(ctx, 2*busyTimeout)
	defer cancel()
	started := time.Now()
	store, err := Open(wait, root)
	var busy *BusyError
	if store != nil {
		_ = store.Close()
		t.Fatal("open passed a stalled migration writer")
	}
	if !errors.As(err, &busy) || !busy.Retryable() || !isBusy(busy.Unwrap()) ||
		!strings.Contains(busy.Unwrap().Error(), "initialize migration history") {
		t.Fatalf("stalled migration error = %T %v", err, err)
	}
	if elapsed := time.Since(started); elapsed < busyTimeout || elapsed >= 2*busyTimeout {
		t.Fatalf("migration wait = %v, want at least %v and below %v", elapsed, busyTimeout, 2*busyTimeout)
	}
	if err := holder.Rollback(); err != nil {
		t.Fatal(err)
	}
	if version, err := recordedThrough(ctx, conn); err != nil || version != 1 {
		t.Fatalf("stalled opener changed the history: %d, %v", version, err)
	}
}

func TestMigrateSchema101Through105PreservesRequestsAndCursor(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 101)
	ctx := t.Context()
	execMigrationTest(t, conn, `INSERT INTO request_attempts(
		attempt_id,request_id,route_kind,recipient_identity_id,wait_active,status,
		inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
		message_text,message_bytes,message_expires_at_ms
	) VALUES ('a1','r1','inbox','agent',0,'queued',0,0,1000,3601000,604801000,'typed text',10,604801000),
		('a2','r2','inbox','agent',0,'queued',0,0,1000,3601000,604801000,'other text',10,604801000)`)
	execMigrationTest(t, conn, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES('r1',2000,'pending')`)
	if err := migrateThrough(ctx, conn, 103); err != nil {
		t.Fatal(err)
	}
	wantInt := func(query string, want int64) {
		t.Helper()
		var got int64
		if err := conn.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %d (%v), want %d", query, got, err, want)
		}
	}
	wantInt(`SELECT count(*) FROM request_passthrough WHERE request_id='r1'
		AND delivered_at_ms=2000 AND state='pending'
		AND prompt_text IS NULL AND records_reply=0 AND reply_refusal IS NULL`, 1)
	wantInt(`SELECT count(*) FROM pragma_index_list('terminal_sends')
		WHERE (name='terminal_sends_open' AND partial=1) OR (name='terminal_sends_sender' AND partial=0)`, 2)
	wantInt("SELECT COUNT(*) FROM pragma_foreign_key_check", 0)

	const capture = "UPDATE request_passthrough SET "
	insertSend := `INSERT INTO terminal_sends(request_id,terminal_id,member_identity_id,sender_identity_id,
		line,created_at_ms,expires_at_ms,state) VALUES ('r2','term_00000000000000000000000000000000',
		'11111111-1111-4111-8111-111111111111','22222222-2222-4222-8222-222222222222',?,2100,2200,'pending')`
	cursor := func() int64 {
		t.Helper()
		var value int64
		if err := conn.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	beforeUpgrade := cursor()
	if err := migrateThrough(ctx, conn, 105); err != nil {
		t.Fatal(err)
	}
	wantInt("SELECT value FROM change_cursor WHERE id=1", beforeUpgrade)
	wantInt("SELECT COUNT(*) FROM kept_messages", 0)
	wantInt(`SELECT COUNT(*) FROM request_attempts WHERE retention_expires_at_ms=604801000
 AND message_expires_at_ms=604801000 AND message_bytes=10
 AND ((request_id='r1' AND message_text='typed text') OR (request_id='r2' AND message_text='other text'))`, 2)
	refused := func(statement string, args ...any) {
		t.Helper()
		before := cursor()
		_, err := conn.ExecContext(ctx, statement, args...)
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlite3.SQLITE_CONSTRAINT {
			t.Fatalf("expected constraint refusal for %s: %v", statement, err)
		}
		if after := cursor(); after != before {
			t.Fatalf("refusal advanced change cursor from %d to %d", before, after)
		}
	}
	refused(capture + "records_reply=1")
	refused(capture + "prompt_text=''")
	refused(capture + "reply_refusal='closed'")
	refused(insertSend, strings.Repeat("é", 2049))
	change := func(delta int64, statement string, args ...any) {
		t.Helper()
		before := cursor()
		execMigrationTest(t, conn, statement, args...)
		if after := cursor(); after != before+delta {
			t.Fatalf("%s advanced change cursor by %d, want %d", statement, after-before, delta)
		}
	}
	change(1, capture+"prompt_text='exact typed prompt'")
	change(1, capture+"records_reply=1")
	change(1, capture+"reply_refusal='closed'")
	change(0, capture+"reply_refusal='closed'")
	refused(capture + "reply_refusal='unknown'")
	change(1, insertSend, strings.Repeat("é", 2048))
	refused("UPDATE terminal_sends SET state='typed' WHERE request_id='r2'")
	change(1, "UPDATE terminal_sends SET state='allowed',answered_via='board' WHERE request_id='r2'")
	change(0, "UPDATE terminal_sends SET state=state,answered_via=answered_via WHERE request_id='r2'")
	change(1, "DELETE FROM terminal_sends WHERE request_id='r2'")
	change(1, insertSend, "type this")
	execMigrationTest(t, conn, "DELETE FROM request_attempts WHERE request_id IN ('r1','r2')")
	wantInt("SELECT count(*) FROM request_passthrough", 0)
	wantInt("SELECT count(*) FROM terminal_sends", 0)
}

func TestRetentionMigrationBackfillsHistoricalRows(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 5)
	execMigrationTest(t, conn, `INSERT INTO request_attempts (
		attempt_id, request_id, server_id, socket_path, server_pid, server_start_time,
		pane_id, pane_pid, wait_active, status, inject_preamble, cadence_reserved,
		prepared_at_ms, settled_at_ms, expires_at_ms
	) VALUES ('attempt', 'request', 'server', '/tmp/fixture', 1, 'start', '%1', 2,
		0, 'sent', 0, 0, 10, 20, 30)`)
	execMigrationTest(t, conn, `INSERT INTO request_responses (
		request_id, attempt_id, server_id, socket_path, server_pid, server_start_time, pane_id,
		pane_pid, body, body_bytes, submitted_at_ms
	) VALUES ('request', 'attempt', 'server', '/tmp/fixture', 1, 'start', '%1', 2, 'body', 4, ?)`, core.MaxJSSafeInteger-1)

	if err := migrateThrough(t.Context(), conn, 6); err != nil {
		t.Fatal(err)
	}
	var attempt, response uint64
	err := conn.QueryRowContext(t.Context(), `SELECT retention_expires_at_ms, response_expires_at_ms
		FROM request_attempts JOIN request_responses USING (request_id)`).Scan(&attempt, &response)
	if err != nil || attempt != core.MaxJSSafeInteger || response != core.MaxJSSafeInteger {
		t.Fatalf("backfilled horizons = %d and %d, %v", attempt, response, err)
	}
}

func TestMigrationRefusesCustomRebuildSource(t *testing.T) {
	parallelStorageFixture(t)
	conn := predecessor(t, 40)
	execMigrationTest(t, conn, "CREATE INDEX custom_binding_index ON bindings (pane_id)")
	if err := migrateThrough(t.Context(), conn, 41); err == nil || !strings.Contains(err.Error(), "schema-40 definitions") {
		t.Fatalf("custom source was not refused: %v", err)
	}
	if got, err := recordedThrough(t.Context(), conn); err != nil || got != 40 {
		t.Fatalf("history advanced on failure: %d, %v", got, err)
	}
	var index, foreignKeys int
	if err := conn.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sqlite_schema WHERE name = 'custom_binding_index'").Scan(&index); err != nil || index != 1 {
		t.Fatalf("custom index was lost: %d, %v", index, err)
	}
	if err := conn.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil || foreignKeys != 1 {
		t.Fatalf("foreign keys were not restored: %d, %v", foreignKeys, err)
	}
}

func TestIncompatibleMigrationHistoryIsRefused(t *testing.T) {
	parallelStorageFixture(t)
	for _, tc := range []struct {
		name      string
		statement string
		want      string
		from      int
	}{
		{"missing version", "DELETE FROM _migrations WHERE version = 1", "not contiguous", 2},
		{"renamed version", "UPDATE _migrations SET name = 'different' WHERE version = 1", "has changed", 1},
		{"unknown version", "INSERT INTO _migrations SELECT MAX(version)+1, 'future', 'now' FROM _migrations", "newer than supported", SchemaVersion},
		{"extra history column", "ALTER TABLE _migrations ADD COLUMN custom TEXT", "does not match", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := predecessor(t, tc.from)
			execMigrationTest(t, conn, tc.statement)
			if err := migrateThrough(t.Context(), conn, SchemaVersion); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("migrateThrough error = %v, want %q", err, tc.want)
			}
		})
	}
}

func predecessor(t *testing.T, version int) *sql.Conn {
	t.Helper()
	if version == SchemaVersion {
		// Validation cases that start at the current version do not need
		// to exercise the preceding migrations again.
		return seededCurrentMigrationConnection(t)
	}
	db, err := sql.Open("sqlite", "file::memory:?_txlock=immediate&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := migrateThrough(t.Context(), conn, version); err != nil {
		t.Fatal(err)
	}
	return conn
}

func seededCurrentMigrationConnection(t *testing.T) *sql.Conn {
	t.Helper()
	root := testRoot(t)
	seedCurrentStorage(t, root)
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func execMigrationTest(t *testing.T, conn *sql.Conn, statement string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

// Maps native application_schema_observation_does_not_create_or_guess_missing_history.
func TestReadApplicationSchemaDoesNotProvisionOrGuess(t *testing.T) {
	root := testRoot(t)
	if version, err := ReadApplicationSchema(t.Context(), root); version != 0 || !errors.Is(err, errUnknownApplicationSchema) {
		t.Fatalf("missing database schema = %d, %v", version, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("schema observation provisioned the home: %v", err)
	}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version=99; CREATE TABLE sentinel(value); INSERT INTO sentinel VALUES ('retained')"); err != nil {
		t.Fatal(err)
	}
	if version, err := ReadApplicationSchema(t.Context(), root); version != 0 || err == nil {
		t.Fatalf("unrecorded user_version became schema = %d, %v", version, err)
	}
	var value string
	if err := db.QueryRowContext(t.Context(), "SELECT value FROM sentinel").Scan(&value); err != nil || value != "retained" {
		t.Fatalf("schema observation changed sentinel: %q, %v", value, err)
	}
	var migrations int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sqlite_schema WHERE name='_migrations'").Scan(&migrations); err != nil || migrations != 0 {
		t.Fatalf("schema observation created migration history: %d, %v", migrations, err)
	}
}

// Maps native WAL/future lineage and malformed-history observations.
func TestReadApplicationSchemaObservesFutureWALWithoutMigration(t *testing.T) {
	root := testRoot(t)
	seedCurrentStorage(t, root)
	read := func(on home.Root, want uint32) {
		t.Helper()
		if got, err := ReadApplicationSchema(t.Context(), on); got != want || err != nil {
			t.Fatalf("application schema = %d, %v (want %d)", got, err, want)
		}
	}
	read(root, uint32(SchemaVersion))
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(root.Database + suffix); !os.IsNotExist(err) {
			t.Fatalf("schema observation created a sidecar %s: %v", suffix, err)
		}
	}
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	execMigrationTest(t, conn, "PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
	future := uint32(SchemaVersion + 1)
	execMigrationTest(t, conn, "INSERT INTO _migrations VALUES (?, 'future', 'now')", future)
	disk, err := os.ReadFile(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	read(root, future)
	assertFootprintFile(t, root.Database, disk)
	assertFootprintFile(t, root.Database+"-wal", wal)

	unindexed := testRoot(t)
	writeFootprintFixture(t, unindexed.Dir, filepath.Base(unindexed.Database), string(disk))
	writeFootprintFixture(t, unindexed.Dir, filepath.Base(unindexed.Database)+"-wal", string(wal))
	read(unindexed, future)
	assertFootprintFile(t, unindexed.Database, disk)
	assertFootprintFile(t, unindexed.Database+"-wal", wal)
	if _, err := os.Lstat(unindexed.Database + "-shm"); !os.IsNotExist(err) {
		t.Fatalf("schema observation created SHM: %v", err)
	}

	execMigrationTest(t, conn, "DELETE FROM _migrations WHERE version=?", future)
	execMigrationTest(t, conn, "INSERT INTO _migrations VALUES (?, 'gap', 'now')", future+1)
	if got, err := ReadApplicationSchema(t.Context(), root); got != 0 || !errors.Is(err, errUnknownApplicationSchema) {
		t.Fatalf("gapped history = %d, %v", got, err)
	}
	execMigrationTest(t, conn, "DELETE FROM _migrations WHERE version=?", future+1)
	execMigrationTest(t, conn, "UPDATE _migrations SET name='unverified' WHERE version=1")
	if got, err := ReadApplicationSchema(t.Context(), root); got != 0 || err == nil || !strings.Contains(err.Error(), "has changed") {
		t.Fatalf("renamed migration = %d, %v", got, err)
	}
}

func TestApplicationSchemaSnapshotSurvivesWALAdvance(t *testing.T) {
	root := testRoot(t)
	seedCurrentStorage(t, root)
	db, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	execMigrationTest(t, writer, "PRAGMA wal_autocheckpoint=0; PRAGMA user_version=1")
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(root.Database + suffix); err != nil {
			t.Fatal(err)
		}
	}

	err = withReadOnlyDatabase(t.Context(), root, "application schema", 100, func(r records) error {
		for i := range 2 {
			got, err := observedApplicationSchema(t.Context(), r.tx)
			if got != uint32(SchemaVersion) || err != nil {
				t.Fatalf("read %d: snapshot = %d, %v, want %d", i, got, err, SchemaVersion)
			}
			if i == 0 {
				execMigrationTest(t, writer, "INSERT INTO _migrations VALUES (?, 'future', 'now')", SchemaVersion+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("indexed snapshot after a concurrent WAL advance: %v", err)
	}
	if got, err := ReadApplicationSchema(t.Context(), root); got != uint32(SchemaVersion+1) || err != nil {
		t.Fatalf("new preview snapshot = %d, %v", got, err)
	}
}

// separateSQLiteStores are the SQLite databases other than the tmt database
// whose schema Go sources define, by exact source path: each names its
// database and the test that checks that schema. No pattern exemptions.
var separateSQLiteStores = map[string]string{
	"go/internal/adapters/storage/spacestore/agent_pages.go": "Colab space.db, optional marks of the agent sync; spacestore.TestAgentPagesTakeNoSchemaStep",
	"go/internal/adapters/storage/spacestore/schema.go":      "Colab space.db; spacestore.TestColabSchemaMatchesNativeMigrationHistory",
	"go/internal/adapters/storage/spacestore/schema.sql":     "Colab space.db; spacestore.TestColabSchemaMatchesNativeMigrationHistory",
	"go/internal/adapters/storage/spacestore/page_view.go":   "Colab space.db, optional derived table; spacestore.TestPageViewsTakeNoSchemaStep",
	"go/internal/adapters/storage/spacestore/page_view.sql":  "Colab space.db, optional derived table; spacestore.TestPageViewsTakeNoSchemaStep",
	"go/internal/adapters/storage/digesthistory/history.go":  "Digest's digest/history/history.sqlite; digesthistory.TestCompiledHistorySchemaMatchesNative",
	"go/internal/adapters/storage/digesthistory/schema.sql":  "Digest's digest/history/history.sqlite; digesthistory.TestCompiledHistorySchemaMatchesNative",
	"go/internal/adapters/storage/digesthistory/timers.go":   "Digest's digest/history/history.sqlite, timer claims; digesthistory.TestTimerClaimKey",
	"go/internal/extstate/store.go":                          "an extension state store's own tables; extstate.TestStoreMigratesWritesAndReadsLikeTheNativeStore",
	"go/internal/ops/state.go":                               "tmt-ops ops.db; ops.TestStateMigrationSQLMatchesNative",

	"go/internal/adapters/storage/spacestore/pagestore/guests.go":    "Colab pages.db, only on a hub; pagestore.TestOnlyAHubHasGrants",
	"go/internal/adapters/storage/spacestore/pagestore/addresses.go": "Colab pages.db, only in a share service; pagestore.TestOnlyAShareServiceHasAddresses",
	"go/internal/adapters/storage/spacestore/pagestore/files.go":     "Colab boards.db, the pictures on whiteboards; pagestore.TestOnlyTheBoardsHaveFiles",
	"go/internal/adapters/storage/spacestore/pagestore/kept.go":      "Colab boards.db, only once a page keeps a whiteboard; pagestore.TestAMarkTakesNoNewVersion",
	"go/internal/adapters/storage/spacestore/pagestore/standing.go":  "Colab pages.db, only in a share service; pagestore.TestOnlyAShareServiceHasAddresses",
	"go/internal/adapters/storage/spacestore/pagestore/comments.go":  "Colab pages.db, only in a share service; pagestore.TestOnlyAShareServiceHasAddresses",
	"go/internal/adapters/storage/spacestore/page_usage.go":          "Colab space.db, optional derived table; spacestore.TestCountersFollowEveryRow",
	"go/internal/adapters/storage/spacestore/page_usage.sql":         "Colab space.db, optional derived table; spacestore.TestCountersFollowEveryRow",
	"go/internal/adapters/storage/spacestore/topic_pages.go":         "Colab space.db, optional derived table; spacestore.TestTopicPagesTakeNoSchemaStep",
	"go/internal/adapters/storage/spacestore/unwritten.go":           "Colab space.db, a list that exists only with the page store; page.TestTypedTextIsWrittenBackBeforeAnyoneReadsThePage",
	"go/internal/adapters/storage/spacestore/pagestore/schema.sql":   "Colab pages.db, a store of its own with its own version; pagestore.TestAVersionMeansItsTables",
	"go/internal/adapters/storage/spacestore/pagestore/store.go":     "Colab pages.db, a store of its own with its own version; pagestore.TestAVersionMeansItsTables",

	"go/internal/adapters/storage/spacestore/objectstore/schema.sql": "Colab page Durable Object SQLite; objectstore.TestPageObjectSchema",
	"go/internal/adapters/storage/spacestore/objectstore/store.go":   "Colab page Durable Object SQLite; objectstore.TestPageObjectSchema",

	"go/internal/adapters/storage/remotestore/migrations.go": "Remote remote.db; remotestore.TestRemoteMigrationSQLMatchesNative",
	"go/internal/adapters/remote/objects/ledger.go":          "Remote objects.db; objects.TestRustWrittenReopen",
}

func TestCompiledSchemaCoversGoMigrationSources(t *testing.T) {
	const storagePath = "go/internal/adapters/storage/"
	repo, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	sources, err := CompiledSchemaSources()
	if err != nil {
		t.Fatal(err)
	}
	included := make(map[string]string, len(sources))
	var previous string
	for _, source := range sources {
		if source.Path <= previous {
			t.Fatalf("duplicate or unordered schema source %s", source.Path)
		}
		previous = source.Path
		included[source.Path] = source.SHA256
		body, err := os.ReadFile(filepath.Join(repo, source.Path))
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("%x", sha256.Sum256(body)); source.SHA256 != want {
			t.Errorf("%s digest = %s, want %s", source.Path, source.SHA256, want)
		}
	}

	want := make(map[string]bool)
	for _, owner := range []string{
		"schema.go", "migration_names.go", "migrations.go", "migration_baseline.go", "migration_rebuilds.go",
		"hook_queue_schema.go", "hook_queue_bootstrap.go", "baseline/core.sql",
	} {
		want[storagePath+owner] = true
	}

	// Lifecycle TEMP objects and the health probe's transient FTS5 probe
	// are local to a connection. Neither defines persisted database schema.
	ddl := regexp.MustCompile("(?im)(?:^|[;\n])[\t ]*(?:CREATE[\t ]+(?:(?:UNIQUE|VIRTUAL)[\t ]+)?|(?:ALTER|DROP)[\t ]+)(?:TABLE|INDEX|TRIGGER|VIEW)\\b")
	embedSQL := regexp.MustCompile("\\b(?:schema[/\\s]|[^\\s]+\\.sql(?:\\s|$))")
	err = filepath.WalkDir(filepath.Join(repo, "go"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(repo, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		switch {
		case strings.HasSuffix(path, ".sql"):
			want[relative] = true
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, group := range file.Comments {
				for _, comment := range group.List {
					if directive, ok := strings.CutPrefix(comment.Text, "//go:embed "); ok && embedSQL.MatchString(directive) {
						want[relative] = true
					}
				}
			}
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				body, _ := strconv.Unquote(literal.Value)
				if relative == storagePath+"probe.go" && body == "CREATE VIRTUAL TABLE temp._tmt_fts5_check USING fts5(content); DROP TABLE temp._tmt_fts5_check;" {
					return true
				}
				if ddl.MatchString(body) {
					want[relative] = true
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path := range separateSQLiteStores {
		if !want[path] {
			t.Errorf("separate SQLite store %s defines no schema here; remove its entry", path)
		}
	}
	for path := range want {
		if _, separate := separateSQLiteStores[path]; separate {
			continue
		}
		if _, ok := included[path]; !ok {
			t.Errorf("schema source missing from the compiled export: %s", path)
		}
	}
	for path := range included {
		if !want[path] || !(strings.HasPrefix(path, storagePath+"schema/") || path == storagePath+"baseline/core.sql" || filepath.Ext(path) == ".go") {
			t.Errorf("unexpected compiled schema source: %s", path)
		}
	}
}

func TestBoundedReadRestoresWriterBusyTimeout(t *testing.T) {
	store, err := Open(t.Context(), testRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	refused := errors.New("read refused")
	for _, result := range []error{nil, refused} {
		err := store.transact(ctx, true, func(r records) error {
			var ms int64
			if err := r.one("PRAGMA busy_timeout").Scan(&ms); err != nil {
				return err
			}
			if ms <= 0 || ms > 1000 {
				t.Fatalf("read busy timeout = %d ms", ms)
			}
			return result
		})
		if err != result {
			t.Fatalf("read = %v, want %v", err, result)
		}
		if err := store.transact(t.Context(), false, func(r records) error {
			var ms int64
			if err := r.one("PRAGMA busy_timeout").Scan(&ms); err != nil {
				return err
			}
			if ms != busyTimeout.Milliseconds() {
				t.Fatalf("writer inherited %d ms", ms)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// A restore may be the first command after an upgrade (#8844).
func TestUpgradeLetsAReaderOfThisVersionReadAnOlderStore(t *testing.T) {
	parallelStorageFixture(t)
	read := func(root home.Root) error {
		_, err := ReadWorkspacePreview(t.Context(), root, []core.IdentityID{"member"})
		return err
	}
	root := previousSchemaRoot(t)
	if err := read(root); err == nil {
		t.Fatal("the older store was readable already, so this proves nothing")
	}
	if err := Upgrade(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := read(root); err != nil {
		t.Fatalf("after the upgrade: %v", err)
	}
	missing := testRoot(t)
	if err := Upgrade(t.Context(), missing); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missing.Database); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing store was created: %v", err)
	}
}
