package cli

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// The documents below have no both-arm row that reaches them without a live
// channel enrollment, a database with free pages, two caller hosts at once
// or a pane: each is pinned here to native's written member order, with the
// native lines it was read from.
func TestOrderedDocumentsFollowNativeSource(t *testing.T) {
	// As the report encoder writes it (output.go: SetEscapeHTML(false)).
	text := func(value any) string {
		t.Helper()
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(out.String(), "\n")
	}
	reply := "use <b> & go"
	bound := boundIdentityDocument{Bound: true, Pane: "%4"}
	// Under the report encoder (encoding/json over MarshalJSONTo).
	const lazyNilSlice = `{"list":null}`
	identity, recover := "11111111-1111-4111-8111-111111111111", "tmt channel recover"
	for _, row := range []struct {
		name string
		got  any
		want string
	}{
		// helper: insertion order, replacement in place, nesting.
		{"helper", (&orderedDocument{}).put("z", 1).put("a", (&orderedDocument{}).put("y", nil).put("b", "x")).put("z", 2).value(),
			`{"z":2,"a":{"y":null,"b":"x"}}`},
		// '<', '>' and '&' are written as they are, in a value, a name and a
		// nested document, as the report encoder writes a plain member.
		{"helper, no HTML escapes", (&orderedDocument{}).put("a&b", "tmt x <id> & more").
			set("inner", (&orderedDocument{}).put("hint", []string{"<placeholder>"})).value(),
			`{"a&b":"tmt x <id> & more","inner":{"hint":["<placeholder>"]}}`},
		// The lazy setter (the upgrade and setup documents) keeps the Go
		// value, replaces in place, and prints the same way here.
		{"helper, lazy members", orderedDocument{{"a", "<x>"}}.set("b", orderedDocument{{"c", nil}}).set("a", 1).value(), `{"a":1,"b":{"c":null}}`},
		// The two write paths: put freezes a nested document with bytes(),
		// which writes a lazy member as the report encoder does (a nil slice
		// is null); the same lazy document written by its own encoder is
		// pinned beside it, so a change in either path shows here.
		{"helper, lazy document frozen by put", (&orderedDocument{}).put("outer", orderedDocument{}.set("list", []string(nil))).value(),
			`{"outer":{"list":null}}`},
		{"helper, lazy document by its own encoder", orderedDocument{}.set("list", []string(nil)), lazyNilSlice},
		// binding_command.rs Bound json :953-972 on an external host pane:
		// warnings stands before session only when the agent name put it
		// there; a session warning alone starts the array after session.
		{"external bind, member and session warning", externalBoundDocument(bound, guardedAgentNaming{agentName: agentNameMember("not_linked", "", "")},
			bindCompletion{warning: &bindCompletionWarning{sessionNotRecorded, "r", "f"}}),
			`{"bound":true,"pane":"%4","agentName":{"status":"not_linked"},"session":{"unbound":null},"warnings":[{"code":"SESSION_NOT_RECORDED","reason":"r","fix":"f"}]}`},
		{"external bind, agent-name warning and session warning", externalBoundDocument(bound, guardedAgentNaming{warnings: []map[string]string{{"code": "AGENT_NAME_NOT_READY", "message": "m"}}},
			bindCompletion{warning: &bindCompletionWarning{sessionNotRecorded, "r", "f"}}),
			`{"bound":true,"pane":"%4","warnings":[{"code":"AGENT_NAME_NOT_READY","message":"m"},{"code":"SESSION_NOT_RECORDED","reason":"r","fix":"f"}],"session":{"unbound":null}}`},
		{"external bind, member only", externalBoundDocument(bound, guardedAgentNaming{agentName: agentNameMember("not_linked", "", "")}, bindCompletion{}),
			`{"bound":true,"pane":"%4","agentName":{"status":"not_linked"},"session":{"unbound":null}}`},
		// talk_command/presentation.rs json_document: a reply body is
		// written as serde_json writes it, '<' and '&' included.
		{"talk response", talkReport{RequestID: "req_1", Target: "Ada", Status: "completed", Response: &reply}, `{"requestId":"req_1","target":"Ada","status":"completed","response":"use <b> & go"}`},
		// A setting's value takes the same path (config --json).
		{"setting value", jsontext.Value(settingField{fallback: ""}.jsonValue("R&D <team>")), `"R&D <team>"`},
		// channel_command.rs report_document :330-356 and :424.
		{"channel inspect", channelInspectReport{binding: "b", reports: []channel.EnrollmentReport{{
			Driver: "claude", Record: "r.json", IdentityID: &identity, Generation: "g", State: "abandoned",
			Processes: []channel.EnrollmentProcess{}, ForegroundRecorded: true, Verification: "v",
			Removes: []string{"a"}, Keeps: []string{}, Recover: &recover,
		}}}.JSON(),
			`{"bindingId":"b","enrollments":[{"driver":"claude","record":"r.json","identityId":"11111111-1111-4111-8111-111111111111","generation":"g","state":"abandoned","pane":null,"processes":[],"foregroundRecorded":true,"verification":"v","removes":["a"],"keeps":[],"recover":"tmt channel recover"}]}`},
		// database_compaction_command.rs :16-28.
		{"compaction compacted", storageCompactionReport{storage.Compaction{Status: storage.CompactionCompacted, BytesBefore: 9, BytesAfter: 4}}.JSON(),
			`{"status":"compacted","bytesBefore":9,"bytesAfter":4}`},
		{"compaction refused", storageCompactionReport{storage.Compaction{Status: storage.CompactionRefused, Reason: "busy"}}.JSON(),
			`{"status":"refused","reason":"busy"}`},
		// host_command.rs document :39-41, the form without a caller host.
		{"host ls, ambiguous caller", hostListReport{Version: 1, Hosts: []hostTemplateDocument{}, callerAmbiguous: true}.JSON(),
			`{"version":1,"hosts":[]}`},
		// binding_command.rs GuardedFailure json :1168-1172.
		{"guarded add refusal", guardedAddRefusal{styledFailure{&output.Failure{Code: "PANE_CHANGED", Message: "m", Suggestion: "s", Status: 3}}, "%4", false}.JSON(),
			`{"error":{"code":"PANE_CHANGED","message":"m","suggestion":"s"},"status":"refused","pane":"%4"}`},
		// driver_command.rs record_json :36-63: a host driver, then a runtime one.
		{"driver record, host", driverDocument(host.DriverInventoryEntry{Name: "fixture", Path: "/p", Digest: "d", Protocol: 1, ApprovedAtMs: 7,
			Host: &driverprotocol.Capabilities{Version: "1.0.0", Ops: []string{"send"}, CallerEnv: []string{"X"}}}).put("state", "ok").put("reason", nil).value(),
			`{"name":"fixture","version":"1.0.0","path":"/p","sha256":"d","protocol":1,"ops":["send"],"callerEnv":["X"],"approvedAtMs":7,"state":"ok","reason":null}`},
	} {
		if got := text(row.got); got != row.want {
			t.Errorf("%s:\n got  %s\n want %s", row.name, got, row.want)
		}
	}
}
