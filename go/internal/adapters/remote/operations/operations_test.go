package operations

import (
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const fixtureRequest = "req_11111111-1111-4111-8111-111111111111"

// Native tests/admission/operations.rs direct_exact_retry_keeps_one_core_acceptance_and_frozen_provenance.
func TestDirectExactRetryKeepsOneCoreAcceptanceAndFrozenProvenance(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	accepted := door.append(operations, door.sendWire(session, 1, id, recipient, "exact ! bytes\nsecond line"))
	want := object_("state", "accepted", "operationId", id, "requestId", fixtureRequest)
	if !equalJSON(t, accepted, want) {
		t.Fatalf("accepted = %v", accepted)
	}
	if retry := door.append(operations, door.sendWire(session, 2, id, recipient, "exact ! bytes\nsecond line")); !equalJSON(t, retry, accepted) {
		t.Fatalf("retry = %v", retry)
	}
	if sends := core.sends(); sends != 1 {
		t.Fatalf("sends = %d", sends)
	}
	calls := core.calls()
	create := calls[slices.IndexFunc(calls, func(call map[string]any) bool { return call["operation"] == "dispatch.create" })]
	// The owner device's send is attributed to the person's own identity,
	// never to the device; the journal keeps the anonymous frozen form.
	input := create["input"].(map[string]any)
	if create["identity"] != person || create["originator"] != nil || input["message"] != "[remote: Test device]\nexact ! bytes\nsecond line" {
		t.Fatalf("create = %v", create)
	}
	identities := 0
	for _, call := range calls {
		if call["operation"] == "user.identity" {
			identities++
		}
	}
	if identities != 1 {
		t.Fatalf("user.identity calls = %d; the retry reads the saved receipt and asks Core nothing", identities)
	}
	owned := door.owned(id)
	if owned.Phase != "accepted" || owned.Frozen != nil || !slices.Contains(owned.References, recipient) ||
		!slices.Contains(owned.References, fixtureRequest[4:]) {
		t.Fatalf("owned = %+v", owned)
	}
	changed := door.append(operations, door.sendWire(session, 3, id, recipient, "changed"))
	if changed["error"].(map[string]any)["code"] != "REMOTE_INTENT_CONFLICT" || core.sends() != 1 {
		t.Fatalf("changed intent = %v, sends %d", changed, core.sends())
	}
}

func messageStateFixture(canSendNow bool) map[string]any {
	return object_("state", "sent", "reason", object_("code", "held_to_save_usage", "text", "held to save usage"),
		"latestMs", 1000, "remainingMs", 500, "canSendNow", canSendNow)
}

// sender is a device of kind with every scope that sent one request Core accepted.
func sender(t *testing.T, kind string, core *coreFixture) (*ownerDoor, string, string, *Operations) {
	t.Helper()
	door := newOwnerDoor(t, doorOptions{kind: kind})
	operations := core.operations()
	session := door.open()
	accepted := door.append(operations, door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "send me now"))
	request, ok := accepted["requestId"].(string)
	if !ok {
		t.Fatalf("accepted = %v", accepted)
	}
	return door, session, request, operations
}

func (d *ownerDoor) ask(operations *Operations, session string, sequence int, operation, request string) map[string]any {
	d.t.Helper()
	payload := mustJSON(object_("version", 1, "operation", operation, "input", object_("requestId", request)))
	if operation == "result" {
		payload = mustJSON(object_("requestId", request))
	}
	return d.append(operations, d.wire(session, sequence, operation, payload))
}

func path(value any, keys ...string) any {
	for _, key := range keys {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[key]
	}
	return value
}

func has(value map[string]any, key string) bool { _, ok := value[key]; return ok }

