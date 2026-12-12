package operations

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	session_ "github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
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

// assertUndispatched: a hold dispatches nothing; Core was at most asked who
// the person is, when the send was frozen.
func assertUndispatched(t *testing.T, core *coreFixture) {
	t.Helper()
	for _, call := range core.calls() {
		if call["operation"] != "user.identity" {
			t.Fatalf("calls = %v", core.calls())
		}
	}
}

func (c *coreFixture) asked(operation string) int {
	count := 0
	for _, call := range c.calls() {
		if call["operation"] == operation {
			count++
		}
	}
	return count
}

func (c *coreFixture) create() map[string]any {
	c.t.Helper()
	for _, call := range c.calls() {
		if call["operation"] == "dispatch.create" {
			return call
		}
	}
	c.t.Fatalf("no dispatch.create in %v", c.calls())
	return nil
}

// Native only_the_owners_own_browser_is_attributed_and_no_other_grant_asks_core_who_it_is.
func TestOnlyTheOwnersOwnBrowserIsAttributedAndNoOtherGrantAsksCoreWhoItIs(t *testing.T) {
	for _, kind := range []string{"browser", "cli", "addon"} {
		door := newOwnerDoor(t, doorOptions{kind: kind})
		core := newCoreFixture(t)
		session := door.open()
		accepted := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "who sent this"))
		create := core.create()
		owner := kind == "browser"
		if accepted["state"] != "accepted" || (core.asked("user.identity") == 1) != owner || (create["identity"] == person) != owner ||
			has(create, "originator") == owner || !owner && (create["originator"] != "anonymous" || has(accepted, "identity")) {
			t.Fatalf("%s: accepted %v, create %v", kind, accepted, create)
		}
	}
}

// Native a_held_send_is_attributed_when_it_is_frozen_and_replays_as_frozen.
// The control socket's approve/confirm lines are R7's; this drives Approval.
func TestAHeldSendIsAttributedWhenItIsFrozenAndReplaysAsFrozen(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{kind: "browser", mode: "hold"})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	if held := door.append(operations, door.sendWire(session, 1, id, recipient, "held for the owner")); !equalJSON(t, held,
		object_("state", "held", "operationId", id)) {
		t.Fatalf("held = %v", held)
	}
	assertUndispatched(t, core)
	if core.asked("user.identity") != 1 {
		t.Fatal("the person is read once, when the send is frozen")
	}
	// The person changes while the send waits: the hold replays what it froze.
	core.identityRenamed()
	approval := NewApproval(door.sessions, operations)
	grant, preview, err := approval.Preview(t.Context(), id)
	want := HeldPreview{"held", id, door.grant.ClientID, door.grant.Name, recipient, "[remote: Test device]\nheld for the owner"}
	if err != nil || preview != want {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if got := mustJSON(preview); string(got) != `{"event":"held","operationId":"`+id+`","clientId":"`+door.grant.ClientID+
		`","deviceName":"Test device","recipientId":"`+recipient+`","message":"[remote: Test device]\nheld for the owner"}` {
		t.Fatalf("preview wire = %s", got)
	}
	confirmed, err := approval.Confirm(t.Context(), id, grant)
	if err != nil || stateOf(confirmed) != "accepted" || core.asked("user.identity") != 1 {
		t.Fatalf("confirm = %s, %v; identity asked %d", confirmed, err, core.asked("user.identity"))
	}
	if create := core.create(); create["identity"] != person || has(create, "originator") {
		t.Fatalf("create = %v", create)
	}
}

