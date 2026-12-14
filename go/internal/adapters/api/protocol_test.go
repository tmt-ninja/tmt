package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestDecodeGuardsVersionAndAttribution(t *testing.T) {
	for _, tc := range []struct {
		name, input, code string
	}{
		{"read", `{"version":1,"operation":"capabilities","input":{}}`, ""},
		{"identified write", `{"version":1,"operation":"dispatch.create","input":{},"identity":"Worker"}`, ""},
		{"anonymous write", `{"version":1,"operation":"requests.ack","input":{},"originator":"anonymous"}`, ""},
		{"unsupported", `{"version":0,"operation":"capabilities","input":{}}`, "API_VERSION_UNSUPPORTED"},
		{"missing version", `{"operation":"capabilities","input":{}}`, "API_INPUT_INVALID"},
		{"missing input", `{"version":1,"operation":"capabilities"}`, "API_INPUT_INVALID"},
		{"unknown field", `{"version":1,"operation":"capabilities","input":{},"extra":false}`, "API_INPUT_INVALID"},
		{"wrong case", `{"Version":1,"operation":"capabilities","input":{}}`, "API_INPUT_INVALID"},
		{"duplicate version", `{"version":1,"version":1,"operation":"capabilities","input":{}}`, "API_INPUT_INVALID"},
		{"both originators", `{"version":1,"operation":"dispatch.create","input":{},"originator":"anonymous","identity":"Worker"}`, "API_INPUT_INVALID"},
		{"no originator", `{"version":1,"operation":"dispatch.create","input":{}}`, "API_INPUT_INVALID"},
		{"blank identity", `{"version":1,"operation":"dispatch.create","input":{},"identity":" "}`, "API_INPUT_INVALID"},
		{"read with originator", `{"version":1,"operation":"storage.root","input":{},"identity":"Worker"}`, "API_INPUT_INVALID"},
		{"trailing document", `{"version":1,"operation":"capabilities","input":{}} {}`, "API_INPUT_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, fault := Decode([]byte(tc.input))
			if tc.code == "" {
				if fault != nil || request.Operation == "" || len(request.Input) == 0 {
					t.Fatalf("decode = %+v, %v", request, fault)
				}
				return
			}
			if fault == nil || fault.Code != tc.code {
				t.Fatalf("decode fault = %+v, want %s", fault, tc.code)
			}
		})
	}
}

func TestServerDiscoveryAndVersionFaultCreateNoState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "go-home")
	server := Server{Root: home.Root{Dir: root}}
	input, _ := sessionFiles(t, []byte(`{"version":2,"operation":"capabilities","input":{}}`))
	var output bytes.Buffer
	status, err := server.ServeOnce(input, &output)
	var fault struct {
		Error struct {
			Code, Message string
			Supported     versionRange
		}
	}
	if err != nil || status != 1 || json.Unmarshal(output.Bytes(), &fault) != nil ||
		fault.Error.Code != "API_VERSION_UNSUPPORTED" || fault.Error.Supported != supported {
		t.Fatalf("unsupported = %d, %v, %s", status, err, output.String())
	}
	input, responses := sessionFiles(t, []byte(
		"{bad}\n"+
			`{"version":1,"operation":"capabilities","input":{}}`+"\n"+
			`{"version":1,"operation":"storage.root","input":{}}`+"\n"+
			`{"version":1,"operation":"tick.status","input":{}}`+"\n"))
	status, err = server.ServeSession(input, responses)
	result, readErr := os.ReadFile(responses.Name())
	lines := strings.Split(string(result), "\n")
	if err != nil || readErr != nil || status != 0 || len(lines) != 5 || lines[4] != "" {
		t.Fatalf("session = %d, %v, %v; stdout = %q", status, err, readErr, result)
	}
	if !strings.Contains(lines[0], `"code":"API_INPUT_INVALID"`) {
		t.Fatalf("bad request result = %s", lines[0])
	}
	var caps struct {
		Operations []string
		Commands   []string
		Limits     struct{ InputBytes, OutputBytes int }
		Session    struct {
			Framing               string
			TerminalCommandOutput bool
		}
	}
	if err := json.Unmarshal([]byte(lines[1]), &caps); err != nil || strings.Join(caps.Operations, ",") != strings.Join(nativeOperationOrder, ",") ||
		!caps.Session.TerminalCommandOutput || caps.Session.Framing != "ndjson" ||
		!slices.Equal(caps.Commands, []string{"identity", "list", "room", "x", "reply", "result", "notes"}) ||
		caps.Limits.InputBytes != 6_299_648 || caps.Limits.OutputBytes != 12_648_448 {
		t.Fatalf("capabilities = %s, %v", lines[1], err)
	}
	var data struct{ DataRoot string }
	if err := json.Unmarshal([]byte(lines[2]), &data); err != nil || data.DataRoot != root {
		t.Fatalf("storage root = %s, %v", lines[2], err)
	}
	var clock struct {
		SchemaVersion int
		State         string
		Holder        json.RawMessage
	}
	if err := json.Unmarshal([]byte(lines[3]), &clock); err != nil || clock.SchemaVersion != 1 ||
		clock.State != "stopped" || string(clock.Holder) != "null" {
		t.Fatalf("tick status = %s, %v", lines[3], err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("discovery created state: %v", err)
	}
}