// Native the_owner_browser_sees_core_s_send_now_answer_and_every_other_grant_sees_it_false.
func TestTheOwnerBrowserSeesCoresSendNowAnswerAndEveryOtherGrantSeesItFalse(t *testing.T) {
	for _, kind := range []string{"browser", "cli", "addon"} {
		core := newCoreFixture(t)
		door, session, request, operations := sender(t, kind, core)
		core.write("final", `{"status":"not_submitted"}`)
		core.messageState(messageStateFixture(true))
		expected := kind == "browser"
		requestMessage := "<script>inert</script>\nExact é 🎯\x00"
		core.write("prompt", string(mustJSON(object_("status", "retained", "message", requestMessage, "messageBytes", len(requestMessage)))))
		shown := door.ask(operations, session, 2, "requests.show", request)
		if path(shown, "messageState", "canSendNow") != expected || path(shown, "messageState", "state") != "sent" ||
			path(shown, "messageState", "reason", "code") != "held_to_save_usage" {
			t.Fatalf("%s: shown = %v", kind, shown)
		}
		result := door.ask(operations, session, 3, "result", request)
		if result["state"] != "pending" || has(result, "requestMessage") != expected ||
			expected && result["requestMessage"] != requestMessage ||
			path(result, "messageState", "canSendNow") != expected || path(result, "messageState", "remainingMs") != 500.0 {
			t.Fatalf("%s: result = %v", kind, result)
		}
		// Once replied there is no state left to show.
		core.write("final", `{"status":"retained","response":"done"}`)
		replied := door.ask(operations, session, 4, "result", request)
		if has(replied, "messageState") || replied["message"] != "done" || has(replied, "requestMessage") != expected ||
			expected && replied["requestMessage"] != requestMessage {
			t.Fatalf("%s: replied = %v", kind, replied)
		}
		sequence := 5
		for _, prompt := range []map[string]any{object_("status", "expired"), object_("status", "unavailable"),
			object_("status", "retained", "message", "", "messageBytes", 0)} {
			core.write("prompt", string(mustJSON(prompt)))
			result := door.ask(operations, session, sequence, "result", request)
			sequence++
			var want any
			if prompt["status"] == "retained" {
				want = ""
			}
			if has(result, "requestMessage") != expected || expected && result["requestMessage"] != want {
				t.Fatalf("%s %v: result = %v", kind, prompt, result)
			}
		}
		for _, prompt := range []string{`{"status":"retained","message":12,"messageBytes":2}`,
			`{"status":"retained","message":"🎯","messageBytes":1}`, `{"status":"retained","message":"text"}`,
			`{"status":"retained","message":"text","messageBytes":4.5}`} {
			core.write("prompt", prompt)
			result := door.ask(operations, session, sequence, "result", request)
			sequence++
			if expected && path(result, "error", "code") != "REMOTE_INPUT_INVALID" ||
				!expected && (result["state"] != "replied" || has(result, "requestMessage")) {
				t.Fatalf("%s %s: result = %v", kind, prompt, result)
			}
		}
	}
}

// Native the_door_projects_message_state_to_the_published_keys_and_omits_a_malformed_one.
func TestTheDoorProjectsMessageStateToThePublishedKeysAndOmitsAMalformedOne(t *testing.T) {
	core := newCoreFixture(t)
	door, session, request, operations := sender(t, "browser", core)
	sequence := 1
	forwarded := func(state string) (map[string]any, map[string]any) {
		core.write("message-state", state)
		sequence += 2
		return door.ask(operations, session, sequence-1, "requests.show", request), door.ask(operations, session, sequence, "result", request)
	}
	// An additive Core field never reaches a strict decoder; an unknown
	// well-formed state does, and the decoder drops it.
	shown, result := forwarded(`{"state":"future_state","reason":{"code":"held_to_save_usage","text":"held to save usage","futureReasonField":1},"latestMs":1000,"remainingMs":500,"canSendNow":true,"futureField":{"deep":true}}`)
	expected := messageStateFixture(true)
	expected["state"] = "future_state"
	if !equalJSON(t, shown["messageState"], expected) || !equalJSON(t, result["messageState"], expected) {
		t.Fatalf("richer: %v / %v", shown, result)
	}
	for _, bad := range []string{`"sent"`,
		`{"state":"sent","reason":{"code":"x","text":"t"},"latestMs":null,"remainingMs":null}`,
		`{"state":"sent","reason":{"code":"x","text":"t"},"latestMs":null,"remainingMs":null,"canSendNow":"yes"}`,
		`{"state":"Sent","reason":{"code":"x","text":"t"},"latestMs":null,"remainingMs":null,"canSendNow":true}`,
		`{"state":"sent","reason":"x","latestMs":null,"remainingMs":null,"canSendNow":true}`,
		`{"state":"sent","reason":{"code":"x","text":"t"},"latestMs":-1,"remainingMs":null,"canSendNow":true}`,
		`{"state":"sent","reason":{"code":"x","text":"t"},"latestMs":null,"remainingMs":1.5,"canSendNow":true}`,
		`{"state":"sent","reason":{"code":"x","text":"` + strings.Repeat("t", 257) + `"},"latestMs":null,"remainingMs":null,"canSendNow":true}`} {
		shown, result := forwarded(bad)
		if has(shown, "messageState") || shown["requestId"] != request || result["state"] != "pending" || has(result, "messageState") {
			t.Fatalf("%s: %v / %v", bad, shown, result)
		}
	}
}