// Native a_user_identity_failure_keeps_the_send_anonymous_and_says_why_with_the_typed_error.
func TestAUserIdentityFailureKeepsTheSendAnonymousAndSaysWhyWithTheTypedError(t *testing.T) {
	for _, code := range []string{"USER_NAME_UNAVAILABLE", "USER_NAME_INVALID", "USER_NAME_TAKEN"} {
		door := newOwnerDoor(t, doorOptions{kind: "browser"})
		core := newCoreFixture(t)
		message := code + ": set one with tmt config set user.name <name>"
		core.identityFails(code, message)
		session := door.open()
		accepted := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "still sent"))
		create := core.create()
		if accepted["state"] != "accepted" || !equalJSON(t, accepted["identity"], object_("state", "anonymous", "reason", code, "message", message)) ||
			create["originator"] != "anonymous" || has(create, "identity") || core.sends() != 1 {
			t.Fatalf("%s: accepted %v, create %v", code, accepted, create)
		}
	}
}

// Native a_renamed_person_is_sent_as_that_identity_and_says_so.
func TestARenamedPersonIsSentAsThatIdentityAndSaysSo(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	core := newCoreFixture(t)
	core.identityRenamed()
	session := door.open()
	accepted := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "as the renamed person"))
	if accepted["state"] != "accepted" || !equalJSON(t, accepted["identity"], object_("state", "person", "name", "owner-user", "renamedFrom", "owner")) ||
		core.create()["identity"] != person {
		t.Fatalf("accepted = %v", accepted)
	}
}

// Native held_operation_waits_for_exact_local_confirmation_and_cannot_be_remotely_approved.
func TestHeldOperationWaitsForExactLocalConfirmationAndCannotBeRemotelyApproved(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{mode: "hold"})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	if held := door.append(operations, door.sendWire(session, 1, id, recipient, "frozen")); !equalJSON(t, held, object_("state", "held", "operationId", id)) {
		t.Fatalf("held = %v", held)
	}
	assertUndispatched(t, core)
	denied := door.append(operations, door.wire(session, 2, "approve", mustJSON(object_("operationId", id))))
	if path(denied, "error", "code") != "REMOTE_INPUT_INVALID" {
		t.Fatalf("remote approve = %v", denied)
	}
	assertUndispatched(t, core)
	approval := NewApproval(door.sessions, operations)
	grant, preview, err := approval.Preview(t.Context(), id)
	if err != nil || preview.ClientID != door.grant.ClientID || preview.RecipientID != recipient || preview.Message != "[remote: Test device]\nfrozen" {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	assertUndispatched(t, core)
	confirmed, err := approval.Confirm(t.Context(), id, grant)
	request, _ := member(confirmed, "requestId")
	if err != nil || stateOf(confirmed) != "accepted" || !strings.HasPrefix(string(request), `"req_`) || core.sends() != 1 {
		t.Fatalf("confirm = %s, %v", confirmed, err)
	}
	if _, _, err := approval.Preview(t.Context(), id); err == nil {
		t.Fatal("a confirmed send previewed again")
	}
	if _, err := approval.Confirm(t.Context(), id, grant); err == nil || core.sends() != 1 {
		t.Fatalf("second confirm: %v, sends %d", err, core.sends())
	}
}

