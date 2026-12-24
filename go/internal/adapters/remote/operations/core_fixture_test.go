package operations

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestMain doubles as the deterministic public-process Core fixture
// (native tests/support/core.rs): a link named tmt to this test binary
// answers as Core from the files in its directory.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "lease-core" && os.Getenv("TMT_TEST_LEASE_OWNER") != "" {
		os.Exit(leasePeer())
	}
	if filepath.Base(os.Args[0]) == "tmt" {
		os.Exit(fakeCore(filepath.Dir(os.Args[0]), os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(colabdecoder.RunChild(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(clitest.RunGuarded(m, os.Getenv("TMT_TEST_LEASE_OWNER") != ""))
}

type coreFixture struct {
	t    *testing.T
	root string
}

// person is the identity the fixture's user.identity resolves.
const person = "22222222-2222-4222-8222-222222222222"

func newCoreFixture(t *testing.T) *coreFixture {
	t.Helper()
	root := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(root, "tmt")); err != nil {
		t.Fatal(err)
	}
	fixture := &coreFixture{t: t, root: root}
	fixture.write("final", `{"status":"not_submitted"}`)
	return fixture
}

func (c *coreFixture) write(name, content string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.root, name), []byte(content), 0600); err != nil {
		c.t.Fatal(err)
	}
}

func (c *coreFixture) operations() *Operations {
	core, err := CoreAt(filepath.Join(c.root, "tmt"))
	if err != nil {
		c.t.Fatal(err)
	}
	return New(core, func() bool { return false }, 65536, nil)
}

// calls are the Core calls the fixture recorded, in order.
func (c *coreFixture) calls() []map[string]any {
	data, _ := os.ReadFile(filepath.Join(c.root, "calls"))
	var calls []map[string]any
	for line := range strings.Lines(string(data)) {
		var call map[string]any
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			c.t.Fatalf("call %q: %v", line, err)
		}
		calls = append(calls, call)
	}
	return calls
}

func (c *coreFixture) operationsSince(since int) []string {
	var names []string
	for _, call := range c.calls()[since:] {
		name, _ := call["operation"].(string)
		names = append(names, name)
	}
	return names
}

func (c *coreFixture) sends() int {
	count := 0
	for _, call := range c.calls() {
		if call["operation"] == "dispatch.create" {
			count++
		}
	}
	return count
}

func (c *coreFixture) identityFails(code, message string) {
	c.write("identity-error", code+"|"+message)
}
func (c *coreFixture) identityRenamed()             { c.write("identity-renamed", "") }
func (c *coreFixture) messageState(state any)       { c.write("message-state", string(mustJSON(state))) }
func (c *coreFixture) sendNowAnswers(answer string) { c.write("send-now", answer) }

func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		panic(err)
	}
	return encoded
}