// Native send_now_reports_what_core_did_and_never_a_guess.
func TestSendNowReportsWhatCoreDidAndNeverAGuess(t *testing.T) {
	core := newCoreFixture(t)
	door, session, request, operations := sender(t, "browser", core)
	core.messageState(messageStateFixture(false))
	sequence := 1
	for _, row := range []struct{ answer, state, reason, text string }{
		{"ok|sent", "sent", "", ""},
		{"ok|already", "already", "", ""},
		{"err|SEND_NOW_NOT_AVAILABLE|Could not send now: waiting for delivery", "refused", "SEND_NOW_NOT_AVAILABLE", "Could not send now: waiting for delivery"},
		{"err|DELIVERY_AWAITING_APPROVAL|Could not send now: the agent is waiting for approval on its machine", "refused",
			"DELIVERY_AWAITING_APPROVAL", "Could not send now: the agent is waiting for approval on its machine"},
		{"err|DELIVERY_UNCERTAIN|It may have been sent. Delivery is not confirmed, so do not send it again.", "unconfirmed",
			"DELIVERY_UNCERTAIN", "It may have been sent. Delivery is not confirmed, so do not send it again."},
		// A sentence that is not one plain bounded line is dropped; the code stays.
		{"err|SEND_NOW_CLOSED|two\nlines", "refused", "SEND_NOW_CLOSED", ""},
		// Another Core error: it typed nothing, and its words are not forwarded.
		{"err|API_UNAVAILABLE|boom", "unavailable", "API_UNAVAILABLE", ""},
		// The call failed on this side: unknown, never unavailable, and
		// Remote's own failure text is not Core's.
		{"raw|broken", "unconfirmed", "REMOTE_CORE_UNAVAILABLE", ""},
	} {
		core.sendNowAnswers(row.answer)
		sequence++
		before := len(core.calls())
		reply := door.ask(operations, session, sequence, "requests.sendNow", request)
		reason, _ := reply["reason"].(string)
		text, _ := reply["reasonText"].(string)
		if reply["state"] != row.state || reply["requestId"] != request || reason != row.reason || text != row.text ||
			has(reply, "reasonText") != (row.text != "") || path(reply, "messageState", "state") != "sent" {
			t.Fatalf("%q: reply = %v", row.answer, reply)
		}
		// The person asks, Core types, then the fresh state is read back.
		if got := core.operationsSince(before); !slices.Equal(got, []string{"user.identity", "requests.sendNow", "requests.show"}) {
			t.Fatalf("%q: calls = %v", row.answer, got)
		}
	}
	core.sendNowAnswers("err|SEND_NOW_CLOSED|" + strings.Repeat("x", 257))
	sequence++
	if reply := door.ask(operations, session, sequence, "requests.sendNow", request); reply["reason"] != "SEND_NOW_CLOSED" || has(reply, "reasonText") {
		t.Fatalf("over-bound sentence: %v", reply)
	}
	calls := core.calls()
	asked := calls[slices.IndexFunc(calls, func(call map[string]any) bool { return call["operation"] == "requests.sendNow" })]
	if asked["identity"] != person || path(asked, "input", "requestId") != request || core.sends() != 1 {
		t.Fatalf("asked = %v, sends %d", asked, core.sends())
	}
	// The person could not be resolved: nothing was typed.
	core.identityFails("USER_NAME_INVALID", "no name")
	before := len(core.calls())
	sequence++
	reply := door.ask(operations, session, sequence, "requests.sendNow", request)
	if reply["state"] != "unavailable" || reply["reason"] != "USER_NAME_INVALID" ||
		!slices.Equal(core.operationsSince(before), []string{"user.identity", "requests.show"}) {
		t.Fatalf("unresolved person: %v, calls %v", reply, core.operationsSince(before))
	}
}