// Native cancel_refuse_and_shutdown_never_dispatch_a_hold. Refuse and a
// duplicate-member confirm line are the control socket's (R7); both end in
// Cancel, and stop ends in CancelPending.
func TestCancelAndShutdownNeverDispatchAHold(t *testing.T) {
	for _, action := range []string{"cancel", "preview-cancel", "stop"} {
		door := newOwnerDoor(t, doorOptions{mode: "hold"})
		core := newCoreFixture(t)
		operations := core.operations()
		session := door.open()
		id := remoteprotocol.NewID()
		door.append(operations, door.sendWire(session, 1, id, remoteprotocol.NewID(), "not sent"))
		approval := NewApproval(door.sessions, operations)
		if action != "cancel" {
			if _, _, err := approval.Preview(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}
		if action == "stop" {
			if err := approval.CancelPending(t.Context()); err != nil {
				t.Fatal(err)
			}
		} else if cancelled, err := approval.Cancel(t.Context(), id); err != nil || stateOf(cancelled) != "cancelled" {
			t.Fatalf("%s: %s, %v", action, cancelled, err)
		}
		assertUndispatched(t, core)
		if phase := door.owned(id).Phase; phase != "cancelled" {
			t.Fatalf("%s: phase %s", action, phase)
		}
		// Cancelling again is the same answer.
		if again, err := approval.Cancel(t.Context(), id); err != nil || stateOf(again) != "cancelled" {
			t.Fatalf("%s: repeat cancel %s, %v", action, again, err)
		}
	}
}

// Native lost_acceptance_and_definitive_absence_recover_only_the_same_operation.
func TestLostAcceptanceAndDefinitiveAbsenceRecoverOnlyTheSameOperation(t *testing.T) {
	for _, acceptedBeforeLoss := range []bool{true, false} {
		door := newOwnerDoor(t, doorOptions{})
		core := newCoreFixture(t)
		operations := core.operations()
		session := door.open()
		id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
		marker := map[bool]string{true: "lost", false: "fault"}[acceptedBeforeLoss]
		core.write(marker, "")
		if sent := door.append(operations, door.sendWire(session, 1, id, recipient, "same intent")); sent["state"] != "uncertain" || core.sends() != 1 {
			t.Fatalf("%s: %v", marker, sent)
		}
		os.Remove(filepath.Join(core.root, marker))
		observed := door.append(operations, door.wire(session, 2, "operation.show", mustJSON(object_("operationId", id))))
		want := map[bool]string{true: "accepted", false: "uncertain"}[acceptedBeforeLoss]
		if observed["state"] != want || core.sends() != 1 {
			t.Fatalf("%s: observation %v; read-only recovery must never send", marker, observed)
		}
		recovered := door.append(operations, door.sendWire(session, 3, id, recipient, "same intent"))
		sends := map[bool]int{true: 1, false: 2}[acceptedBeforeLoss]
		if recovered["state"] != "accepted" || recovered["operationId"] != id || core.sends() != sends {
			t.Fatalf("%s: recovered %v, sends %d", marker, recovered, core.sends())
		}
		for _, call := range core.calls() {
			if call["operation"] != "user.identity" && path(call, "input", "operationId") != id {
				t.Fatalf("%s: foreign call %v", marker, call)
			}
		}
	}
}

func sendWithInput(d *ownerDoor, session string, sequence int, id string, payload map[string]any) map[string]any {
	wire := d.wire(session, sequence, "dispatch.create", mustJSON(payload))
	wire["id"] = id
	d.resign(wire)
	return wire
}

// Native allowlist_and_strict_intent_refuse_before_any_core_call.
func TestAllowlistAndStrictIntentRefuseBeforeAnyCoreCall(t *testing.T) {
	permitted := remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{agents: sortedIDs(permitted)})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	if sent := door.append(operations, door.sendWire(session, 1, remoteprotocol.NewID(), permitted, "allowed")); sent["state"] != "accepted" {
		t.Fatalf("allowed = %v", sent)
	}
	calls := len(core.calls())
	if blocked := door.append(operations, door.sendWire(session, 2, remoteprotocol.NewID(), remoteprotocol.NewID(), "blocked")); path(blocked, "error", "code") != "REMOTE_SCOPE_DENIED" ||
		len(core.calls()) != calls {
		t.Fatalf("blocked = %v", blocked)
	}
	door = newOwnerDoor(t, doorOptions{})
	session = door.open()
	for index, field := range []string{"identity", "kind", "fanout", "room", "operation", "extra"} {
		id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
		var payload map[string]any
		json.Unmarshal(sendInput(id, recipient, "valid base"), &payload)
		input := payload["input"].(map[string]any)
		switch field {
		case "identity":
			payload["identity"] = "forged"
		case "kind":
			input["kind"] = "unsupported"
		case "fanout":
			input["recipientIds"] = []string{recipient, remoteprotocol.NewID()}
		case "room":
			input["room"] = object_("kind", "roster", "roomId", remoteprotocol.NewID(), "revision", 1)
		case "operation":
			payload["operation"] = "rooms.write"
		case "extra":
			input["extra"] = true
		}
		if refused := door.append(operations, sendWithInput(door, session, index+1, id, payload)); path(refused, "error", "code") != "REMOTE_INPUT_INVALID" ||
			len(core.calls()) != calls {
			t.Fatalf("isolated %s: %v; must not invoke Core", field, refused)
		}
	}
}