func TestOpenAPISessionFencesObservedSchemaAdvance(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	session := requestSession{root: root}
	if fault := session.open(t.Context()); fault != nil {
		t.Fatal(fault)
	}
	t.Cleanup(func() {
		if err := session.close(); err != nil {
			t.Error(err)
		}
	})
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO _migrations VALUES (?, 'future-schema', 'future')", storage.SchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	for _, frame := range []string{
		`{"version":1,"operation":"capabilities","input":{}}`,
		"{malformed",
		`{"version":2,"operation":"capabilities","input":{}}`,
		`{"version":1,"operation":"drivers.models","input":{"unexpected":true}}`,
	} {
		response, err := session.respond([]byte(frame))
		if err != nil || !response.Stale || response.Status != 1 || !bytes.Contains(response.Body, []byte(`"code":"API_SESSION_STALE"`)) {
			t.Fatalf("frame %q stale response = %+v (%s), %v", frame, response, response.Body, err)
		}
	}
}

func TestWorkspaceCaptureAPIEmptyInputAndNoStore(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	session := requestSession{root: home.Root{
		Dir: root, Config: filepath.Join(root, "config.json"), Database: filepath.Join(root, home.DatabaseName),
	}}
	for _, test := range []struct {
		fields string
		status int
	}{
		{`"input":{}`, 0},
		{`"input":{"socket":"/tmp/foreign"}`, 1},
		{`"input":[]`, 1},
		{`"input":null`, 1},
		{`"input":{},"identity":"worker"`, 1},
		{`"input":{},"originator":"anonymous"`, 1},
		{`"input":{},"input":{}`, 1},
	} {
		body := `{"version":1,"operation":"workspace.capture",` + test.fields + "}"
		result, err := session.respond([]byte(body))
		if err != nil || result.Status != test.status {
			t.Fatalf("%s yields %d, %v, %s", body, result.Status, err, result.Body)
		}
		if test.status == 0 && string(result.Body) != `{"attempted":0,"published":0,"skipped":0}` {
			t.Fatalf("empty capture = %s", result.Body)
		}
		if test.status == 1 && !bytes.Contains(result.Body, []byte(`"code":"API_INPUT_INVALID"`)) {
			t.Fatalf("input refusal = %s", result.Body)
		}
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) || session.store != nil {
		t.Fatalf("workspace backstop created state: %v", err)
	}
}

