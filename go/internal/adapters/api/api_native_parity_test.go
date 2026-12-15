package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/parity"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Paired ports of typescript/test/native/api.test.ts cases. Each subtest
// runs the unchanged assertions on tmt-go and, with TMT_GO_PARITY_NATIVE, on
// main-derived native tmt, in a private sandbox like cli-process.ts
// withSandbox, with a task-owned tmux tripwire first on PATH.

type apiRuntime struct{ name, executable, homeKey, database string }

type apiWorld struct {
	t        *testing.T
	ctx      context.Context
	rt       apiRuntime
	sandbox  string
	root     string // sandbox.globalDir
	database string
	tripwire string
	env      map[string]string
}

func forEachAPIRuntime(t *testing.T, test func(t *testing.T, w *apiWorld)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	core := filepath.Join(t.TempDir(), flavor.Binary)
	var flags []string
	if flavor.NativeCompatible {
		flags = append(flags, "-tags=nativecompat")
	}
	if err := clitest.LinkBuild(ctx, core, "../../../cmd/tmt", flags...); err != nil {
		t.Fatal(err)
	}
	for _, rt := range []apiRuntime{
		{"go", core, flavor.EnvHome, home.DatabaseName},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME", "tmt.db"},
	} {
		t.Run(rt.name, func(t *testing.T) {
			if rt.executable == "" {
				t.Skip("set TMT_GO_PARITY_NATIVE to a rebuilt native tmt")
			}
			sandbox := t.TempDir()
			// clitest refuses the default XDG_CONFIG_HOME/tmt root that
			// cli-process.ts uses as globalDir, so the root is explicit.
			root := filepath.Join(sandbox, "state")
			tripwireDir := filepath.Join(sandbox, "task-owned-tripwire")
			homeDir := filepath.Join(sandbox, "home")
			for _, dir := range []string{tripwireDir, homeDir} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			script := "#!/bin/sh\nprintf \"%s\\n\" \"$*\" >> \"$TMT_TEST_TMUX_LOG\"\nexit 97\n"
			if err := os.WriteFile(filepath.Join(tripwireDir, "tmux"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			w := &apiWorld{t: t, ctx: ctx, rt: rt, sandbox: sandbox, root: root,
				database: filepath.Join(root, rt.database), tripwire: filepath.Join(sandbox, "tmux-invocations.log"),
				env: map[string]string{
					"HOME": homeDir, "XDG_CONFIG_HOME": filepath.Join(sandbox, "config"), rt.homeKey: root,
					"CODEX_HOME": filepath.Join(homeDir, ".codex"), "TMT_AGENT": "1", "SHELL": "/bin/sh",
					"PATH": tripwireDir + ":" + clitest.ToolPath, "TMT_TEST_TMUX_LOG": filepath.Join(sandbox, "tmux-invocations.log"),
				}}
			for _, entry := range tmuxtest.GuardEnv() {
				key, value, _ := strings.Cut(entry, "=")
				w.env[key] = value
			}
			test(t, w)
			if data, err := os.ReadFile(w.tripwire); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("tmux was invoked: %q (%v)", data, err)
			}
		})
	}
}

// runCli is cli-process.ts runCli.
func (w *apiWorld) runCli(stdin []byte, args ...string) ports.Bounded {
	w.t.Helper()
	env := make([]string, 0, len(w.env))
	for key, value := range w.env {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: args, Dir: w.sandbox, Env: env,
		Stdin: stdin, Timeout: 20 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		w.t.Fatalf("%v: %v", args, err)
	}
	return res
}

type apiResult struct {
	status int
	body   map[string]any
	stdout []byte
}

// api is api.test.ts api(): one envelope on stdin, an empty stderr and a
// JSON body.
func (w *apiWorld) api(operation string, input any, identity ...string) apiResult {
	w.t.Helper()
	envelope := map[string]any{"version": 1, "operation": operation, "input": input}
	if len(identity) != 0 {
		envelope["identity"] = identity[0]
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		w.t.Fatal(err)
	}
	res := w.runCli(data, "api")
	if len(res.Stderr) != 0 {
		w.t.Fatalf("%s stderr = %q", operation, res.Stderr)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Stdout, &body); err != nil {
		w.t.Fatalf("%s stdout = %q (%v)", operation, res.Stdout, err)
	}
	return apiResult{status: res.ExitCode, body: body, stdout: res.Stdout}
}

// identity is api.test.ts identity(): identity create NAME --json.
func (w *apiWorld) identity(name string) string {
	w.t.Helper()
	res := w.runCli(nil, "identity", "create", name, "--json")
	var body struct{ Identity struct{ ID string } }
	if res.ExitCode != 0 || json.Unmarshal(res.Stdout, &body) != nil || body.Identity.ID == "" {
		w.t.Fatalf("identity create %s = %d %q %q", name, res.ExitCode, res.Stdout, res.Stderr)
	}
	return body.Identity.ID
}

func (w *apiWorld) requireOK(res ports.Bounded, label string) {
	w.t.Helper()
	if res.ExitCode != 0 {
		w.t.Fatalf("%s = %d %q %q", label, res.ExitCode, res.Stdout, res.Stderr)
	}
}

// everyTable is api.test.ts everyTable: every user table's rows, read
// without the implementation.
// readOnlyOracleDSN opens the state database read-only for test oracles.
// The bounded busy_timeout lets SQLite's busy handler retry a transient
// SQLITE_BUSY or SQLITE_BUSY_RECOVERY while a Core process holds the WAL
// recover lock; with modernc's default of 0 a single overlap failed the read.
func readOnlyOracleDSN(path string) string {
	return "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
}

func (w *apiWorld) everyTable() map[string][]map[string]any {
	w.t.Helper()
	db, err := sql.Open("sqlite", readOnlyOracleDSN(w.database))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	tables := w.query(db, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	out := make(map[string][]map[string]any, len(tables))
	for _, table := range tables {
		name := table["name"].(string)
		out[name] = w.query(db, `SELECT * FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	return out
}

func (w *apiWorld) query(db *sql.DB, statement string, args ...any) []map[string]any {
	w.t.Helper()
	return storagetest.QueryRows(w.t, w.ctx, db, statement, args...)
}

func randomUUID(t *testing.T) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func errorCode(body map[string]any) any {
	failure, _ := body["error"].(map[string]any)
	return failure["code"]
}

// The pane.screen and terminal.stream cases share one shape.
func missingTargetCase(t *testing.T, operation, unboundCode string) {
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		unboundName := "No Pane"
		if operation == "terminal.stream" {
			unboundName = "No Member"
		}
		unbound := w.identity(unboundName)
		retired := w.identity("Gone")
		w.requireOK(w.runCli(nil, "rm", "Gone", "--force", "--json"), "rm Gone")
		capabilities := w.api("capabilities", map[string]any{})
		operations, _ := capabilities.body["operations"].([]any)
		if !slices.Contains(operations, any(operation)) {
			t.Fatalf("capabilities lack %s: %v", operation, operations)
		}
		before := w.everyTable()
		code := func(input any) any {
			t.Helper()
			result := w.api(operation, input)
			if result.status != 1 {
				t.Fatalf("%s %v status = %d %s", operation, input, result.status, result.stdout)
			}
			return errorCode(result.body)
		}
		for _, row := range []struct {
			input any
			want  string
		}{
			{map[string]any{"identityId": unbound}, unboundCode},
			{map[string]any{"identityId": retired}, "NAME_NOT_FOUND"},
			{map[string]any{"identityId": randomUUID(t)}, "NAME_NOT_FOUND"},
			{map[string]any{}, "API_INPUT_INVALID"},
			{map[string]any{"identityId": unboundName}, "API_INPUT_INVALID"},
			{map[string]any{"identityId": unbound, "lines": 5}, "API_INPUT_INVALID"},
		} {
			if got := code(row.input); got != row.want {
				t.Fatalf("%s %v = %v, want %s", operation, row.input, got, row.want)
			}
		}
		if named := w.api(operation, map[string]any{"identityId": unbound}, unboundName); errorCode(named.body) != "API_INPUT_INVALID" {
			t.Fatalf("%s with identity = %s", operation, named.stdout)
		}
		if after := w.everyTable(); !reflect.DeepEqual(after, before) {
			t.Fatalf("%s changed durable state", operation)
		}
	})
}

func TestAPINamesAMissingIdentityOrPaneForPaneScreenAndChangesNothing(t *testing.T) {
	t.Parallel()
	missingTargetCase(t, "pane.screen", "PANE_NOT_FOUND")
}

func TestAPINamesAMissingIdentityOrAnUnavailableStreamForTerminalStreamAndChangesNothing(t *testing.T) {
	t.Parallel()
	missingTargetCase(t, "terminal.stream", "TERMINAL_STREAM_UNAVAILABLE")
}

func (w *apiWorld) rawAPI(body string) apiResult {
	w.t.Helper()
	res := w.runCli([]byte(body), "api")
	var value map[string]any
	_ = json.Unmarshal(res.Stdout, &value)
	return apiResult{status: res.ExitCode, body: value, stdout: res.Stdout}
}

func (w *apiWorld) rootExists() bool {
	_, err := os.Lstat(w.root)
	return !errors.Is(err, fs.ErrNotExist)
}

func TestAPIRejectsReadAttributionBeforeCreatingStateAndPreservesExistingRecords(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		reads := []string{"capabilities", "storage.root", "changes.cursor"}
		refuseAttribution := func() {
			t.Helper()
			for _, operation := range reads {
				for _, attribution := range []map[string]any{
					{"identity": "Ada"}, {"originator": "anonymous"}, {"identity": "Ada", "originator": "anonymous"},
				} {
					envelope := map[string]any{"version": 1, "operation": operation, "input": map[string]any{}}
					for key, value := range attribution {
						envelope[key] = value
					}
					data, _ := json.Marshal(envelope)
					res := w.runCli(data, "api")
					want := `{"error":{"code":"API_INPUT_INVALID","message":"Invalid operation, fields or bounded input."}}`
					var got, expected any
					_ = json.Unmarshal(res.Stdout, &got)
					_ = json.Unmarshal([]byte(want), &expected)
					if res.ExitCode != 1 || len(res.Stderr) != 0 || !reflect.DeepEqual(got, expected) {
						t.Fatalf("%s %v = %d %q %q", operation, attribution, res.ExitCode, res.Stdout, res.Stderr)
					}
				}
			}
		}
		for _, operation := range []string{"capabilities", "storage.root"} {
			if result := w.api(operation, map[string]any{}); result.status != 0 {
				t.Fatalf("%s = %s", operation, result.stdout)
			}
		}
		refuseAttribution()
		if w.rootExists() {
			t.Fatal("attribution refusal created state")
		}
		if result := w.api("changes.cursor", map[string]any{}); result.status != 0 {
			t.Fatalf("changes.cursor = %s", result.stdout)
		}
		before := w.everyTable()
		refuseAttribution()
		if !reflect.DeepEqual(w.everyTable(), before) {
			t.Fatal("attribution refusal changed records")
		}
	})
}

func TestAPIDiscoversCapabilitiesThroughTheExternalDigestRootCommandWithoutCreatingState(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		bin := filepath.Join(w.sandbox, "bin")
		if err := os.Mkdir(bin, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "tmt-digest"), []byte("#!/bin/sh\nexec \"$TMT_EXECUTABLE\" api\n"), 0700); err != nil {
			t.Fatal(err)
		}
		w.env["PATH"] = bin + string(os.PathListSeparator) + w.env["PATH"]
		request := []byte(`{"version":1,"operation":"capabilities","input":{}}`)
		res := w.runCli(request, "digest")
		var body map[string]any
		if res.ExitCode != 0 || len(res.Stderr) != 0 || json.Unmarshal(res.Stdout, &body) != nil {
			t.Fatalf("digest capabilities = %d %q %q", res.ExitCode, res.Stdout, res.Stderr)
		}
		supported, _ := body["supported"].(map[string]any)
		operations, _ := body["operations"].([]any)
		if body["version"] != float64(1) || supported["min"] != float64(1) || supported["max"] != float64(1) ||
			!slices.Contains(operations, any("requests.list")) || !slices.Contains(operations, any("dispatch.create")) ||
			!slices.Contains(operations, any("rooms.write")) {
			t.Fatalf("capabilities = %s", res.Stdout)
		}
		for _, raw := range []string{
			"{",
			`{"version":1,"operation":"capabilities","input":{},"extra":true}`,
			`{"version":1,"version":1,"operation":"capabilities","input":{}}`,
			`{"version":1,"operation":"dispatch.create","input":{}}`,
		} {
			if invalid := w.rawAPI(raw); invalid.status != 1 || errorCode(invalid.body) != "API_INPUT_INVALID" {
				t.Fatalf("%s = %d %s", raw, invalid.status, invalid.stdout)
			}
		}
		unsupported := w.rawAPI(`{"version":99,"operation":"capabilities","input":{}}`)
		failure, _ := unsupported.body["error"].(map[string]any)
		limits, _ := failure["supported"].(map[string]any)
		if unsupported.status != 1 || failure["code"] != "API_VERSION_UNSUPPORTED" || limits["min"] != float64(1) || limits["max"] != float64(1) {
			t.Fatalf("version 99 = %d %s", unsupported.status, unsupported.stdout)
		}
		if w.rootExists() {
			t.Fatal("capability discovery created state")
		}
	})
}

func (w *apiWorld) cursor() any {
	w.t.Helper()
	result := w.api("changes.cursor", map[string]any{})
	if result.status != 0 {
		w.t.Fatalf("changes.cursor = %s", result.stdout)
	}
	return result.body["cursor"]
}

func TestAPIReportsOneChangeCursorThatWritesAdvanceAndReadsLeaveAlone(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		cursor := func() any {
			t.Helper()
			result := w.api("changes.cursor", map[string]any{})
			var keys []string
			dec := json.NewDecoder(strings.NewReader(string(result.stdout)))
			if tok, _ := dec.Token(); tok == json.Delim('{') {
				for dec.More() {
					key, _ := dec.Token()
					keys = append(keys, key.(string))
					var skip json.RawMessage
					_ = dec.Decode(&skip)
				}
			}
			if result.status != 0 || !slices.Equal(keys, []string{"cursor", "usage"}) {
				t.Fatalf("changes.cursor = %d %s", result.status, result.stdout)
			}
			return result.body["cursor"]
		}
		start := cursor()
		ada := w.identity("Ada")
		created := cursor()
		if created == start {
			t.Fatal("identity create did not advance the cursor")
		}
		for _, args := range [][]string{{"list", "--json"}, {"room", "list", "--json"}, {"inbox", "--identity", "Ada", "--json"}} {
			w.requireOK(w.runCli(nil, args...), strings.Join(args, " "))
		}
		w.api("identities.status", map[string]any{"identityIds": []string{ada}})
		w.api("requests.list", map[string]any{"recipientId": ada})
		if got := cursor(); got != created {
			t.Fatalf("reads moved the cursor: %v -> %v", created, got)
		}
		sent := w.api("dispatch.create", map[string]any{"operationId": randomUUID(t), "recipientIds": []string{ada}, "message": "hello"}, ada)
		if sent.status != 0 {
			t.Fatalf("dispatch.create = %s", sent.stdout)
		}
		if cursor() == created {
			t.Fatal("dispatch did not advance the cursor")
		}
	})
}

func TestAPIAdvancesTheChangeCursorForEveryChangeToTheIdentityRosterAndNeverForListingIt(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		roster := func() []string {
			t.Helper()
			listed := w.runCli(nil, "identity", "ls", "--json")
			var body struct{ Identities []struct{ Name string } }
			if listed.ExitCode != 0 || json.Unmarshal(listed.Stdout, &body) != nil {
				t.Fatalf("identity ls = %d %q", listed.ExitCode, listed.Stdout)
			}
			names := []string{}
			for _, row := range body.Identities {
				names = append(names, row.Name)
			}
			return names
		}
		start := w.cursor()
		ada := w.identity("Ada")
		created := w.cursor()
		if created == start || !slices.Equal(roster(), []string{"Ada"}) {
			t.Fatalf("create: cursor %v -> %v, roster %v", start, created, roster())
		}
		w.requireOK(w.runCli(nil, "identity", "show", "Ada", "--json"), "identity show")
		if w.cursor() != created {
			t.Fatal("identity show moved the cursor")
		}
		w.requireOK(w.runCli(nil, "identity", "mv", "Ada", "Grace", "--json"), "identity mv")
		renamed := w.cursor()
		if renamed == created || !slices.Equal(roster(), []string{"Grace"}) {
			t.Fatalf("rename: cursor %v -> %v, roster %v", created, renamed, roster())
		}
		w.requireOK(w.runCli(nil, "rm", "Grace", "--force", "--json"), "rm")
		retired := w.cursor()
		if retired == renamed || len(roster()) != 0 || w.cursor() != retired {
			t.Fatalf("retire: cursor %v -> %v, roster %v", renamed, retired, roster())
		}
		if len(ada) != 36 {
			t.Fatalf("identity id = %q", ada)
		}
	})
}

func TestAPIPinsConsumptionHistoryBatchesOfOneRefreshToOneCutAndRefusesStaleFutureOrUnalignedCuts(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		first, second := w.identity("Meter A"), w.identity("Meter B")
		ask := func(identityID string, extra map[string]any) apiResult {
			input := map[string]any{"identityIds": []string{identityID}, "windowsMs": []int{60000}}
			for key, value := range extra {
				input[key] = value
			}
			return w.api("consumption.history", input)
		}
		window := func(body map[string]any) map[string]any {
			identities, _ := body["identities"].([]any)
			identity, _ := identities[0].(map[string]any)
			windows, _ := identity["windows"].([]any)
			value, _ := windows[0].(map[string]any)
			return value
		}
		// The first batch reports the cut it used, a multiple of five seconds.
		unpinned := ask(first, nil)
		cut, _ := unpinned.body["throughMs"].(float64)
		if unpinned.status != 0 || int64(cut)%5000 != 0 || unpinned.body["asOfMs"].(float64) < cut {
			t.Fatalf("unpinned = %s", unpinned.stdout)
		}
		// Later batches of the same refresh end at that cut, whatever the clock says.
		pinned := ask(second, map[string]any{"throughMs": cut})
		got := window(pinned.body)
		if pinned.status != 0 || pinned.body["throughMs"] != cut || pinned.body["asOfMs"].(float64) < unpinned.body["asOfMs"].(float64) ||
			got["windowMs"] != float64(60000) || got["toMs"] != cut || got["fromMs"] != cut-60000 ||
			got["toMs"] != window(unpinned.body)["toMs"] {
			t.Fatalf("pinned = %s", pinned.stdout)
		}
		// An earlier cut within a minute is a cut like any other.
		if earlier := ask(second, map[string]any{"throughMs": cut - 5000}); earlier.status != 0 || earlier.body["throughMs"] != cut-5000 {
			t.Fatalf("earlier = %s", earlier.stdout)
		}
		// A pin is one refresh's cut, not a historical query or a future one.
		for _, bad := range []any{cut + 3_600_000, cut - 70_000, cut - 1, cut + 1, -5000, 1.5, "5000", nil} {
			if refused := ask(second, map[string]any{"throughMs": bad}); refused.status != 1 || errorCode(refused.body) != "API_INPUT_INVALID" {
				t.Fatalf("throughMs %v = %d %s", bad, refused.status, refused.stdout)
			}
		}
	})
}

func (w *apiWorld) jsonCLI(args ...string) map[string]any {
	w.t.Helper()
	res := w.runCli(nil, append(args, "--json")...)
	var body map[string]any
	if res.ExitCode != 0 || json.Unmarshal(res.Stdout, &body) != nil {
		w.t.Fatalf("%v = %d %q %q", args, res.ExitCode, res.Stdout, res.Stderr)
	}
	return body
}

func TestAPIProjectsOneRoomRosterExactlyLikeTheOrdinaryReadsWithoutMutation(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		alice, bob, outsider := w.identity("Alice"), w.identity("Bob"), w.identity("Carol")
		w.jsonCLI("room", "create", "Squad")
		for _, member := range []string{alice, bob} {
			w.jsonCLI("room", "join", "Squad", "--identity", member)
		}
		w.jsonCLI("identity", "meta", "set", "squad.a.state", "review", "--identity", alice)
		w.jsonCLI("identity", "meta", "set", "squad.ab.state", "other", "--identity", alice)
		w.jsonCLI("identity", "meta", "set", "squad.a.state", "hidden", "--identity", outsider)
		w.jsonCLI("identity", "status", "set", "Reviewing", "--identity", alice)
		w.jsonCLI("identity", "status", "set", "Parked", "--identity", bob, "--for", "1s")
		// Bounded poll for the one-second minimum expiry; reads never renew status.
		for deadline := time.Now().Add(5 * time.Second); ; {
			status, _ := w.jsonCLI("identity", "status", "show", "--identity", bob)["status"].(map[string]any)
			if status["stale"] == true {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Bob's status never went stale")
			}
			time.Sleep(100 * time.Millisecond)
		}
		before := w.everyTable()
		roster := w.api("rooms.roster", map[string]any{"room": "Squad", "metadataPrefix": "squad.a."})
		room, _ := roster.body["room"].(map[string]any)
		if roster.status != 0 || !reflect.DeepEqual(room, w.jsonCLI("room", "show", "Squad")["room"]) {
			t.Fatalf("roster room = %s", roster.stdout)
		}
		members, _ := roster.body["members"].([]any)
		var ids []any
		byID := map[any]map[string]any{}
		for _, raw := range members {
			member := raw.(map[string]any)
			ids = append(ids, member["id"])
			byID[member["id"]] = member
			summary := map[string]any{}
			for key, value := range member {
				if key != "metadata" && key != "status" {
					summary[key] = value
				}
			}
			id := member["id"].(string)
			if !reflect.DeepEqual(summary, w.jsonCLI("identity", "show", id)["identity"]) {
				t.Fatalf("member %s summary differs from identity show", id)
			}
			all, _ := w.jsonCLI("identity", "meta", "list", "--identity", id)["metadata"].(map[string]any)
			want := map[string]any{}
			for key, value := range all {
				if strings.HasPrefix(key, "squad.a.") {
					want[key] = value
				}
			}
			if !reflect.DeepEqual(member["metadata"], want) {
				t.Fatalf("member %s metadata = %v, want %v", id, member["metadata"], want)
			}
			if !reflect.DeepEqual(member["status"], w.jsonCLI("identity", "status", "show", "--identity", id)["status"]) {
				t.Fatalf("member %s status differs", id)
			}
		}
		if !reflect.DeepEqual(ids, room["memberIds"]) {
			t.Fatalf("member order %v, room %v", ids, room["memberIds"])
		}
		if !reflect.DeepEqual(byID[alice]["metadata"], map[string]any{"squad.a.state": "review"}) {
			t.Fatalf("alice = %v", byID[alice])
		}
		bobStatus, _ := byID[bob]["status"].(map[string]any)
		if !reflect.DeepEqual(byID[bob]["metadata"], map[string]any{}) || bobStatus["stale"] != true {
			t.Fatalf("bob = %v", byID[bob])
		}
		if missing := w.api("rooms.roster", map[string]any{"room": "Absent"}); missing.status != 1 || errorCode(missing.body) != "ROOM_NOT_FOUND" {
			t.Fatalf("absent room = %s", missing.stdout)
		}
		if !reflect.DeepEqual(w.everyTable(), before) {
			t.Fatal("roster reads changed durable state")
		}
	})
}

func TestAPIReadsOnlySavedIdentityNotebooksWithoutCreatingMissingFiles(t *testing.T) {
	t.Parallel()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		owner := w.identity("Writer")
		file := filepath.Join(w.root, "notes", owner, "notes.md")
		if missing := w.api("notes.read", map[string]any{"identityId": owner}); errorCode(missing.body) != "NOTEBOOK_NOT_FOUND" {
			t.Fatalf("missing notebook = %s", missing.stdout)
		}
		if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("notes.read created the notebook: %v", err)
		}
		w.requireOK(w.runCli(nil, "notes", "path", "--identity", owner, "--json"), "notes path")
		content := "Exact notes\r\nsecond line\n"
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		note := w.api("notes.read", map[string]any{"identityId": owner})
		if note.status != 0 || !reflect.DeepEqual(note.body, map[string]any{"identityId": owner, "name": "Writer", "content": content}) {
			t.Fatalf("notes.read = %s", note.stdout)
		}
		if traversal := w.api("notes.read", map[string]any{"identityId": "../notes.md"}); traversal.status != 1 {
			t.Fatalf("traversal = %s", traversal.stdout)
		}
		if err := os.WriteFile(file, []byte(strings.Repeat("x", 1_048_577)), 0600); err != nil {
			t.Fatal(err)
		}
		if large := w.api("notes.read", map[string]any{"identityId": owner}); errorCode(large.body) != "NOTEBOOK_TOO_LARGE" {
			t.Fatalf("large notebook = %s", large.stdout)
		}
	})
}

func (w *apiWorld) exec(statement string, args ...any) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.database)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = db.ExecContext(w.ctx, statement, args...)
	if err := errors.Join(err, db.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func TestAPICollectsContentFreeSettledChecklistEvidenceWithAnImmutableMonotonicCursor(t *testing.T) {
	t.Parallel()
	paged := map[string][]string{}
	defer func() {
		if native, ok := paged["native"]; ok && !slices.Equal(paged["go"], native) {
			t.Errorf("history paging and refusals differ\n    go: %s\nnative: %s", paged["go"], native)
		}
	}()
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		receiver, sender := w.identity("History receiver"), w.identity("History sender")
		checklistID, token := randomUUID(t), randomUUID(t)
		// Independent fixture: a claim made by a pre-history Core, with unknown
		// claim inputs (api.test.ts:442-446, verbatim).
		w.exec(`INSERT INTO focus_checklists
          (id,identity_id,attempt_token,through_sequence,state,created_at_ms)
          VALUES (?,?,?,1,'claimed',1000)`, checklistID, receiver, token)
		empty := w.api("digest.checklist.history", map[string]any{"identityId": receiver})
		if empty.status != 0 || !reflect.DeepEqual(empty.body["checklists"], []any{}) {
			t.Fatalf("empty history = %s", empty.stdout)
		}
		settle := map[string]any{"identityId": receiver, "checklistId": checklistID, "attemptToken": token, "outcome": "delivered"}
		if settled := w.api("digest.checklist.settle", settle); settled.status != 0 {
			t.Fatalf("settle = %s", settled.stdout)
		}
		before := w.everyTable()
		page := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "after": empty.body["throughSequence"], "limit": 1})
		checklists, _ := page.body["checklists"].([]any)
		if page.status != 0 || len(checklists) != 1 {
			t.Fatalf("page = %s", page.stdout)
		}
		row := checklists[0].(map[string]any)
		sequence, sequenceOK := row["settlementSequence"].(float64)
		_, settledOK := row["settledAtMs"].(float64)
		want := map[string]any{"checklistId": checklistID, "settlementSequence": row["settlementSequence"], "claimedAtMs": float64(1000),
			"settledAtMs": row["settledAtMs"], "outcome": "delivered", "opportunity": nil, "sealedCount": nil, "retainedCount": float64(0),
			"membershipComplete": false, "items": []any{}, "nextItemAfter": nil}
		if !sequenceOK || !settledOK || !reflect.DeepEqual(row, want) || sequence <= empty.body["throughSequence"].(float64) ||
			page.body["deliveredDigests"] != float64(1) || page.body["nextAfter"] != nil {
			t.Fatalf("page row = %s", page.stdout)
		}
		if !reflect.DeepEqual(w.everyTable(), before) {
			t.Fatal("history read changed durable state")
		}
		if repeated := w.api("digest.checklist.settle", settle); repeated.body["changed"] != false {
			t.Fatalf("repeated settle = %s", repeated.stdout)
		}
		if !reflect.DeepEqual(w.everyTable(), before) {
			t.Fatal("repeated settle changed durable state")
		}
		if detail := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "checklistId": checklistID}); !reflect.DeepEqual(detail.body["checklists"], []any{row}) {
			t.Fatalf("detail = %s", detail.stdout)
		}
		if next := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "after": page.body["throughSequence"]}); !reflect.DeepEqual(next.body["checklists"], []any{}) {
			t.Fatalf("next = %s", next.stdout)
		}
		if wrong := w.api("digest.checklist.history", map[string]any{"identityId": sender, "checklistId": checklistID}); wrong.status != 1 {
			t.Fatalf("wrong owner = %s", wrong.stdout)
		}
		if invalid := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "limit": 129}); errorCode(invalid.body) != "API_INPUT_INVALID" {
			t.Fatalf("limit 129 = %s", invalid.stdout)
		}
		// Native request/service/digest.rs:397-440: more settled checklists
		// than the limit page through nextAfter, a row keeps its own outcome,
		// and each refusal has its code. Compared across the runtimes below.
		second, third := "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
		for i, id := range []string{second, third} {
			w.exec(`INSERT INTO focus_checklists
          (id,identity_id,attempt_token,through_sequence,state,created_at_ms)
          VALUES (?,?,?,1,'claimed',?)`, id, receiver, id, 2000+i)
			outcome := []string{"uncertain", "delivered"}[i]
			if settled := w.api("digest.checklist.settle", map[string]any{"identityId": receiver, "checklistId": id,
				"attemptToken": id, "outcome": outcome}); settled.status != 0 {
				t.Fatalf("settle %s = %s", outcome, settled.stdout)
			}
		}
		// Masked: what each runtime's world makes for itself. observedAtMs and
		// settledAtMs are wall-clock reads, the sequences depend on them, and
		// the first checklist id is random per world.
		mask := regexp.MustCompile(`"(observedAtMs|settledAtMs|settlementSequence|throughSequence|nextAfter)":\d+`)
		var trace []string
		record := func(label string, result apiResult) {
			text := strings.NewReplacer(receiver, "<receiver>", sender, "<sender>", checklistID, "<first>").Replace(string(result.stdout))
			trace = append(trace, fmt.Sprintf("%s -> %d %s", label, result.status, mask.ReplaceAllString(text, `"$1":0`)))
		}
		after, pages := any(0), 0
		for after != nil {
			next := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "after": after, "limit": 1})
			rows, _ := next.body["checklists"].([]any)
			if pages++; next.status != 0 || len(rows) != 1 || pages > 3 {
				t.Fatalf("page %d = %s", pages, next.stdout)
			}
			record(fmt.Sprintf("page %d", pages), next)
			after = next.body["nextAfter"]
		}
		if pages != 3 {
			t.Fatalf("three settled checklists paged in %d steps: %v", pages, trace)
		}
		missing := w.api("digest.checklist.history", map[string]any{"identityId": receiver, "checklistId": "44444444-4444-4444-8444-444444444444"})
		wrong := w.api("digest.checklist.history", map[string]any{"identityId": sender, "checklistId": checklistID})
		w.requireOK(w.runCli(nil, "rm", "History sender", "--force", "--json"), "rm History sender")
		retired := w.api("digest.checklist.history", map[string]any{"identityId": sender})
		record("unknown checklist", missing)
		record("another identity", wrong)
		record("retired identity", retired)
		if errorCode(missing.body) != "DIGEST_STATE_INVALID" || errorCode(wrong.body) != "DIGEST_ATTEMPT_MISMATCH" ||
			errorCode(retired.body) != "DIGEST_IDENTITY_UNAVAILABLE" {
			t.Fatalf("history refusals = %v", trace[3:])
		}
		paged[w.rt.name] = trace
	})
}

const absentRecipientInput = `{"identityId":"00000000-0000-4000-8000-000000000000"}`

// admissionInputs are the probe's input shapes, sent to every operation.
// Native refuses every non-object input at admission (3f2e157862, #7163),
// so arrays, including one that serde could bind by position, pair too.
var admissionInputs = []string{"{}", "null", "[]", `["x"]`, "1", `"x"`, `{"unknown":1}`,
	`{"identityId":"not-a-uuid"}`, absentRecipientInput}

var (
	observedAtMs = regexp.MustCompile(`"observedAtMs":\d+`)
	rootsStamp   = regexp.MustCompile(`"rootsStamp":"[0-9a-f]{64}"`)
	uuidValue    = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// Both runtimes get the same admission inputs for every advertised operation.
// Digest rejects all probes. The inbox admits a canonical but absent recipient
// through validation. The other Go board reads accept only {} among the probes.
// Shared answers must match byte for byte (stdout, stderr and status).
// The normalizer masks only what differs by construction: observedAtMs values,
// the path-derived skills rootsStamp, the sandbox root, the identity this
// test creates, and the user identity's generated id in user.* answers.
func TestAPIAdmissionAnswersMatchNativeBytesForEveryOperation(t *testing.T) {
	t.Parallel()
	answers := map[string]map[string]string{}
	var operations = map[string][]any{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		ada := w.identity("Ada")
		capabilities := w.api("capabilities", map[string]any{})
		ops, _ := capabilities.body["operations"].([]any)
		operations[w.rt.name] = ops
		got := map[string]string{}
		for _, raw := range ops {
			op := raw.(string)
			for _, input := range admissionInputs {
				res := w.runCli([]byte(`{"version":1,"operation":"`+op+`","input":`+input+`}`), "api")
				text := strings.ReplaceAll(string(res.Stdout), w.root, "<root>")
				text = strings.ReplaceAll(text, ada, "<ada>")
				text = observedAtMs.ReplaceAllString(text, `"observedAtMs":0`)
				text = rootsStamp.ReplaceAllString(text, `"rootsStamp":"<stamp>"`)
				if strings.HasPrefix(op, "user.") {
					text = uuidValue.ReplaceAllString(text, "<user>")
				}
				got[op+" "+input] = fmt.Sprintf("%s|%s|%d", text, res.Stderr, res.ExitCode)
			}
		}
		answers[w.rt.name] = got
	})
	var expected []any
	checkGoOnly := func(op, resultField string) {
		t.Helper()
		expected = append(expected, op)
		for _, input := range admissionInputs {
			got := answers["go"][op+" "+input]
			if input == "{}" && resultField != "" {
				body, ok := strings.CutSuffix(got, "\n||0")
				var doc map[string]json.RawMessage
				if !ok || json.Unmarshal([]byte(body), &doc) != nil || doc[resultField] == nil {
					t.Errorf("%s %s: want successful %s document, got %q", op, input, resultField, got)
				}
				continue
			}
			refusal := `{"error":{"code":"API_INPUT_INVALID","message":"Invalid operation, fields or bounded input."}}` + "\n||1"
			if op == "board.inbox" && input == absentRecipientInput {
				refusal = `{"error":{"code":"IDENTITY_NOT_FOUND","message":"The inbox identity was not found."}}` + "\n||1"
			}
			if got != refusal {
				t.Errorf("%s %s: got %q, want %q", op, input, got, refusal)
			}
		}
	}
	for _, op := range parity.DigestOperations() {
		checkGoOnly(op, "")
	}
	expected = append(expected, operations["native"]...)
	fields := map[string]string{"board.flow": "cursor", "board.members": "identities", "board.config": "resolved", "board.rooms": "rooms"}
	for _, op := range parity.BoardOperations() {
		checkGoOnly(op, fields[op])
	}
	if answers["native"] == nil {
		return
	}
	if !reflect.DeepEqual(operations["go"], expected) {
		t.Fatalf("capabilities differ:\n go %v\nnative %v", operations["go"], operations["native"])
	}
	keys := make([]string, 0, len(answers["native"]))
	for key := range answers["native"] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		want := answers["native"][key]
		if key == "capabilities {}" {
			want = parity.WantCapabilities(t, want)
		}
		if answers["go"][key] != want {
			t.Errorf("%s\n  go: %s\nwant: %s", key, answers["go"][key], want)
		}
	}
}

// A non-empty responses.timeline answers in native's field order: the
// capture_batches/read.rs entries are insertion-ordered json! values. The
// fixture extends api.test.ts:169-181 (recent_responses plus capture_entries
// rows, verbatim SQL) with an unavailable final and a failure entry, using one
// fixed clock for both runtimes so only the identity id is masked.
func TestAPITimelineEntriesMatchNativeBytes(t *testing.T) {
	t.Parallel()
	now := time.Now().UnixMilli()
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		id := w.identity("Timeline")
		for _, row := range []struct {
			text string
			at   int64
		}{{"first", now}, {"second", now - 1}} {
			w.exec("INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes) VALUES(?,?,?, ?,0,NULL,?,?)",
				id, row.text, row.at, "claude", now+86400000, len(row.text))
			w.exec("INSERT INTO capture_entries(identity_id,kind,response_sequence,created_ms) SELECT ?,'final',MAX(rowid),? FROM recent_responses", id, row.at)
		}
		w.exec("INSERT INTO capture_entries(identity_id,kind,response_sequence,created_ms) VALUES(?,'final',999999,?)", id, now-2)
		w.exec("INSERT INTO capture_entries(identity_id,kind,failure,created_ms) VALUES(?,'failure','budget_timeout',?)", id, now-3)
		var pages []string
		input := map[string]any{"identityId": id, "limit": 2}
		for {
			page := w.api("responses.timeline", input)
			if page.status != 0 {
				t.Fatalf("timeline = %s", page.stdout)
			}
			pages = append(pages, strings.ReplaceAll(string(page.stdout), id, "<id>"))
			next, ok := page.body["nextBefore"]
			if !ok {
				break
			}
			input["before"] = next
		}
		answers[w.rt.name] = strings.Join(pages, "")
		if !strings.Contains(answers[w.rt.name], `"kind":"failure"`) || !strings.Contains(answers[w.rt.name], `"availability":"unavailable"`) {
			t.Fatalf("fixture did not produce every entry kind: %s", answers[w.rt.name])
		}
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("timeline bytes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// identities.status rows answer in native api/identities.rs field order, with
// the activity in runtime.rs activity_document order. The page holds an
// identity with a set status, one without, and an unknown id; only the
// created ids and the status clock values are masked.
func TestAPIIdentitiesStatusMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	answers := map[string]string{}
	unknown := randomUUID(t)
	clock := regexp.MustCompile(`"(updatedAtMs|expiresAtMs)":\d+`)
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		set, plain := w.identity("Status Set"), w.identity("Status Plain")
		w.jsonCLI("identity", "status", "set", "Reviewing", "--identity", set)
		result := w.api("identities.status", map[string]any{"identityIds": []string{set, plain, unknown}})
		if result.status != 0 {
			t.Fatalf("identities.status = %s", result.stdout)
		}
		text := strings.ReplaceAll(strings.ReplaceAll(string(result.stdout), set, "<set>"), plain, "<plain>")
		answers[w.rt.name] = clock.ReplaceAllString(text, `"$1":0`)
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("identities.status bytes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// keptReplies list, show and remove answer in native storage/requests/kept.rs
// field order. Two terminal responses kept by the configured user (the
// PROJECTION's third arm) are seeded with one fixed clock for both runtimes;
// only the created ids are masked.
func TestAPIKeptRepliesMatchNativeBytes(t *testing.T) {
	t.Parallel()
	now := time.Now().UnixMilli()
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		member := w.identity("Kept Member")
		user := w.api("user.identity", map[string]any{})
		person, _ := user.body["identityId"].(string)
		if user.status != 0 || person == "" {
			t.Fatalf("user.identity = %s", user.stdout)
		}
		for i, text := range []string{"kept first", "kept second"} {
			w.exec("INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes,kept_owner_identity_id) VALUES(?,?,?,?,0,NULL,?,?,?)",
				member, text, now-int64(i), "claude", now+86400000, len(text), person)
		}
		var out []string
		mask := func(data []byte) string {
			return strings.ReplaceAll(strings.ReplaceAll(string(data), member, "<member>"), person, "<person>")
		}
		page := w.api("keptReplies.list", map[string]any{"limit": 1})
		out = append(out, mask(page.stdout))
		next, _ := page.body["nextBefore"].(map[string]any)
		rest := w.api("keptReplies.list", map[string]any{"limit": 1, "before": next})
		out = append(out, mask(rest.stdout))
		items, _ := page.body["items"].([]any)
		if page.status != 0 || rest.status != 0 || len(items) != 1 || next == nil {
			t.Fatalf("kept pages = %s %s", page.stdout, rest.stdout)
		}
		key := items[0].(map[string]any)["key"]
		show := w.api("keptReplies.show", map[string]any{"key": key})
		removed := w.api("keptReplies.remove", map[string]any{"key": key})
		gone := w.api("keptReplies.show", map[string]any{"key": key})
		if show.status != 0 || removed.status != 0 || gone.status != 1 {
			t.Fatalf("show/remove = %s %s %s", show.stdout, removed.stdout, gone.stdout)
		}
		out = append(out, mask(show.stdout), mask(removed.stdout), mask(gone.stdout))
		answers[w.rt.name] = strings.Join(out, "")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("keptReplies bytes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// requests.list (recipient, originator results, answers and conversation
// views) and requests.show answer in native request_history.rs field order.
// One fixture per runtime: the configured user dispatches to Ada and Ada to
// Bob; both stay unanswered. Masked: created identity ids, request ids
// (numbered by first appearance), *Ms clock values and the id-derived
// changePosition tokens.
func TestAPIRequestAnswersMatchNativeBytes(t *testing.T) {
	t.Parallel()
	requestID := regexp.MustCompile(`req_[0-9a-zA-Z_-]+`)
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	position := regexp.MustCompile(`"changePosition":"[^"]*"`)
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		ada, bob := w.identity("Ada"), w.identity("Bob")
		person, _ := w.api("user.identity", map[string]any{}).body["identityId"].(string)
		if person == "" {
			t.Fatal("no configured user identity")
		}
		dispatch := func(message string, from string, to string) {
			t.Helper()
			input := map[string]any{"operationId": randomUUID(t), "recipientIds": []string{to}, "message": message}
			sent := w.api("dispatch.create", input, from)
			if sent.status != 0 {
				t.Fatalf("dispatch.create = %s", sent.stdout)
			}
		}
		dispatch("from the user", person, ada)
		dispatch("from ada", ada, bob)
		inbox := w.runCli(nil, "inbox", "--identity", "Bob", "--json")
		var listed struct {
			Items []struct {
				RequestID string `json:"requestId"`
			} `json:"items"`
		}
		if inbox.ExitCode != 0 || json.Unmarshal(inbox.Stdout, &listed) != nil || len(listed.Items) != 1 {
			t.Fatalf("inbox = %d %s", inbox.ExitCode, inbox.Stdout)
		}

		ids := map[string]string{}
		mask := func(data []byte) string {
			text := strings.NewReplacer(ada, "<ada>", bob, "<bob>", person, "<person>").Replace(string(data))
			text = requestID.ReplaceAllStringFunc(text, func(id string) string {
				if _, ok := ids[id]; !ok {
					ids[id] = fmt.Sprintf("<req%d>", len(ids)+1)
				}
				return ids[id]
			})
			text = clock.ReplaceAllString(text, `"$1":0`)
			return position.ReplaceAllString(text, `"changePosition":"<position>"`)
		}
		var out []string
		for _, input := range []map[string]any{
			{"recipientId": bob},
			{"recipientId": ada},
			{"originatorId": ada, "view": "results"},
			{"originatorId": ada, "view": "answers"},
			{"memberId": ada, "view": "conversation"},
			{"memberId": ada, "view": "conversation", "limit": 1},
		} {
			page := w.api("requests.list", input)
			if page.status != 0 {
				t.Fatalf("requests.list %v = %s", input, page.stdout)
			}
			out = append(out, mask(page.stdout))
		}
		show := w.api("requests.show", map[string]any{"requestId": listed.Items[0].RequestID})
		if show.status != 0 {
			t.Fatalf("requests.show = %s", show.stdout)
		}
		out = append(out, mask(show.stdout))
		answers[w.rt.name] = strings.Join(out, "\n")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("request answers differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// Native answer_command.rs selects one incoming request before submission.
// Refusals must leave both offline requests intact, with no host invocation.
func TestAnswerSelectionMatchesNative(t *testing.T) {
	t.Parallel()
	type refusalOutput struct {
		json  string
		human string
	}
	refusals := make(map[string]map[string]refusalOutput)
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		ada, bob := w.identity("Ada"), w.identity("Bob")
		w.identity("Carol")
		dispatch := func(message string) {
			t.Helper()
			sent := w.api("dispatch.create", map[string]any{
				"operationId": randomUUID(t), "recipientIds": []string{bob}, "message": message,
			}, ada)
			if sent.status != 0 {
				t.Fatalf("dispatch.create = %s", sent.stdout)
			}
		}
		dispatch("First question")
		dispatch("Second question")
		inbox := w.runCli(nil, "inbox", "--identity", "Bob", "--json")
		var listed struct {
			Items []struct {
				RequestID string `json:"requestId"`
				Preview   string `json:"preview"`
			}
		}
		if inbox.ExitCode != 0 || json.Unmarshal(inbox.Stdout, &listed) != nil || len(listed.Items) != 2 {
			t.Fatalf("inbox = %d %q %q", inbox.ExitCode, inbox.Stdout, inbox.Stderr)
		}
		ids := make(map[string]string)
		for _, item := range listed.Items {
			ids[item.Preview] = item.RequestID
		}
		first, second := ids["First question"], ids["Second question"]
		if first == "" || second == "" || first == second {
			t.Fatalf("inbox did not identify both requests: %s", inbox.Stdout)
		}
		mask := strings.NewReplacer(first, "<first>", second, "<second>")
		db, err := sql.Open("sqlite", readOnlyOracleDSN(w.database))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		finals := func() []map[string]any {
			return w.query(db, "SELECT request_id, body FROM request_responses ORDER BY request_id")
		}
		run := func(args ...string) ports.Bounded {
			return w.runCli(nil, append([]string{"answer", "--identity", "Bob"}, args...)...)
		}
		got := make(map[string]refusalOutput)
		refuse := func(label, code string, status int, text, suggestion string, args ...string) {
			t.Helper()
			machine := run(append(slices.Clone(args), "--json")...)
			var doc struct {
				Error struct{ Code, Message, Suggestion string }
			}
			if machine.ExitCode != status || len(machine.Stderr) != 0 || json.Unmarshal(machine.Stdout, &doc) != nil ||
				doc.Error.Code != code || !strings.Contains(doc.Error.Message, text) || doc.Error.Suggestion != suggestion {
				t.Fatalf("%s JSON = %d %q %q", label, machine.ExitCode, machine.Stdout, machine.Stderr)
			}
			if code == "ANSWER_AMBIGUOUS" {
				for preview, id := range ids {
					if !strings.Contains(doc.Error.Message, id+"  "+preview) {
						t.Fatalf("ambiguous refusal omits %s: %s", preview, machine.Stdout)
					}
				}
			}
			// answer_command.rs:61-89 supplies the message, request lines and hint.
			// tmt-cli-style/src/message.rs removes the first line's final period.
			wantHuman := "error: " + strings.TrimSuffix(text, ".") + "\n"
			if code == "ANSWER_AMBIGUOUS" {
				wantHuman += "  <first>  First question\n  <second>  Second question\n"
			}
			if suggestion != "" {
				wantHuman += "hint: " + suggestion + "\n"
			}
			human := run(args...)
			humanText := mask.Replace(string(human.Stderr))
			if human.ExitCode != status || len(human.Stdout) != 0 || humanText != wantHuman {
				t.Fatalf("%s human = %d %q %q, want exit %d, empty stdout and %q",
					label, human.ExitCode, human.Stdout, humanText, status, wantHuman)
			}
			got[label] = refusalOutput{mask.Replace(string(machine.Stdout)), humanText}
		}

		refuse("ambiguous", "ANSWER_AMBIGUOUS", 1, "ada is waiting on you for 2 requests; nothing was sent.",
			"choose one with --request <request-id>", "Ada", "ignored")
		refuse("wrong sender", "X_NOT_FOUND", 3, "That request is not one carol sent you.",
			"", "--request", first, "Carol", "ignored")
		if rows := finals(); len(rows) != 0 {
			t.Fatalf("refusal submitted a final: %v", rows)
		}

		submit := func(id, body string, sender ...string) {
			t.Helper()
			args := append([]string{"--request", id}, sender...)
			res := run(append(args, body, "--json")...)
			var report struct {
				Status, RequestID string
				BodyBytes         int
				From              struct{ IdentityID string }
			}
			if res.ExitCode != 0 || len(res.Stderr) != 0 || json.Unmarshal(res.Stdout, &report) != nil ||
				report.Status != "submitted" || report.RequestID != id || report.BodyBytes != len(body) ||
				report.From.IdentityID != ada {
				t.Fatalf("answer %v = %d %q %q", args, res.ExitCode, res.Stdout, res.Stderr)
			}
		}
		submit(first, "First answer", "Ada")
		if rows := finals(); !reflect.DeepEqual(rows, []map[string]any{{"request_id": first, "body": "First answer"}}) {
			t.Fatalf("named selection did not write only its final: %v", rows)
		}
		submit(second, "Second answer")
		refuse("not waiting", "ANSWER_NOT_WAITING", 3, "ada is not waiting on you for a response.",
			"tmt inbox", "Ada", "ignored")
		want := []map[string]any{
			{"request_id": first, "body": "First answer"},
			{"request_id": second, "body": "Second answer"},
		}
		if second < first {
			want[0], want[1] = want[1], want[0]
		}
		if rows := finals(); !reflect.DeepEqual(rows, want) {
			t.Fatalf("stored finals = %v, want %v", rows, want)
		}
		refusals[w.rt.name] = got
	})
	if native, ok := refusals["native"]; ok {
		for _, label := range []string{"ambiguous", "wrong sender", "not waiting"} {
			goOutput := refusals["go"][label]
			if goOutput.json != native[label].json {
				t.Errorf("%s JSON differs\nGo: %q\nNative: %q", label, goOutput.json, native[label].json)
			}
			if goOutput.human != native[label].human {
				t.Errorf("%s human differs\nGo: %q\nNative: %q", label, goOutput.human, native[label].human)
			}
		}
	}
}

// consumption.changes answers in native api/consumption.rs order: the page
// (usage, reset, identities) and each row (identityId, consumption, then
// usage and history as appended). Two changed identities without a
// remembered session are seeded through the usage change log; only their
// ids are masked.
func TestAPIConsumptionChangesMatchNativeBytes(t *testing.T) {
	t.Parallel()
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		first, second := w.identity("Usage First"), w.identity("Usage Second")
		before := w.api("consumption.changes", map[string]any{"since": 0})
		cursor, _ := before.body["usage"].(float64)
		w.exec("INSERT INTO usage_changes(identity_id,usage_seq) VALUES(?,?),(?,?) ON CONFLICT(identity_id) DO UPDATE SET usage_seq=excluded.usage_seq",
			first, int(cursor)+1, second, int(cursor)+2)
		w.exec("UPDATE usage_cursor SET value=? WHERE id=1", int(cursor)+2)
		var out []string
		for _, input := range []map[string]any{{"since": int(cursor)}, {"since": int(cursor) + 2}, {"since": int(cursor) + 3}} {
			page := w.api("consumption.changes", input)
			if page.status != 0 {
				t.Fatalf("consumption.changes %v = %s", input, page.stdout)
			}
			out = append(out, strings.NewReplacer(first, "<first>", second, "<second>").Replace(string(page.stdout)))
		}
		if !strings.Contains(out[0], `"identityId":"<first>"`) {
			t.Fatalf("seeded rows missing: %s", out[0])
		}
		answers[w.rt.name] = strings.Join(out, "\n")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("consumption.changes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// consumption.history answers in native storage/consumption_history.rs
// order: each identity (id, found, reporting, availableFromMs,
// lastSampleAtMs, latest, windows, then cause) and each window and bucket.
// The input is api.test.ts:114-119's; an unsampled identity still yields
// every bucket's base fields and the not-reporting cause, a seeded sampled
// bucket carries latest and its Details fields, and an unknown id answers
// found:false. Masked: created ids and *Ms clock values.
func TestAPIConsumptionHistoryMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	unknown, epoch := randomUUID(t), randomUUID(t)
	// One pinned cut for every runtime, so the window's bucket grid does not
	// move when the runs straddle a 5-second boundary.
	cut := time.Now().UnixMilli() / 5000 * 5000
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		meter, sampled := w.identity("Meter A"), w.identity("Meter B")
		// One sampled, complete bucket with a model and driver breakdown,
		// before the cut (a 5-second boundary, the schema's rule).
		from := cut - 20_000
		w.exec(`INSERT INTO consumption_buckets(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,latest,details)
			VALUES(?,?,120,30,20,5000,1,0,0,?,?,?)`, sampled, from, from+4000,
			fmt.Sprintf(`{"driver":"claude","session":"history-session","consumption":{"inputTokens":120,"outputTokens":30,"cachedInputTokens":20,"epoch":%q,"sequence":1,"observedAtMs":%d,"complete":true,"gap":false}}`, epoch, from+4000),
			`{"cacheWriteTokens":7,"byModel":[{"modelId":"model-a","inputTokens":100,"outputTokens":20,"cachedInputTokens":10}],"byDriver":[{"driver":"claude","inputTokens":120,"outputTokens":30,"cachedInputTokens":20}]}`)
		page := w.api("consumption.history", map[string]any{"identityIds": []string{meter, sampled, unknown}, "windowsMs": []int{60000}, "throughMs": cut})
		if page.status != 0 || !strings.Contains(string(page.stdout), `"buckets":[{`) {
			t.Fatalf("consumption.history = %s", page.stdout)
		}
		text := strings.NewReplacer(meter, "<meter>", sampled, "<sampled>", epoch, "<epoch>").Replace(string(page.stdout))
		if !strings.Contains(text, `"byDriver"`) {
			t.Fatalf("the sampled bucket is missing: %s", text)
		}
		answers[w.rt.name] = clock.ReplaceAllString(text, `"$1":0`)
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("consumption.history differs\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// TestAPIConsumptionRollupMatchesNativeBytes pairs a window read from the
// 5-minute rollup (native consumption_history.rs ROLLUP tier): its
// resolutionMs, availableFromMs and retainedFromMs, and a seeded rollup
// bucket's newest rateLimits (with a fractional percentage and an account),
// credits and serviceTier after its Details. Masked: created ids and *Ms
// clock values.
func TestAPIConsumptionRollupMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	// One pinned cut for every runtime (a 5-second boundary no older than a
	// minute at read time, native pin_refused); the rollup bucket sits on
	// the 5-minute grid inside the window.
	cut := time.Now().UnixMilli() / 5000 * 5000
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		rolled := w.identity("Rolled")
		from := cut/300_000*300_000 - 600_000
		w.exec(`INSERT INTO consumption_tier5m(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,sampled_at_ms,limits,details,credits,service_tier)
			VALUES(?,?,900,90,300,300000,1,0,0,?,?,?,?,?)`, rolled, from, from+250_000,
			fmt.Sprintf(`{"provider":"codex","observedAtMs":%d,"windows":[{"windowMinutes":300,"usedPercent":12.5,"resetsAtMs":%d},{"windowMinutes":10080,"usedPercent":3,"resetsAtMs":%d}],"account":{"key":"0123456789ab","label":"work"}}`,
				from+250_000, cut+3_600_000, cut+86_400_000),
			`{"cacheWriteTokens":11,"byModel":[{"modelId":"model-r","inputTokens":900,"outputTokens":90,"cachedInputTokens":300}],"byDriver":[{"driver":"codex","inputTokens":900,"outputTokens":90,"cachedInputTokens":300}]}`,
			fmt.Sprintf(`{"observedAtMs":%d,"balance":"12.50","hasCredits":true,"unlimited":false}`, from+250_000),
			"priority")
		page := w.api("consumption.history", map[string]any{"identityIds": []string{rolled}, "windowsMs": []int{7_200_000}, "throughMs": cut})
		text := strings.ReplaceAll(string(page.stdout), rolled, "<rolled>")
		if page.status != 0 || !strings.Contains(text, `"resolutionMs"`) {
			t.Fatalf("consumption.history = %d %s", page.status, page.stdout)
		}
		answers[w.rt.name] = clock.ReplaceAllString(text, `"$1":0`)
		t.Logf("%s: %s", w.rt.name, answers[w.rt.name])
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("rollup history differs\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// TestAPIRetainedRoomAnswersMatchNativeBytes is the batch-1 valid inputs
// that find a retained room: a conditional rename, retirement at a stale
// and the current revision, then the roster by the retired name and id, a
// write and a second retirement of the retired room. Each answer's status
// and bytes are compared; masked: created ids and *Ms clock values.
func TestAPIRetainedRoomAnswersMatchNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+(Ms|At))":\d+`)
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		alice := w.identity("Alice")
		created := w.jsonCLI("room", "create", "Squad")
		w.jsonCLI("room", "join", "Squad", "--identity", alice)
		room, _ := created["room"].(map[string]any)
		id, _ := room["id"].(string)
		if id == "" {
			t.Fatalf("room create = %v", created)
		}
		revision := func(body []byte) float64 {
			var value map[string]any
			_ = json.Unmarshal(body, &value)
			if room, ok := value["room"].(map[string]any); ok {
				value = room
			}
			current, _ := value["revision"].(float64)
			return current
		}
		var got []string
		call := func(label, operation string, input any, identity ...string) apiResult {
			res := w.api(operation, input, identity...)
			text := strings.NewReplacer(id, "<room>", alice, "<alice>").Replace(string(res.stdout))
			got = append(got, fmt.Sprintf("%s -> %d %s", label, res.status, clock.ReplaceAllString(text, `"$1":0`)))
			return res
		}
		roster := call("roster", "rooms.roster", map[string]any{"room": "Squad"})
		current := revision(roster.stdout)
		renamed := call("write rename", "rooms.write", map[string]any{"roomId": id,
			"room": map[string]any{"expectedRevision": current, "name": "Crew", "memberIds": []string{alice}}}, "Alice")
		if next := revision(renamed.stdout); next > 0 {
			current = next
		}
		call("retire stale", "rooms.retire", map[string]any{"roomId": id, "expectedRevision": current + 5}, "Alice")
		call("retire", "rooms.retire", map[string]any{"roomId": id, "expectedRevision": current}, "Alice")
		call("roster by name", "rooms.roster", map[string]any{"room": "Crew"})
		call("roster by id", "rooms.roster", map[string]any{"room": id})
		call("write retired", "rooms.write", map[string]any{"roomId": id,
			"room": map[string]any{"expectedRevision": current + 1, "name": "Again", "memberIds": []string{alice}}}, "Alice")
		call("retire again", "rooms.retire", map[string]any{"roomId": id, "expectedRevision": current + 1}, "Alice")
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("retained room answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// TestAPIJobRunMatchesNativeBytes pairs orchestration.job.run, the API twin
// of `orch job send`, for an owner with no binding, so a run only queues
// its request: refused inputs (revision 0, an operation id without
// consent), an unknown job, a stale revision, a consented manual run and
// its exact replay, a routine slot and its repeat, and a paused job, each
// attributed to Alice, after an envelope that names no originator.
// Masked: the job's UUID, a routine slot's derived operation id, created
// request ids and *Ms clock values.
func TestAPIJobRunMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	requests := regexp.MustCompile(`req_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	derived := regexp.MustCompile(`"operationId":"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"`)
	const operation = "55555555-5555-4555-8555-555555555555"
	unknown := randomUUID(t)
	// A routine slot on the job's 60 s grid, the same for every runtime.
	slot := time.Now().UnixMilli()/60_000*60_000 - 60_000
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		alice := w.identity("Alice")
		file := filepath.Join(w.sandbox, "job.json")
		if err := os.WriteFile(file, []byte(`{"ownerIdentityId":"`+alice+`","message":"Report the build",`+
			`"schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		added := w.jsonCLI("orch", "job", "add", "--file", file, "--yes")
		job, _ := added["job"].(map[string]any)
		id, _ := job["id"].(string)
		revision, _ := job["revision"].(float64)
		if id == "" {
			t.Fatalf("job add = %v", added)
		}
		var seen []string
		var got []string
		// An attributed write names one identity (native api.rs `writing`).
		identity := "Alice"
		run := func(label string, input map[string]any) {
			wire := map[string]any{"version": 1, "operation": "orchestration.job.run", "input": input}
			if identity != "" {
				wire["identity"] = identity
			}
			envelope, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			res := w.runCli(envelope, "api")
			text := strings.NewReplacer(id, "<job>", alice, "<alice>", unknown, "<unknown>").Replace(string(res.Stdout))
			// A routine slot's operation id derives from the job's UUID,
			// which differs per runtime; the manual one is fixed.
			text = derived.ReplaceAllStringFunc(text, func(field string) string {
				if strings.Contains(field, operation) {
					return field
				}
				return `"operationId":"<derived>"`
			})
			text = requests.ReplaceAllStringFunc(text, func(request string) string {
				index := slices.Index(seen, request)
				if index < 0 {
					seen, index = append(seen, request), len(seen)
				}
				return fmt.Sprintf("<req-%d>", index+1)
			})
			got = append(got, fmt.Sprintf("%s -> %d %s|%s", label, res.ExitCode, clock.ReplaceAllString(text, `"$1":0`), res.Stderr))
		}
		identity = ""
		run("no originator", map[string]any{"jobId": id, "revision": revision, "slotMs": slot})
		identity = "Alice"
		run("revision 0", map[string]any{"jobId": id, "revision": 0, "slotMs": slot})
		run("operation without consent", map[string]any{"jobId": id, "revision": revision, "slotMs": slot, "manualOperationId": operation})
		run("unknown job", map[string]any{"jobId": unknown, "revision": 1, "slotMs": slot})
		run("stale revision", map[string]any{"jobId": id, "revision": revision + 1, "slotMs": slot})
		run("manual", map[string]any{"jobId": id, "revision": revision, "slotMs": slot, "manualOperationId": operation, "consent": true})
		run("manual replay", map[string]any{"jobId": id, "revision": revision, "slotMs": slot, "manualOperationId": operation, "consent": true})
		run("routine slot", map[string]any{"jobId": id, "revision": revision, "slotMs": slot})
		run("routine repeat", map[string]any{"jobId": id, "revision": revision, "slotMs": slot})
		paused := w.jsonCLI("orch", "job", "pause", "j1", "--yes")
		pausedJob, _ := paused["job"].(map[string]any)
		next, _ := pausedJob["revision"].(float64)
		run("paused", map[string]any{"jobId": id, "revision": next, "slotMs": slot + 60_000})
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("job run differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// TestAPIChecklistClaimMatchesNativeBytes pairs digest.checklist.claim on a
// held request, seeded only through the public API: Lead sets Worker's
// Digest policy, Sender dispatches to Worker, and Worker's checklist is
// made due. Rows: an invalid opportunity, a claim before due, the due
// mark, a turn_boundary claim with its page, the active-claim repeat and
// an idle claim. Masked: created ids, attempt tokens and *Ms clock values.
func TestAPIChecklistClaimMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	token := regexp.MustCompile(`"attemptToken":"[^"]*"`)
	receipt := regexp.MustCompile(`--receipt [A-Za-z0-9_-]+`)
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		worker, sender, lead := w.identity("Worker"), w.identity("Sender"), w.identity("Lead")
		until := time.Now().UnixMilli() + 3_600_000
		var seen []string
		var got []string
		call := func(label, operation string, input map[string]any, identity ...string) {
			res := w.api(operation, input, identity...)
			text := strings.NewReplacer(worker, "<worker>", sender, "<sender>", lead, "<lead>").Replace(string(res.stdout))
			text = uuid.ReplaceAllStringFunc(text, func(id string) string {
				index := slices.Index(seen, id)
				if index < 0 {
					seen, index = append(seen, id), len(seen)
				}
				return fmt.Sprintf("<id-%d>", index+1)
			})
			text = token.ReplaceAllString(text, `"attemptToken":"<token>"`)
			text = receipt.ReplaceAllString(text, "--receipt <receipt>")
			got = append(got, fmt.Sprintf("%s -> %d %s", label, res.status, clock.ReplaceAllString(text, `"$1":0`)))
		}
		call("policy", "digest.policy.set", map[string]any{"identityId": worker, "ownerIdentityId": lead,
			"setterIdentityId": lead, "expectedRevision": 0, "untilMs": until})
		call("dispatch", "dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker}, "message": "exact prompt 🌙\nsecond line"}, sender)
		call("bad opportunity", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "soon"})
		call("claim before due", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "turn_boundary"})
		call("due", "digest.checklist.dueNow", map[string]any{"identityId": worker})
		call("claim", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "turn_boundary"})
		call("claim again", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "turn_boundary"})
		call("claim idle", "digest.checklist.claim", map[string]any{"identityId": worker, "opportunity": "idle"})
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("checklist claim differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// TestAPIChecklistFlushOfflineMatchesNativeBytes pairs the storage-only
// rows of digest.checklist.flush: Worker has a held request (seeded through
// the API as in the claim pair) and no binding, so no flush can type into a
// pane. Rows: a null and an omitted whenBusy, an unknown identity, and
// whenBusy false and true before and after the due mark. Masked: created
// ids and *Ms clock values.
func TestAPIChecklistFlushOfflineMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	unknown := randomUUID(t)
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		worker, sender, lead := w.identity("Worker"), w.identity("Sender"), w.identity("Lead")
		var seen []string
		var got []string
		call := func(label, operation string, input map[string]any, identity ...string) {
			res := w.api(operation, input, identity...)
			text := strings.NewReplacer(worker, "<worker>", sender, "<sender>", lead, "<lead>", unknown, "<unknown>").Replace(string(res.stdout))
			text = uuid.ReplaceAllStringFunc(text, func(id string) string {
				index := slices.Index(seen, id)
				if index < 0 {
					seen, index = append(seen, id), len(seen)
				}
				return fmt.Sprintf("<id-%d>", index+1)
			})
			got = append(got, fmt.Sprintf("%s -> %d %s", label, res.status, clock.ReplaceAllString(text, `"$1":0`)))
		}
		call("policy", "digest.policy.set", map[string]any{"identityId": worker, "ownerIdentityId": lead,
			"setterIdentityId": lead, "expectedRevision": 0, "untilMs": time.Now().UnixMilli() + 3_600_000})
		call("dispatch", "dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker}, "message": "held for the flush"}, sender)
		flush := func(label string, input map[string]any) { call(label, "digest.checklist.flush", input) }
		flush("null whenBusy", map[string]any{"identityId": worker, "whenBusy": nil})
		flush("omitted whenBusy", map[string]any{"identityId": worker})
		flush("unknown identity", map[string]any{"identityId": unknown, "whenBusy": false})
		flush("false before due", map[string]any{"identityId": worker, "whenBusy": false})
		flush("true before due", map[string]any{"identityId": worker, "whenBusy": true})
		call("due", "digest.checklist.dueNow", map[string]any{"identityId": worker})
		flush("false after due", map[string]any{"identityId": worker, "whenBusy": false})
		flush("true after due", map[string]any{"identityId": worker, "whenBusy": true})
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("offline flush differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// TestAPIWakeStepOfflineMatchesNativeBytes pairs the storage-only rows of
// digest.wake.step: the budget and limit bounds, a fractional budget and
// an unknown field, then steps with no wake candidate. A held, due request
// waits for a member with no binding, so no step can type into a pane.
// Masked: *Ms clock values.
func TestAPIWakeStepOfflineMatchesNativeBytes(t *testing.T) {
	t.Parallel()
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	answers := map[string][]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		var got []string
		step := func(label, input string) {
			res := w.runCli([]byte(`{"version":1,"operation":"digest.wake.step","input":`+input+`}`), "api")
			got = append(got, fmt.Sprintf("%s -> %d %s|%s", label, res.ExitCode, clock.ReplaceAllString(string(res.Stdout), `"$1":0`), res.Stderr))
		}
		for _, input := range []string{`{}`, `{"budgetMs":0,"limit":1}`, `{"budgetMs":60001,"limit":1}`,
			`{"budgetMs":2.5,"limit":1}`, `{"budgetMs":1,"limit":0}`, `{"budgetMs":1,"limit":257}`,
			`{"budgetMs":1,"limit":1,"identityId":"worker"}`} {
			step("bounds "+input, input)
		}
		step("empty world", `{"budgetMs":500,"limit":8}`)
		worker, sender, lead := w.identity("Worker"), w.identity("Sender"), w.identity("Lead")
		w.api("digest.policy.set", map[string]any{"identityId": worker, "ownerIdentityId": lead,
			"setterIdentityId": lead, "expectedRevision": 0, "untilMs": time.Now().UnixMilli() + 3_600_000})
		w.api("dispatch.create", map[string]any{"operationId": "77777777-7777-4777-8777-777777777777",
			"recipientIds": []string{worker}, "message": "held for a wake"}, sender)
		w.api("digest.checklist.dueNow", map[string]any{"identityId": worker})
		step("due but unbound", `{"budgetMs":500,"limit":8}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("offline wake step differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

func TestAPIWakeTurnsMatchNativeBytes(t *testing.T) {
	t.Parallel()
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		measured, open := w.identity("Waker A"), w.identity("Waker B")
		// A measured turn with tokens and a model split, and an unmeasured
		// turn without tokens; native json! order decides the bytes.
		w.exec(`INSERT INTO wake_turns(identity_id,started_ms,ended_ms,input_tokens,output_tokens,cached_input_tokens,models,measured)
			VALUES(?,1000,2000,120,30,20,?,1)`, measured,
			`[{"modelId":"model-a","inputTokens":120,"outputTokens":30,"cachedInputTokens":20,"cacheWriteTokens":4}]`)
		w.exec(`INSERT INTO wake_turns(identity_id,started_ms,ended_ms,measured) VALUES(?,1500,2500,0)`, open)
		page := w.api("digest.wakeTurns", map[string]any{"identityIds": []string{measured, open}, "fromMs": 0, "throughMs": 3000})
		if page.status != 0 || !strings.Contains(string(page.stdout), `"byModel":[{`) {
			t.Fatalf("digest.wakeTurns = %s", page.stdout)
		}
		answers[w.rt.name] = strings.NewReplacer(measured, "<measured>", open, "<open>").Replace(string(page.stdout))
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("digest.wakeTurns differs\n    go: %s\nnative: %s", answers["go"], native)
	}
}