// Native agents_list_forwards_only_bounded_runtime_evidence_with_one_scoped_core_read.
func TestAgentsListForwardsOnlyBoundedRuntimeEvidenceWithOneScopedCoreRead(t *testing.T) {
	type driverCase struct {
		value     any
		present   bool
		forwarded string
	}
	cases := []driverCase{{"claude", true, "claude"}, {"codex", true, "codex"}, {nil, false, ""},
		{"future-driver-2", true, "future-driver-2"}, {strings.Repeat("a", 32), true, strings.Repeat("a", 32)},
		{strings.Repeat("a", 33), true, ""}, {"", true, ""}, {"Claude", true, ""}, {"driver_name", true, ""},
		{"../claude", true, ""}, {"codéx", true, ""}, {nil, true, ""}, {42, true, ""}}
	var rows, expected []map[string]any
	var allowed []string
	for index, row := range cases {
		id := remoteprotocol.NewID()
		allowed = append(allowed, id)
		presence := "active"
		if index == 2 {
			presence = "offline"
		}
		core := object_("id", id, "name", "Remembered Claude", "presence", presence, "driver", "claude", "pane", "%secret",
			"cwd", "/secret", "delivery", object_("state", "not_running"))
		if row.present {
			core["runningDriver"] = row.value
		}
		rows = append(rows, core)
		want := object_("id", id, "name", "Remembered Claude", "presence", presence, "delivery", object_("state", "not_running"))
		if row.forwarded != "" {
			want["runningDriver"] = row.forwarded
		}
		expected = append(expected, want)
	}
	rows = append(rows, object_("id", remoteprotocol.NewID(), "name", "Denied", "presence", "active", "runningDriver", "codex"))
	door := newOwnerDoor(t, doorOptions{scopes: []string{"agents.read"}, agents: sortedIDs(allowed...)})
	core := newCoreFixture(t)
	core.write("agents", string(mustJSON(object_("identities", rows))))
	session := door.open()
	before := door.journalSnapshot()
	reply := door.append(core.operations(), door.wire(session, 1, "agents.list", []byte("{}")))
	observed := path(reply["identities"].([]any)[0], "observedAtMs")
	for _, row := range expected {
		row["observedAtMs"] = observed
	}
	if !equalJSON(t, reply, object_("identities", expected)) {
		t.Fatalf("reply = %v", reply)
	}
	assertOneList(t, door, core, before)
}

func assertOneList(t *testing.T, door *ownerDoor, core *coreFixture, before string) {
	t.Helper()
	if door.journalSnapshot() != before {
		t.Fatal("a read changed the journal")
	}
	if calls := core.calls(); !equalJSON(t, calls, []any{object_("operation", "list", "argv", []string{"list", "--json"})}) || core.sends() != 0 {
		t.Fatalf("calls = %v", calls)
	}
}

