package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// A partial `ls --detected` is native binding_command/presentation.rs
// :150-164: the failure's envelope, then status, then identities and
// detected; without a failure, identities then detected. No both-arm row: a
// host scan would have to fail the same way on both arms.
func TestPartialDetectedListFollowsNativeMemberOrder(t *testing.T) {
	for _, row := range []struct {
		name   string
		report bindingListReport
		want   string
	}{
		{"failed scan", bindingListReport{detected: &discoveryReport{}, failure: &output.Failure{Code: "HOST_ERROR", Message: "m", Status: 1}},
			`{"error":{"code":"HOST_ERROR","message":"m"},"status":"partial","identities":[],"detected":{`},
		{"scan", bindingListReport{detected: &discoveryReport{}}, `{"identities":[],"detected":{`},
		{"no scan", bindingListReport{}, `{"identities":[]}`},
	} {
		body, err := json.Marshal(row.report.JSON())
		if err != nil || !strings.HasPrefix(string(body), row.want) {
			t.Errorf("%s: %s (%v), want prefix %s", row.name, body, err, row.want)
		}
	}
}

// TestExchangeShowRetainedFinalBytesMatchNative compares `x show --json` and
// `x --json` as text for a request with a retained final: native writes the
// final as status, submittedAtMs, bodyBytes, expiresAtMs, response
// (exchange_command/presentation.rs final_document), and Go's struct had
// expiresAtMs before bodyBytes, which a parser does not see.
//
// Each arm has its own world: two identities with no binding, a detached
// talk (inbox delivery, no terminal), the recipient's answer, then the
// originator's reads. Masked: UUIDs, request ids and millisecond times.
func TestExchangeShowRetainedFinalBytesMatchNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial build never creates a store")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	type arm struct{ name, executable, rootKey string }
	arms := []arm{{"Go", build.path, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		arms = append(arms, arm{"Rust", native, "TMT_HOME"})
	}
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	millis := regexp.MustCompile(`:[0-9]{12,}`)
	documents := map[string][2]string{}
	for _, arm := range arms {
		world, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(world, "home"), 0700); err != nil {
			t.Fatal(err)
		}
		env := []string{"HOME=" + filepath.Join(world, "home"), "XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"),
			"TMT_HOME=" + filepath.Join(world, "unused-native"), "TMT_GO_HOME=" + filepath.Join(world, "unused-go"),
			arm.rootKey + "=" + filepath.Join(world, "root"), "PATH=" + clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C"}
		run := func(want int, args ...string) string {
			t.Helper()
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: arm.executable, Args: args, Dir: world, Env: env, Timeout: 30 * time.Second, MaxOut: 256 << 10,
			})
			if err != nil || result.Truncated || result.ExitCode != want {
				t.Fatalf("%s %q: %v, exit %d, stdout %q stderr %q", arm.name, args, err, result.ExitCode, result.Stdout, result.Stderr)
			}
			return string(result.Stdout)
		}
		run(0, "identity", "create", "Asker", "--json")
		run(0, "identity", "create", "Worker", "--json")
		var sent struct {
			RequestID string `json:"requestId"`
		}
		if body := run(0, "talk", "Worker", "a question", "--detach", "--identity", "Asker", "--json"); json.Unmarshal([]byte(body), &sent) != nil || sent.RequestID == "" {
			t.Fatalf("%s talk answered %q", arm.name, body)
		}
		run(0, "answer", "--identity", "Worker", "--request", sent.RequestID, "the answer", "--json")
		mask := func(text string) string {
			text = strings.ReplaceAll(strings.ReplaceAll(text, sent.RequestID, "<request>"), world, "<world>")
			return millis.ReplaceAllString(uuid.ReplaceAllString(text, "<uuid>"), ":N")
		}
		shown := mask(run(0, "x", "show", sent.RequestID, "--identity", "Asker", "--json"))
		listed := mask(run(0, "x", "--identity", "Asker", "--json"))
		t.Logf("EXCHANGE_FINAL_ORDER arm=%s show=%q list=%q", arm.name, shown, listed)
		documents[arm.name] = [2]string{shown, listed}
	}
	const final = `"final":{"status":"retained","submittedAtMs":N,"bodyBytes":10,"expiresAtMs":N`
	for index, kind := range []string{"x show", "x"} {
		if got := documents["Go"][index]; !strings.Contains(got, final) {
			t.Errorf("Go %s: no %s in %q", kind, final, got)
		}
		if native, paired := documents["Rust"]; paired && native[index] != documents["Go"][index] {
			t.Errorf("%s --json differs:\n Go   %q\n Rust %q", kind, documents["Go"][index], native[index])
		}
	}
}

