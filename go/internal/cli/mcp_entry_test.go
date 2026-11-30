package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/mcp"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMCPCLIUsesExistingResourcesAndPinsSavedUUID(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	app := systemApplication()
	run := func(args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if status := app.run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("%v: status %d, %s %s", args, status, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	var created struct{ Identity identityDocument }
	if err := json.Unmarshal(run("identity", "create", "Receiver", "--json"), &created); err != nil || created.Identity.ID == "" {
		t.Fatalf("saved identity: %+v (%v)", created, err)
	}
	pinned := created.Identity.ID
	var sender struct{ Identity identityDocument }
	if err := json.Unmarshal(run("identity", "create", "Sender", "--json"), &sender); err != nil || sender.Identity.ID == "" {
		t.Fatalf("sender identity: %+v (%v)", sender, err)
	}
	wantList := run("identity", "ls", "--json")
	wantInbox := run("inbox", "--identity", string(pinned), "--json")

	transcript := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"schemas","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tmt_list"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tmt_inbox"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"other"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"tmt_inbox","arguments":{"limit":null}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"tmt_result","arguments":{"requestId":"req_missing"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"tmt_operation","arguments":{"operationId":"00000000-0000-0000-0000-000000000000"}}}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{`,
		"",
	}, "\n")
	input, err := os.Create(filepath.Join(world, "input"))
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if _, err := input.WriteString(transcript); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	stdout, err := os.Create(filepath.Join(world, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	var stderr bytes.Buffer
	server := app
	server.stdin = input
	if status := server.run(t.Context(), []string{"mcp", "--identity", "Receiver"}, stdout, &stderr); status != 0 || stderr.Len() != 0 {
		t.Fatalf("MCP: status %d, %s", status, &stderr)
	}
	body, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(body), []byte{'\n'})
	if len(lines) != 10 {
		t.Fatalf("expected ten response frames: %s", body)
	}
	for index, want := range [][]byte{wantList, wantInbox} {
		var reply struct {
			Result struct {
				StructuredContent json.RawMessage
				IsError           bool
				Content           []struct{ Type, Text string }
			}
		}
		if err := json.Unmarshal(lines[index+2], &reply); err != nil || reply.Result.IsError ||
			len(reply.Result.Content) != 1 || reply.Result.Content[0].Type != "text" ||
			reply.Result.Content[0].Text != string(reply.Result.StructuredContent) {
			t.Fatalf("tool frame %d: %s (%v)", index, lines[index+2], err)
		}
		var gotJSON, wantJSON any
		if json.Unmarshal(reply.Result.StructuredContent, &gotJSON) != nil || json.Unmarshal(want, &wantJSON) != nil ||
			!reflect.DeepEqual(gotJSON, wantJSON) {
			t.Fatalf("tool resource %d\ngot %s\nwant %s", index, reply.Result.StructuredContent, want)
		}
	}

	compareNativeMCPTranscript(t, root, world, string(pinned), transcript, lines)
	assertMCPIncomingResources(t, app, root, pinned, sender.Identity.ID)

	run("identity", "mv", "Receiver", "Renamed", "--json")
	run("identity", "create", "Receiver", "--json")
	report := app.callMCPTool(t.Context(), root, pinned, mcp.ToolCall{Name: "tmt_inbox"})
	inbox, ok := report.(inboxReport)
	if !ok || inbox.Identity.ID != pinned || inbox.Identity.Name != "Renamed" {
		t.Fatalf("rename retargeted pinned identity: %+v", report)
	}
	run("rm", "Renamed", "--force", "--json")
	run("identity", "create", string(pinned), "--json")
	for _, name := range []string{"tmt_list", "tmt_inbox", "tmt_answer", "tmt_ack", "tmt_send", "tmt_operation"} {
		failure := app.callMCPTool(t.Context(), root, pinned, mcp.ToolCall{Name: name})
		if failure.ExitStatus() == 0 || !strings.Contains(mcpTestResource(t, failure.JSON()), "NAME_NOT_FOUND") {
			t.Fatalf("retired UUID admitted %s: %+v", name, failure)
		}
	}
}

