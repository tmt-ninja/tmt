package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestConsumptionChangesAdmissionMatchesNativeBounds(t *testing.T) {
	const now = 1793000000000
	for _, raw := range []string{
		`{}`, `{"since":null}`, `{"since":9007199254740992}`, `{"since":-1}`,
		`{"since":0,"windowsMs":null}`, `{"since":0,"maxBuckets":null}`,
		`{"since":0,"windowsMs":[5000,5000]}`, `{"since":0,"windowsMs":[5010]}`,
		`{"since":0,"windowsMs":[5000,10000,15000,20000]}`, `{"since":0,"maxBuckets":721}`,
		`{"since":0,"windowsMs":[3600000,3900000],"maxBuckets":720}`,
		`{"since":0,"unknown":true}`,
	} {
		if _, _, ok := decodeConsumptionChanges([]byte(raw), now); ok {
			t.Fatalf("admitted %s", raw)
		}
	}
	_, query, ok := decodeConsumptionChanges([]byte(`{"since":0,"windowsMs":[]}`), now)
	if !ok || query.MaxBuckets != 120 || len(query.WindowsMs) != 0 {
		t.Fatalf("zero-window native request = %+v, %t", query, ok)
	}
}

func TestConsumptionChangesMatchesNativeCursorAndResumeProjection(t *testing.T) {
	world := t.TempDir()
	goDir, nativeDir := filepath.Join(world, "go"), filepath.Join(world, "native")
	root := home.Root{Dir: goDir, Database: filepath.Join(goDir, home.DatabaseName)}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	first := core.IdentityID("60000000-0000-4000-8000-000000000012")
	second := core.IdentityID("60000000-0000-4000-8000-000000000011")
	owners := []core.Identity{{ID: first, Name: "First", CanonicalName: "first", Lifetime: core.LifetimeSaved},
		{ID: second, Name: "Second", CanonicalName: "second", Lifetime: core.LifetimeSaved}}
	writeErr := store.Write(t.Context(), func(tx ports.StoreTx) error {
		for _, identity := range owners {
			if err := tx.Identities().Insert(identity, 1000); err != nil {
				return err
			}
		}
		return nil
	})
	if err := errors.Join(writeErr, store.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	const providerSession = "ed3e0815-19b0-468f-897d-c4217150d2df"
	for i, identity := range owners {
		state := fmt.Sprintf(`{"usage":{"tokens":%d,"windowTokens":128,"observedAtMs":1000}}`, 100+i)
		_, err := db.Exec(`INSERT INTO identity_session_preferences
			(identity_id, preferred_harness, remembered_harness, runtime_mode, provider_session_id,
			driver_state_version, driver_state) VALUES (?, 'codex', 'codex', 'embedded', ?, 2, ?)`, identity.ID, providerSession, state)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO bindings
			(id, identity_id, transport, pane_id, server_id, socket_path, server_pid, server_start_time,
			pane_pid, bound_at, last_verified_at) VALUES (?, ?, 'tmux', ?, 'fixture', ?, 10, 'start', 11,
			'1970-01-01T00:00:01.000Z', '1970-01-01T00:00:01.000Z')`,
			identity.ID, identity.ID, fmt.Sprintf("%%%d", i+1), filepath.Join(world, "unused.sock"))
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO consumption_sources (identity_id, binding_id, driver, session)
			VALUES (?, ?, 'codex', ?)`, identity.ID, identity.ID, providerSession)
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	var cursor uint64
	err = db.QueryRow("SELECT value FROM usage_cursor WHERE id=1").Scan(&cursor)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native != "" {
		if err := os.Mkdir(nativeDir, 0700); err != nil {
			t.Fatal(err)
		}
		fixture, err := os.ReadFile(root.Database)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nativeDir, "tmt.db"), fixture, 0600); err != nil {
			t.Fatal(err)
		}
	}

	session := requestSession{root: root}
	defer func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	}()
	run := func(input string, expectNative bool) map[string]any {
		t.Helper()
		envelope := []byte(`{"version":1,"operation":"consumption.changes","input":` + input + "}")
		response, err := session.respond(envelope)
		var value map[string]any
		if decode := json.Unmarshal(response.Body, &value); response.Status != 0 || err != nil || decode != nil {
			t.Fatalf("changes %s: %s (%v, %v)", input, response.Body, err, decode)
		}
		if native != "" && expectNative {
			result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{Path: native, Args: []string{"api"}, Stdin: envelope,
				Env: append(tmuxtest.GuardEnv(), "HOME="+world, "TMT_HOME="+nativeDir, "PATH=/usr/bin:/bin",
					"XDG_CONFIG_HOME="+filepath.Join(world, "config")),
				Timeout: 5 * time.Second, MaxOut: 64 << 10})
			var expected map[string]any
			if decode := json.Unmarshal(result.Stdout, &expected); err != nil || result.ExitCode != 0 || decode != nil ||
				!reflect.DeepEqual(expected, value) {
				t.Fatalf("native changes mismatch\nGo: %s\nRust: %s (%v, %v)", response.Body, result.Stdout, err, decode)
			}
		}
		return value
	}
	if cursor < 2 {
		t.Fatalf("fixture did not stamp both changes: %d", cursor)
	}
	report := run(fmt.Sprintf(`{"since":%d}`, cursor-2), true)
	if report["reset"] != false || report["usage"] != float64(cursor) {
		t.Fatalf("current cursor = %v", report)
	}
	rows, _ := report["identities"].([]any)
	if len(rows) != 2 {
		t.Fatalf("wrong changed set %v", rows)
	}
	for i, raw := range rows {
		row, ok := raw.(map[string]any)
		usage, _ := row["usage"].(map[string]any)
		if !ok || row["identityId"] != string(owners[i].ID) || row["consumption"] != nil ||
			usage["tokens"] != float64(100+i) || usage["windowTokens"] != float64(128) {
			t.Fatalf("row %d = %+v", i, row)
		}
	}
	reset := run(fmt.Sprintf(`{"since":%d}`, cursor+1), true)
	if reset["reset"] != true || !reflect.DeepEqual(reset["identities"], []any{}) {
		t.Fatalf("future cursor = %+v", reset)
	}
	history := run(fmt.Sprintf(`{"since":%d,"windowsMs":[5000]}`, cursor-1), false)
	historyRows, _ := history["identities"].([]any)
	if len(historyRows) != 1 {
		t.Fatalf("optional history member set = %+v", history)
	}
	row, _ := historyRows[0].(map[string]any)
	entry, _ := row["history"].(map[string]any)
	if row["identityId"] != string(second) || entry["id"] != string(second) || entry["found"] != true {
		t.Fatalf("optional history = %+v", row)
	}
}