// Native appends a request's room after the literal (serde_json keeps the
// written order): exchange_command/presentation.rs exchange_document :71-93
// ends with retentionExpiresAtMs and then roomId; listen.rs item_document
// :118-137 ends with ackCommand and then roomId. Go wrote roomId second.
func TestRoomIDFollowsTheLiteralMembersAsNative(t *testing.T) {
	room := core.RoomID("room-1")
	parent := core.RequestID("req-root")
	for _, row := range []struct {
		name     string
		document any
		want     string
	}{
		{"x item", exchangeItemDocument{RoomID: &room}, `"retentionExpiresAtMs":0,"roomId":"room-1"}`},
		{"x show exchange", exchangeDetailDocument{exchangeItemDocument: exchangeItemDocument{RoomID: &room}},
			`"retentionExpiresAtMs":0,"roomId":"room-1","prompt":{`},
		{"x listen item", listenItem{RoomID: &room}, `"ackCommand":"","roomId":"room-1"}`},
		// A thread's root comes after the room (presentation.rs :88-93).
		{"x item with a root", exchangeItemDocument{RoomID: &room, ParentRequestID: &parent},
			`"retentionExpiresAtMs":0,"roomId":"room-1","parentRequestId":"req-root"}`},
	} {
		body, err := json.Marshal(row.document)
		if err != nil || !strings.Contains(string(body), row.want) || strings.Count(string(body), `"roomId"`) != 1 {
			t.Errorf("%s = %s (%v), want it to hold %s", row.name, body, err, row.want)
		}
	}
}

// Native presence_document (binding_command/presentation.rs :62-80) copies
// target, cwd, location and agentName from the pane into an `ls` row; Go
// dropped the agent name an external host reports.
func TestListRowCarriesThePaneAgentNameAsNative(t *testing.T) {
	name := "worker"
	row := bindingPresence{identity: &core.Identity{}, pane: &bindingPaneDocument{ID: "p1", Command: "codex",
		Location: &bindingLocationDocument{Host: "herdr"}, AgentName: &name}}.listed()
	body, err := json.Marshal(row)
	if err != nil || !strings.Contains(string(body), `"location":{"host":"herdr"},"agentName":"worker","session":{`) {
		t.Fatalf("ls row = %s (%v)", body, err)
	}
	bare, err := json.Marshal(bindingPresence{identity: &core.Identity{}, pane: &bindingPaneDocument{ID: "p1"}}.listed())
	if err != nil || strings.Contains(string(bare), "agentName") {
		t.Fatalf("ls row without an agent name = %s (%v)", bare, err)
	}
}

// Native agent_name_json (binding_command/presentation.rs :923-942) writes
// the agentName member as status, name, message. A Go map is written with
// its keys sorted: name before status, message first.
func TestAgentNameMemberKeepsNativeOrder(t *testing.T) {
	for want, member := range map[string]any{
		`{"status":"set","name":"Fresh"}`:                       agentNameMember("set", "Fresh", ""),
		`{"status":"not_linked"}`:                               agentNameMember("not_linked", "", ""),
		`{"status":"refused","name":"Fresh","message":"taken"}`: agentNameMember("refused", "Fresh", "taken"),
	} {
		if body, err := json.Marshal(member); err != nil || string(body) != want {
			t.Errorf("agentName = %s (%v), want %s", body, err, want)
		}
	}
}

// Native discovery_command.rs row_document :32 writes a row's nested
// objects in its literal's order: server pid, start, identity; runtime
// driver, state, reason, recordedState; identity id, name, binding. Go
// built them as maps, which are written with sorted keys.
func TestDiscoveryRowNestedMembersKeepNativeOrder(t *testing.T) {
	row := classifyDiscovery(discoveryCandidate{
		row: discoveryRow{Host: "tmux", Pane: "%1", Display: discoveryDisplay{Command: "claude"}},
		fence: discoveryFence{server: core.ServerEvidence{Socket: "/s", ID: "srv"},
			serverProcess: core.ProcessIncarnation{PID: 1, StartIdentity: "a"},
			process:       core.ProcessIncarnation{PID: 2, StartIdentity: "b"}},
	}, nil)
	body, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"server":{"pid":1,"start":"a","identity":"srv"}`,
		`"native":{"pid":2,"start":"b"}`,
		`"runtime":{"driver":"claude","state":"unknown","reason":"executable_hint_is_advisory","recordedState":null}`,
		`"identity":null`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("discovery row = %s\nwant it to hold %s", body, want)
		}
	}
	owner, err := json.Marshal(discoveryOwnerDocument("i", "n", "b"))
	if err != nil || string(owner) != `{"id":"i","name":"n","binding":"b"}` {
		t.Errorf("identity = %s (%v)", owner, err)
	}
}

// Native workspace_restore_command.rs :572-582 writes the tmux restore
// document's literal (through failures and revival) and then assigns
// report, so report is the last member. Go wrote it before sessions.
func TestWorkspaceRestoreReportPathIsTheLastMember(t *testing.T) {
	path := "/private/report"
	body, err := json.Marshal(workspaceRestoreReport{Version: 1, Status: "completed", Report: &path})
	if err != nil || !strings.HasSuffix(string(body), `"failures":null,"report":"/private/report"}`) ||
		!strings.Contains(string(body), `"status":"completed","sessions":`) {
		t.Fatalf("restore report = %s (%v)", body, err)
	}
}