// Native agents_list_forwards_only_valid_activity_and_one_owner_clock_sample.
func TestAgentsListForwardsOnlyValidActivityAndOneOwnerClockSample(t *testing.T) {
	type activityCase struct {
		session   string
		forwarded string
	}
	var cases []activityCase
	for _, state := range []string{"working", "idle", "unknown", "ended"} {
		for _, since := range []string{"null", "0", "9007199254740991"} {
			cases = append(cases, activityCase{`{"activity":{"state":"` + state + `","sinceMs":` + since +
				`,"lastActivityMs":17,"providers":{"secret":"not disclosed"}},"id":"private-session"}`,
				`{"state":"` + state + `","sinceMs":` + since + `}`})
		}
	}
	for _, activity := range []string{`null`, `{}`, `{"state":"future","sinceMs":1}`, `{"state":"working"}`,
		`{"state":"idle","sinceMs":-1}`, `{"state":"ended","sinceMs":1.5}`, `{"state":"unknown","sinceMs":"1"}`,
		`{"state":"working","sinceMs":9007199254740992}`, `{"state":"idle","sinceMs":true}`} {
		cases = append(cases, activityCase{`{"activity":` + activity + `}`, ""})
	}
	cases = append(cases, activityCase{"", ""}, activityCase{"null", ""}, activityCase{"{}", ""})
	var rows, expected []string
	var allowed []string
	for _, row := range cases {
		id := remoteprotocol.NewID()
		allowed = append(allowed, id)
		core := `{"id":"` + id + `","name":"Allowed","presence":"active","activity":{"state":"working","sinceMs":1},"observedAtMs":1,"pane":"private","profile":{"secret":true}`
		if row.session != "" {
			core += `,"session":` + row.session
		}
		rows = append(rows, core+"}")
		want := `{"id":"` + id + `","name":"Allowed","presence":"active"`
		if row.forwarded != "" {
			want += `,"activity":` + row.forwarded
		}
		expected = append(expected, want+"}")
	}
	rows = append(rows, `{"id":"`+remoteprotocol.NewID()+`","name":"Denied","presence":"active","session":{"activity":{"state":"working","sinceMs":1}}}`)
	door := newOwnerDoor(t, doorOptions{scopes: []string{"agents.read"}, agents: sortedIDs(allowed...)})
	core := newCoreFixture(t)
	core.write("agents", `{"identities":[`+strings.Join(rows, ",")+`]}`)
	session := door.open()
	journal := door.journalSnapshot()
	before := uint64(time.Now().UnixMilli())
	reply := door.append(core.operations(), door.wire(session, 1, "agents.list", []byte("{}")))
	after := uint64(time.Now().UnixMilli())
	identities := reply["identities"].([]any)
	observed := path(identities[0], "observedAtMs").(float64)
	if uint64(observed) < before || uint64(observed) > after {
		t.Fatalf("observedAtMs %v outside [%d, %d]", observed, before, after)
	}
	for _, row := range identities {
		if row.(map[string]any)["observedAtMs"] != observed {
			t.Fatalf("one owner clock sample: %v", row)
		}
		delete(row.(map[string]any), "observedAtMs")
	}
	var want []any
	json.Unmarshal([]byte("["+strings.Join(expected, ",")+"]"), &want)
	if !equalJSON(t, identities, want) {
		t.Fatalf("identities = %v", identities)
	}
	assertOneList(t, door, core, journal)
}

// Native agents_list_observation_time_follows_a_transition_during_the_core_read.
func TestAgentsListObservationTimeFollowsATransitionDuringTheCoreRead(t *testing.T) {
	id := remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{scopes: []string{"agents.read"}, agents: sortedIDs(id)})
	core := newCoreFixture(t)
	core.write("agents", `{"identities":[{"id":"`+id+`","name":"Fresh transition","presence":"active"}]}`)
	core.write("tick", "")
	session := door.open()
	journal := door.journalSnapshot()
	row := door.append(core.operations(), door.wire(session, 1, "agents.list", []byte("{}")))["identities"].([]any)[0]
	if path(row, "observedAtMs").(float64) < path(row, "activity", "sinceMs").(float64) {
		t.Fatalf("owner observation must follow the Core-stamped transition: %v", row)
	}
	assertOneList(t, door, core, journal)
}

