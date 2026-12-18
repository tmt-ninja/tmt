package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestMCPCLIDirectDispatchMatchesMainRustAndRecoversOneAcceptance(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "xdg"))
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	app := systemApplication()
	create := func(name string) core.IdentityID {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := app.run(t.Context(), []string{"identity", "create", name, "--json"}, &stdout, &stderr)
		var response struct{ Identity identityDocument }
		if err := json.Unmarshal(stdout.Bytes(), &response); status != 0 || err != nil || response.Identity.ID == "" {
			t.Fatalf("create %s: %d %s %s (%v)", name, status, &stdout, &stderr, err)
		}
		return response.Identity.ID
	}
	sender, recipient := create("Sender"), create("Recipient")
	const operation = "1959de96-c830-41c5-b175-263de8266d6b"
	initialize := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}` +
		"\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"
	show := func(id int) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"tmt_operation","arguments":{"operationId":%q}}}`+"\n", id, operation)
	}
	send := func(id int, message string) string {
		raw, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"tmt_send","arguments":{"operationId":%q,"recipientId":%q,"message":%s}}}`+"\n",
			id, operation, recipient, raw)
	}
	first := initialize + show(1) + send(2, "exact 日本語\r\n") + send(3, "exact 日本語\r\n") + send(4, "changed") + show(5)
	restart := initialize + show(6) + send(7, "exact 日本語\r\n")
	runGo := func(input string, args ...string) []byte {
		t.Helper()
		in, err := os.CreateTemp(world, "input-")
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		if _, err := in.WriteString(input); err != nil {
			t.Fatal(err)
		}
		if _, err := in.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		out, err := os.CreateTemp(world, "output-")
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		app.stdin = in
		var stderr bytes.Buffer
		if status := app.run(t.Context(), args, out, &stderr); status != 0 || stderr.Len() != 0 {
			t.Fatalf("Go MCP = %d, %s", status, &stderr)
		}
		body, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	mcpArgs := []string{"mcp", "--identity", string(sender)}
	goInitial, goRestart := runGo(first, mcpArgs...), runGo(restart, mcpArgs...)
	assertMCPDispatchFrames(t, goInitial, goRestart, recipient, operation)
	apiResult := runGo(fmt.Sprintf(`{"version":1,"operation":"dispatch.show","input":{"operationId":%q}}`, operation), "api")
	lines := bytes.Split(bytes.TrimSpace(goRestart), []byte{'\n'})
	var recovery struct {
		Result struct{ StructuredContent json.RawMessage }
	}
	if err := json.Unmarshal(lines[1], &recovery); err != nil {
		t.Fatal(err)
	}
	var apiReceipt, mcpReceipt core.DispatchReceipt
	if json.Unmarshal(apiResult, &apiReceipt) != nil || json.Unmarshal(recovery.Result.StructuredContent, &mcpReceipt) != nil ||
		!apiReceipt.Valid() || !reflect.DeepEqual(apiReceipt, mcpReceipt) {
		t.Fatalf("API receipt differs from MCP recovery: %s vs %s", apiResult, recovery.Result.StructuredContent)
	}
}

func assertMCPDispatchFrames(t *testing.T, first, restart []byte, recipient core.IdentityID, operation string) []any {
	t.Helper()
	type frame struct {
		Result struct {
			StructuredContent json.RawMessage
			IsError           bool
			Content           []struct{ Type, Text string }
		}
	}
	read := func(body []byte, expected int) []frame {
		t.Helper()
		lines := bytes.Split(bytes.TrimSpace(body), []byte{'\n'})
		if len(lines) != expected+1 {
			t.Fatalf("wrong frame count: %s", body)
		}
		result := make([]frame, 0, expected)
		for _, line := range lines[1:] {
			var f frame
			if err := json.Unmarshal(line, &f); err != nil || len(f.Result.Content) != 1 ||
				f.Result.Content[0].Type != "text" || f.Result.Content[0].Text != string(f.Result.StructuredContent) {
				t.Fatalf("bad tool frame: %s (%v)", line, err)
			}
			result = append(result, f)
		}
		return result
	}
	frames := read(first, 5)
	restarted := read(restart, 2)
	for index, expected := range map[int]string{0: "DISPATCH_NOT_FOUND", 3: "DISPATCH_IDEMPOTENCY_CONFLICT"} {
		var resource struct{ Error struct{ Code string } }
		if err := json.Unmarshal(frames[index].Result.StructuredContent, &resource); err != nil ||
			!frames[index].Result.IsError || resource.Error.Code != expected {
			t.Fatalf("error %d = %s (%v)", index, frames[index].Result.StructuredContent, err)
		}
	}
	var acceptance orchestration.DispatchView
	if body := frames[1].Result.StructuredContent; json.Unmarshal(body, &acceptance) != nil ||
		frames[1].Result.IsError || !acceptance.DispatchReceipt.Valid() ||
		string(acceptance.OperationID) != operation || len(acceptance.Items) != 1 ||
		acceptance.Items[0].RecipientID != recipient || acceptance.Items[0].Acceptance != core.DispatchQueued ||
		acceptance.Wake == nil {
		t.Fatalf("fresh acceptance: %s", body)
	}
	for _, replay := range []frame{frames[2], frames[4], restarted[0], restarted[1]} {
		var receipt orchestration.DispatchView
		if body := replay.Result.StructuredContent; json.Unmarshal(body, &receipt) != nil ||
			replay.Result.IsError || receipt.Wake != nil || !reflect.DeepEqual(receipt.DispatchReceipt, acceptance.DispatchReceipt) {
			t.Fatalf("replay or recovery changed receipt or granted wake: %s", body)
		}
	}
	// Normalize only the two independently allocated receipt values.
	normalized := make([]any, 0, len(frames))
	for _, f := range frames {
		var value map[string]any
		if err := json.Unmarshal(f.Result.StructuredContent, &value); err != nil {
			t.Fatal(err)
		}
		if !f.Result.IsError {
			value["createdAtMs"] = 0
			items, ok := value["items"].([]any)
			if !ok || len(items) != 1 {
				t.Fatalf("malformed dispatch audience: %v", value)
			}
			item, ok := items[0].(map[string]any)
			if !ok {
				t.Fatalf("malformed dispatch item: %v", items[0])
			}
			item["requestId"] = "same-request"
		}
		normalized = append(normalized, value)
	}
	return normalized
}