// fakeCore is native core.py: it records calls and answers from files.
func fakeCore(root string, args []string) int {
	exists := func(name string) bool { _, err := os.Stat(filepath.Join(root, name)); return err == nil }
	read := func(name string) string { data, _ := os.ReadFile(filepath.Join(root, name)); return string(data) }
	record := func(value any) {
		file, err := os.OpenFile(filepath.Join(root, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			panic(err)
		}
		defer file.Close()
		file.Write(append(mustJSON(value), '\n'))
	}
	fail := func(code, message string, status int) int {
		fmt.Println(string(mustJSON(map[string]any{"error": map[string]string{"code": code, "message": message}})))
		return status
	}
	gate := func() {
		if !exists("observation") {
			return
		}
		path := read("observation")
		conn, err := net.DialTimeout("unix", path, 10*time.Second)
		if err != nil {
			panic(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		conn.Write([]byte("r"))
		reply := make([]byte, 1)
		if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 'x' {
			panic("observation gate not released")
		}
		if _, err := conn.Write([]byte("a")); err != nil {
			panic(err)
		}
	}
	if len(args) == 1 && args[0] == "api" && exists("api-fixtures") {
		return seededAPI(root, record)
	}
	if args[0] == "config" {
		record(map[string]any{"operation": "config " + args[1], "argv": args})
		return fakeConfig(root, args, fail)
	}
	switch args[0] {
	case "list", "check", "identity":
		record(map[string]any{"operation": args[0], "argv": args})
		gate()
	}
	switch {
	case args[0] == "list" && exists("tick"):
		// Stamp a transition on the next real clock tick inside the call.
		var value map[string][]map[string]any
		json.Unmarshal([]byte(read("agents")), &value)
		first, until := time.Now().UnixMilli(), time.Now().Add(time.Second)
		for time.Now().UnixMilli() <= first {
			if time.Now().After(until) {
				panic("clock tick not observed")
			}
		}
		value["identities"][0]["session"] = map[string]any{"activity": map[string]any{"state": "working", "sinceMs": time.Now().UnixMilli()}}
		fmt.Println(string(mustJSON(value)))
		return 0
	case args[0] == "list":
		fmt.Print(read("agents"))
		return 0
	case args[0] == "check":
		separator := slices.Index(args, "--")
		if !slices.Equal(args[1:3], []string{"--capture-only", "--json"}) || separator != len(args)-2 {
			panic("unexpected check argv")
		}
		lines := 20
		if index := slices.Index(args[:separator], "--lines"); index >= 0 {
			lines, _ = strconv.Atoi(args[index+1])
		}
		fmt.Println(string(mustJSON(map[string]any{"target": args[len(args)-1], "pane": "%fixture", "lines": lines,
			"output": "bounded capture"})))
		return 0
	}
	var wire map[string]any
	input, _ := io.ReadAll(os.Stdin)
	if err := json.Unmarshal(input, &wire); err != nil {
		panic(err)
	}
	operation, _ := wire["operation"].(string)
	body, _ := wire["input"].(map[string]any)
	receiptFile := "receipt"
	if exists("multi") {
		id, _ := body["operationId"].(string)
		receiptFile = "receipt-" + id
	}
	record(wire)
	switch operation {
	case "identities.status", "requests.show", "dispatch.show":
		gate()
	}
	switch operation {
	case "storage.root":
		fmt.Println(string(mustJSON(map[string]string{"dataRoot": read("storage-root")})))
	case "dispatch.show":
		if !exists(receiptFile) {
			return fail("DISPATCH_NOT_FOUND", "absent", 1)
		}
		fmt.Println(read(receiptFile))
	case "dispatch.create":
		if exists("dispatch-error") {
			return fail(read("dispatch-error"), "fixture dispatch refused", 1)
		}
		if exists("gate") {
			// Block inside the effect until the test releases it, bounded.
			os.WriteFile(filepath.Join(root, "entered"), []byte("blocked"), 0600)
			for deadline := time.Now().Add(10 * time.Second); !exists("release"); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					panic("effect gate not released")
				}
			}
		}
		if exists("fault") {
			fmt.Println("broken")
			return 0
		}
		if exists(receiptFile) {
			return fail("DUPLICATE_TEST_SEND", "second create", 1)
		}
		id, _ := body["operationId"].(string)
		request := "req_11111111-1111-4111-8111-111111111111"
		if exists("multi") {
			request = "req_" + flipUUID(id, 1)
		}
		recipients, _ := body["recipientIds"].([]any)
		sorted := make([]string, 0, len(recipients))
		for _, recipient := range recipients {
			sorted = append(sorted, recipient.(string))
		}
		slices.Sort(sorted)
		items := []map[string]any{}
		for index, recipient := range sorted {
			itemRequest := request
			if index != 0 {
				itemRequest = "req_" + flipUUID(request[4:], index)
			}
			items = append(items, map[string]any{"recipientId": recipient, "requestId": itemRequest, "acceptance": "queued"})
		}
		receipt := map[string]any{"operationId": id, "items": items}
		os.WriteFile(filepath.Join(root, receiptFile), mustJSON(receipt), 0600)
		if exists("lost") {
			fmt.Println("broken")
			return 0
		}
		receipt["wake"] = map[string]any{"status": "uncertain", "paneAttempted": true}
		fmt.Println(string(mustJSON(receipt)))
	case "user.identity":
		if exists("identity-error") {
			code, message, _ := strings.Cut(read("identity-error"), "|")
			return fail(code, message, 1)
		}
		answer := map[string]any{"identityId": person, "name": "owner", "created": false}
		if exists("identity-renamed") {
			answer["name"], answer["renamedFrom"] = "owner-user", "owner"
		}
		fmt.Println(string(mustJSON(answer)))
	case "identities.status":
		ids, _ := body["identityIds"].([]any)
		rows := []any{}
		for _, id := range ids {
			rows = append(rows, map[string]any{"id": id, "found": true, "status": map[string]string{"state": "stale"}})
		}
		fmt.Println(string(mustJSON(map[string]any{"identities": rows})))
	case "requests.show":
		id, _ := body["requestId"].(string)
		final := "final-" + id
		if !exists(final) {
			final = "final"
		}
		detail := map[string]any{"requestId": id, "final": jsontext.Value(read(final))}
		if exists("prompt") {
			detail["prompt"] = jsontext.Value(read("prompt"))
		}
		if exists("message-state") {
			detail["messageState"] = jsontext.Value(read("message-state"))
		}
		fmt.Println(string(mustJSON(detail)))
	case "requests.sendNow":
		answer := "ok|sent"
		if exists("send-now") {
			answer = read("send-now")
		}
		kind, value, _ := strings.Cut(answer, "|")
		switch kind {
		case "raw":
			fmt.Println(value)
			return 0
		case "err":
			code, text, _ := strings.Cut(value, "|")
			if text == "" {
				text = "refused by the fixture"
			}
			return fail(code, text, 1)
		}
		fmt.Println(string(mustJSON(map[string]any{"status": value, "requestId": body["requestId"], "state": "delivered"})))
	case "terminalSends.list":
		fmt.Println(`{"sends":[]}`)
	case "terminalSends.answer":
		state := "denied"
		if body["allow"] == true {
			state = "typed"
		}
		fmt.Println(string(mustJSON(map[string]any{"sendId": body["sendId"], "state": state, "answeredVia": body["via"]})))
	default:
		panic("unexpected operation " + operation)
	}
	return 0
}

// flipUUID is the fixture's uuid.UUID(int=uuid.UUID(id).int ^ bit).
func flipUUID(id string, bit int) string {
	value, ok := new(big.Int).SetString(strings.ReplaceAll(id, "-", ""), 16)
	if !ok {
		panic("bad uuid " + id)
	}
	value.Xor(value, big.NewInt(int64(bit)))
	text := fmt.Sprintf("%032x", value)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}

// seededAPI answers api calls from api-fixtures/<operationId>/{show,create,
// receipt,answer}, comparing the exact wire bytes Core received.
func seededAPI(root string, record func(any)) int {
	input, _ := io.ReadAll(os.Stdin)
	wire := strings.TrimSuffix(string(input), "\n")
	_, rest, _ := strings.Cut(wire, `"operationId":"`)
	id, _, _ := strings.Cut(rest, `"`)
	if len(id) != 36 || strings.Trim(id, "0123456789abcdef-") != "" {
		return 2
	}
	seed := filepath.Join(root, "api-fixtures", id)
	line := func(name string) string {
		data, err := os.ReadFile(filepath.Join(seed, name))
		if err != nil {
			os.Exit(2)
		}
		first, _, _ := strings.Cut(string(data), "\n")
		return first
	}
	appendCall := func() {
		file, _ := os.OpenFile(filepath.Join(root, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		file.WriteString(wire + "\n")
		file.Close()
	}
	receipt := filepath.Join(root, "receipt-"+id)
	if wire == line("show") {
		appendCall()
		if data, err := os.ReadFile(receipt); err == nil {
			first, _, _ := strings.Cut(string(data), "\n")
			fmt.Println(first)
			return 0
		}
		fmt.Println(`{"error":{"code":"DISPATCH_NOT_FOUND","message":"absent"}}`)
		return 1
	}
	if wire != line("create") {
		return 2
	}
	appendCall()
	if _, err := os.Stat(receipt); err == nil {
		fmt.Println(`{"error":{"code":"DUPLICATE_TEST_SEND","message":"second create"}}`)
		return 1
	}
	os.WriteFile(receipt, []byte(line("receipt")+"\n"), 0600)
	fmt.Println(line("answer"))
	return 0
}

var (
	_ = bytes.Equal
	_ = remoteprotocol.NewID
)