// Native named_reads_project_authority_and_preserve_empty_final_without_dispatch.
func TestNamedReadsProjectAuthorityAndPreserveEmptyFinalWithoutDispatch(t *testing.T) {
	permitted, other := remoteprotocol.NewID(), remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{agents: sortedIDs(permitted)})
	core := newCoreFixture(t)
	core.write("agents", `{"identities":[{"id":"`+permitted+`","name":"Allowed","presence":"active","pane":"%secret","cwd":"/secret","profile":{"secret":true},"delivery":{"state":"channel"}},{"id":"`+other+`","name":"Other","presence":"offline"}]}`)
	operations := core.operations()
	session := door.open()
	sequence := 0
	read := func(operation string, payload any) map[string]any {
		sequence++
		return door.append(operations, door.wire(session, sequence, operation, mustJSON(payload)))
	}
	agents := read("agents.list", object_())
	observed := path(agents["identities"].([]any)[0], "observedAtMs")
	if !equalJSON(t, agents, object_("identities", []any{object_("id", permitted, "name", "Allowed", "presence", "active",
		"delivery", object_("state", "channel"), "observedAtMs", observed)})) {
		t.Fatalf("agents = %v", agents)
	}
	status := read("identities.status", object_("version", 1, "operation", "identities.status", "input", object_("identityIds", []string{permitted})))
	if path(status["identities"].([]any)[0], "id") != permitted {
		t.Fatalf("status = %v", status)
	}
	beforeCapture := len(core.calls())
	if captured := read("check", object_("agentId", permitted, "lines", 5)); captured["output"] != "bounded capture" {
		t.Fatalf("check = %v", captured)
	}
	calls := core.calls()
	if len(calls) != beforeCapture+1 || !equalJSON(t, calls[len(calls)-1]["argv"],
		[]string{"check", "--capture-only", "--json", "--lines", "5", "--", permitted}) {
		t.Fatalf("calls = %v", calls)
	}
	for _, row := range []struct {
		operation string
		input     any
	}{{"check", object_("agentId", other)},
		{"identities.status", object_("version", 1, "operation", "identities.status", "input", object_("identityIds", []string{other}))}} {
		if denied := read(row.operation, row.input); path(denied, "error", "code") != "REMOTE_SCOPE_DENIED" {
			t.Fatalf("%s: %v", row.operation, denied)
		}
	}
	if len(core.calls()) != len(calls) {
		t.Fatal("a denied read called Core")
	}
	request := "req_" + remoteprotocol.NewID()
	for _, row := range []struct{ final, state string }{{`{"status":"not_submitted"}`, "pending"},
		{`{"status":"retained","response":""}`, "replied"}, {`{"status":"expired"}`, "unavailable"}} {
		core.write("final", row.final)
		result := read("result", object_("requestId", request))
		if result["state"] != row.state || row.state == "replied" && result["message"] != "" {
			t.Fatalf("%s: result %v", row.final, result)
		}
		shown := read("requests.show", object_("version", 1, "operation", "requests.show", "input", object_("requestId", request)))
		var final any
		json.Unmarshal([]byte(row.final), &final)
		if !equalJSON(t, shown["final"], final) {
			t.Fatalf("%s: shown %v", row.final, shown)
		}
	}
	id := remoteprotocol.NewID()
	sequence++
	if sent := door.append(operations, door.sendWire(session, sequence, id, permitted, "owned")); sent["state"] != "accepted" {
		t.Fatalf("sent = %v", sent)
	}
	if shown := read("dispatch.show", object_("version", 1, "operation", "dispatch.show", "input", object_("operationId", id))); shown["operationId"] != id || core.sends() != 1 {
		t.Fatalf("dispatch.show = %v", shown)
	}
	// A second device in the same database cannot observe the first one's operation.
	door.key = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{48}, ed25519.SeedSize))
	door.grant.ClientID, door.grant.PublicKey = remoteprotocol.NewID(), [32]byte(door.key.Public().(ed25519.PublicKey))
	if _, err := door.store.CommitGrant(t.Context(), door.grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	outside := door.open()
	beforeOwned := len(core.calls())
	if reply := door.append(operations, door.wire(outside, 1, "operation.show", mustJSON(object_("operationId", id)))); !has(reply, "error") {
		t.Fatalf("outside operation.show = %v", reply)
	}
	if reply := door.append(operations, door.wire(outside, 2, "dispatch.show", mustJSON(object_("version", 1, "operation", "dispatch.show",
		"input", object_("operationId", id))))); !has(reply, "error") {
		t.Fatalf("outside dispatch.show = %v", reply)
	}
	if len(core.calls()) != beforeOwned {
		t.Fatal("an outside read called Core")
	}
	restricted := newOwnerDoor(t, doorOptions{scopes: []string{"talk"}})
	sid := restricted.open()
	before := len(core.calls())
	if denied := restricted.append(operations, restricted.wire(sid, 1, "result", mustJSON(object_("requestId", request)))); path(denied, "error", "code") != "REMOTE_SCOPE_DENIED" ||
		len(core.calls()) != before {
		t.Fatalf("restricted = %v", denied)
	}
}

