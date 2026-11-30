package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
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
	if err := json.Unmarshal([]byte(lines[1]), &caps); err != nil || strings.Join(caps.Operations, ",") != strings.Join(append(append([]string{"capabilities", "storage.root", "tick.status", "workspace.capture", "digest.wake.step", "dispatch.show", "dispatch.create", "orchestration.read", "orchestration.write", "orchestration.job.run", opsRoomsRoster, opsRoomsWrite, opsRoomsRetire, opsIdentityMetadataApply, opsIdentityRename, opsIdentitiesStatus, opsIdentityStop, opsIdentityRemove, opsIdentityHooksRegister, opsIdentityHooksPending, opsIdentityHooksAttempt, opsIdentityHooksAck, opsUserIdentity, opsUserPerson, opsChangesCursor, opsReferencesResolve, opsPaneScreen, opsTerminalStream, opsTerminalResume, opsTerminalRelaunch, opsTerminalOpen, opsTerminalList, opsTerminalClose, opsTerminalRun, opsTerminalCommandTarget, opsTerminalCommandRun, opsTerminalCommandKeep, opsTerminalSavedList, opsTerminalSavedGet, opsTerminalSavedMove, opsTerminalSavedOpenShell, opsTerminalSavedRemove, opsShellRun, opsNotesRead, opsResponsesRecent, opsResponsesTimeline, opsRequestsList, opsRequestsShow, opsRequestsSendNow, opsRequestsAck, opsKeptList, opsKeptShow, opsKeptRemove, opsDriverModels, opsFormsList, opsFormsAnswer, opsSkillsList, opsSkillsInstall, opsSkillsRemove, extensionUses}, digestOperations...), usageOperations...), ",") ||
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