func assertMCPIncomingResources(t *testing.T, app application, root home.Root, receiver, sender core.IdentityID) {
	t.Helper()
	ctx := t.Context()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(store, wallClock{})
	request := core.RequestID("req_22222222-2222-4222-8222-222222222222")
	_, prepareErr := service.Enqueue(ctx, core.PrepareRequest{
		RequestID: request, AttemptID: "33333333-3333-4333-8333-333333333333", Kind: core.RequestKindRequest,
		Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &receiver}, Recipient: &receiver,
		Message: "read parity 日本語 😀\r\n", ExpiresAtMs: uint64(wallClock{}.NowMs()) + 60_000, RetentionDays: 1,
	})
	closeErr := store.Close()
	if prepareErr != nil || closeErr != nil {
		t.Fatalf("seed incoming request: %v, %v", prepareErr, closeErr)
	}
	call := func(identity core.IdentityID, name string, body string, revision uint64) output.Report {
		return app.callMCPTool(ctx, root, identity, mcp.ToolCall{
			Name: name, RequestID: request, Message: body, Revision: revision,
		})
	}
	read := func(acknowledged bool) exchangeShowReport {
		t.Helper()
		got := call(receiver, "tmt_request", "", 0)
		view, ok := got.(exchangeShowReport)
		if !ok || view.Exchange.RequestID != request || view.Exchange.Acknowledged != acknowledged {
			t.Fatalf("request read = %+v", got)
		}
		return view
	}
	initial := read(false)
	if initial.Exchange.Reply == nil || initial.Exchange.Reply.Receipt == "" {
		t.Fatalf("incoming request omitted its exact receipt: %+v", initial.Exchange)
	}
	if denied := call(sender, "tmt_request", "", 0); denied.ExitStatus() == 0 {
		t.Fatalf("sender got the recipient-only request: %+v", denied)
	}
	const final = "\uFEFFa\r\nb\x00日本語"
	for range 2 {
		if got := call(receiver, "tmt_answer", final, 0); got.ExitStatus() != 0 {
			t.Fatalf("exact answer was refused: %+v", got)
		}
	}
	if got := call(receiver, "tmt_answer", "changed", 0); got.ExitStatus() == 0 {
		t.Fatalf("changed answer was accepted: %+v", got)
	}
	if got := call(sender, "tmt_result", "", 0); got.ExitStatus() != 0 {
		t.Fatalf("local result unavailable: %+v", got)
	} else if result, ok := got.(responseReport); !ok || result.Response == nil || *result.Response != final {
		t.Fatalf("exact retained final changed: %+v", got)
	}
	current := read(false)
	if ack := call(receiver, "tmt_ack", "", current.Exchange.Revision); ack.ExitStatus() != 0 {
		t.Fatalf("observed revision acknowledgment failed: %+v", ack)
	}
	read(true)
}

func compareNativeMCPTranscript(t *testing.T, root home.Root, world, pinned, transcript string, goLines [][]byte) {
	t.Helper()
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		return
	}
	if !filepath.IsAbs(native) {
		t.Fatal("native MCP oracle path must be absolute")
	}
	nativeRoot := filepath.Join(world, "native")
	if err := os.Mkdir(nativeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(root.Database + suffix)
		if suffix != "" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nativeRoot, "tmt.db"+suffix), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), native, "mcp", "--identity", pinned)
	cmd.Dir = world
	cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "native-xdg"),
		"TMT_HOME="+nativeRoot, "PATH=/usr/bin:/bin")
	cmd.Stdin = strings.NewReader(transcript)
	raw, err := clitest.CombinedOutput(cmd)
	if err != nil {
		t.Fatalf("native MCP oracle: %s (%v)", raw, err)
	}
	nativeLines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	if len(nativeLines) != len(goLines) {
		t.Fatalf("native MCP frame count differs: %s", raw)
	}
	for i, want := range nativeLines {
		var a, b map[string]any
		if json.Unmarshal(goLines[i], &a) != nil || json.Unmarshal(want, &b) != nil {
			t.Fatalf("invalid MCP parity frame %d\nGo: %s\nRust: %s", i, goLines[i], want)
		}
		if i == 0 {
			for _, response := range []map[string]any{a, b} {
				result, _ := response["result"].(map[string]any)
				info, ok := result["serverInfo"].(map[string]any)
				if !ok {
					t.Fatalf("missing MCP serverInfo: %v", response)
				}
				delete(info, "version")
			}
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("MCP frame %d differs\nGo: %s\nRust: %s", i, goLines[i], want)
		}
	}
}

func mcpTestResource(t *testing.T, document any) string {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestMCPCLIRequiresAnExplicitActiveSavedIdentity(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "state")}
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(flavor.EnvHome, root.Dir)
	app := systemApplication()
	input, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	app.stdin = input
	for _, args := range [][]string{{"mcp"}, {"mcp", "--identity", "Missing"}} {
		var stderr bytes.Buffer
		stdout, err := os.CreateTemp(world, "stdout-")
		if err != nil {
			t.Fatal(err)
		}
		status := app.run(t.Context(), args, stdout, &stderr)
		info, err := stdout.Stat()
		closeErr := stdout.Close()
		if status == 0 || stderr.Len() == 0 || err != nil || closeErr != nil || info.Size() != 0 {
			t.Fatalf("%v: status %d, stderr %s, stat %v, close %v", args, status, &stderr, err, closeErr)
		}
	}
}