// Native another_store_revoke_times_out_without_crossing_a_blocked_core_effect.
// Go's Revoke lands with devices (R5c); another connection's immediate
// authority write stands in for it here and proves the same fence.
func TestAnotherStoreRevokeTimesOutWithoutCrossingABlockedCoreEffect(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	sent := encode(t, door.sendWire(session, 1, id, recipient, "ordered before revoke"))
	gatePath := filepath.Join(core.root, "gate")
	if err := syscall.Mkfifo(gatePath, 0600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(gatePath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	transport := session_.NewMessageService(door.sessions, 65536, operations)
	type outcome struct {
		reply []byte
		err   error
	}
	sending := make(chan outcome, 1)
	go func() {
		reply, err := transport.Append(context.Background(), door.requestOrigin(), sent)
		sending <- outcome{reply, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(core.root, "entered")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Core fixture did not reach the effect barrier")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(core.root, "receipt")); err == nil {
		t.Fatal("receipt before the barrier")
	}
	// An independent connection, as an owner authority writer in another
	// process, with its own bounded wait: it must not cross the effect.
	revoker, err := sql.Open("sqlite", "file:"+filepath.Join(door.root, "remote", "remote.db")+"?_txlock=immediate&_pragma=busy_timeout(1000)")
	if err != nil {
		t.Fatal(err)
	}
	defer revoker.Close()
	_, revokeErr := revoker.Exec("UPDATE grants SET disabled=1 WHERE client_id=?1", door.grant.ClientID)
	if _, err := gate.WriteString("release\n"); err != nil {
		t.Fatal(err)
	}
	result := <-sending
	if revokeErr == nil || !strings.Contains(revokeErr.Error(), "locked") {
		t.Fatalf("authority write crossed the effect: %v", revokeErr)
	}
	if result.err != nil {
		t.Fatal(result.err)
	}
	var wire map[string]any
	json.Unmarshal(result.reply, &wire)
	if state := door.verifyReply(wire, func() map[string]any { var m map[string]any; json.Unmarshal(sent, &m); return m }())["state"]; state != "accepted" && state != "uncertain" {
		t.Fatalf("observed %v", state)
	}
	grant, _, err := door.store.Grant(t.Context(), door.grant.ClientID)
	if err != nil || grant.Disabled || core.sends() != 1 {
		t.Fatalf("grant %+v, %v, sends %d", grant, err, core.sends())
	}
	receipt := map[string]any{}
	data, _ := os.ReadFile(filepath.Join(core.root, "receipt"))
	if json.Unmarshal(data, &receipt); receipt["operationId"] != id {
		t.Fatalf("receipt = %s", data)
	}
	// After the effect finishes the authority write succeeds, and the
	// device's next send closes without reaching Core.
	if _, err := revoker.Exec("UPDATE grants SET disabled=1 WHERE client_id=?1", door.grant.ClientID); err != nil {
		t.Fatal(err)
	}
	after := encode(t, door.wire(session, 2, "dispatch.create", sendInput(remoteprotocol.NewID(), recipient, "after revoke")))
	if _, err := transport.Append(t.Context(), door.requestOrigin(), after); err == nil || core.sends() != 1 {
		t.Fatalf("after revoke: %v, sends %d", err, core.sends())
	}
}