func TestIsolatedSkillAPIRefusesSharedWrites(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("shared skill admission is specific to the isolated flavor")
	}
	root := home.Root{Dir: filepath.Join(t.TempDir(), "absent")}
	installInput := jsontext.Value("{\"owner\":\"ops\",\"consent\":true,\"force\":true,\"skills\":[{\"name\":\"example\",\"files\":[{\"path\":\"SKILL.md\",\"content\":\"private\"}]}]}")
	removeInput := jsontext.Value("{\"owner\":\"ops\",\"consent\":true}")
	for _, tc := range []struct {
		fn    func(home.Root, jsontext.Value) (any, *Fault)
		input jsontext.Value
	}{
		{respondSkillInstall, installInput},
		{respondSkillRemove, removeInput},
	} {
		if value, fault := tc.fn(root, tc.input); value != nil || fault == nil || fault.Code != "ISOLATED_INSTALLATION_REFUSED" {
			t.Fatalf("skill write returned %+v, %+v", value, fault)
		}
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("refused API mutation touched its root: %v", err)
	}
}

// A normal WAL writer does not exclude readers. Hold an exclusive database
// lock before the first API open, as in #7250, on the private fixture only.
func TestAggregateReadsWaitWithinCallDeadline(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const roster = `{"version":1,"operation":"rooms.roster","input":{"room":"Reviews"}}`
	const history = `{"version":1,"operation":"requests.list","input":{"roomId":"` + id + `"}}`
	for _, tc := range []struct{ name, frame, expected string }{
		{"roster", roster, `"name":"Reviews"`},
		{"history", history, `"items":[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			lock, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if _, err = lock.ExecContext(t.Context(), `INSERT INTO office_meeting_rooms(room_id,name,revision) VALUES (?, 'Reviews', 1)`, id); err != nil {
				t.Fatal(err)
			}
			if _, err = lock.ExecContext(t.Context(), "PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE"); err != nil {
				t.Fatal(err)
			}
			s := Server{Discover: func() (Server, bool) { return Server{Root: root}, true }}.newRequestSession()
			defer func() {
				if err := s.close(); err != nil {
					t.Error(err)
				}
			}()
			// A fresh session must not spend the connection default (5 s) inside
			// the driver's initial pragmas. Allow scheduling latency on a busy runner.
			const budget = 300 * time.Millisecond
			started := time.Now()
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			failed, err := s.respondContext(ctx, []byte(tc.frame))
			elapsed := time.Since(started)
			if err != nil || failed.Status != 1 || !bytes.Contains(failed.Body, []byte(`"code":"API_UNAVAILABLE"`)) || elapsed < budget-10*time.Millisecond || elapsed > budget+250*time.Millisecond {
				t.Fatalf("persistent lock after %s: %s, %v", elapsed, failed.Body, err)
			}
			// Hold the same lock into the next frame. It receives its own budget.
			const hold = 150 * time.Millisecond
			released := make(chan error, 1)
			started = time.Now()
			time.AfterFunc(hold, func() {
				if _, err := lock.ExecContext(t.Context(), "ROLLBACK"); err != nil {
					released <- err
					return
				}
				if err := lock.Close(); err != nil {
					released <- err
					return
				}
				released <- db.Close()
			})
			got, err := s.respond([]byte(tc.frame))
			elapsed = time.Since(started)
			if releaseErr := <-released; releaseErr != nil {
				t.Fatal(releaseErr)
			}
			if err != nil || got.Status != 0 || elapsed < hold || elapsed >= storage.ReadTimeout || !bytes.Contains(got.Body, []byte(tc.expected)) {
				t.Fatalf("released lock after %s: %s, %v", elapsed, got.Body, err)
			}
			again, err := s.respond([]byte(tc.frame))
			if err != nil || again.Status != 0 || !bytes.Equal(again.Body, got.Body) {
				t.Fatalf("uncontended read differs: %s, %v", again.Body, err)
			}
		})
	}
}