// Native send_now_is_refused_with_core_never_called_unless_the_owner_browser_sent_the_request.
func TestSendNowIsRefusedWithCoreNeverCalledUnlessTheOwnerBrowserSentTheRequest(t *testing.T) {
	// A cli or addon device is never the person, even with every scope.
	for _, kind := range []string{"cli", "addon"} {
		core := newCoreFixture(t)
		door, session, request, operations := sender(t, kind, core)
		before := len(core.calls())
		if reply := door.ask(operations, session, 2, "requests.sendNow", request); path(reply, "error", "code") != "REMOTE_SCOPE_DENIED" ||
			len(core.calls()) != before {
			t.Fatalf("%s: %v", kind, reply)
		}
	}
	core := newCoreFixture(t)
	door, session, request, operations := sender(t, "browser", core)
	before := len(core.calls())
	for index, id := range []string{"req_" + remoteprotocol.NewID(), "req_not-a-request-id"} {
		if reply := door.ask(operations, session, 2+index, "requests.sendNow", id); !has(reply, "error") {
			t.Fatalf("%s: %v", id, reply)
		}
	}
	if len(core.calls()) != before {
		t.Fatal("Core was called")
	}
	if reply := door.ask(operations, session, 4, "requests.sendNow", request); reply["state"] != "sent" {
		t.Fatalf("own request = %v", reply)
	}
	// Without the talk scope the operation is not admitted at all.
	restricted := newOwnerDoor(t, doorOptions{scopes: []string{"results.read"}, kind: "browser"})
	sid := restricted.open()
	before = len(core.calls())
	if denied := restricted.ask(core.operations(), sid, 1, "requests.sendNow", request); path(denied, "error", "code") != "REMOTE_SCOPE_DENIED" ||
		len(core.calls()) != before {
		t.Fatalf("no talk: %v", denied)
	}
}

// Native send_now_is_offered_only_to_the_owner_browser_and_leaves_an_audit_row.
func TestSendNowIsOfferedOnlyToTheOwnerBrowserAndLeavesAnAuditRow(t *testing.T) {
	for _, row := range []struct {
		kind    string
		offered bool
	}{{"browser", true}, {"cli", false}} {
		core := newCoreFixture(t)
		door, session, request, operations := sender(t, row.kind, core)
		capabilities := door.append(operations, door.wire(session, 2, "capabilities", []byte("{}")))
		if listed := slices.Contains(capabilities["operations"].([]any), any("requests.sendNow")); listed != row.offered {
			t.Fatalf("%s: %v", row.kind, capabilities)
		}
		if row.offered {
			door.ask(operations, session, 3, "requests.sendNow", request)
			if audited := door.count(`SELECT count(*) FROM audit WHERE operation='requests.sendNow' AND client_id=?1
				AND decision='dispatching' AND resources_json=?2`, door.grant.ClientID, `["`+request[4:]+`"]`); audited != 1 {
				t.Fatalf("audited = %d", audited)
			}
		}
	}
}
