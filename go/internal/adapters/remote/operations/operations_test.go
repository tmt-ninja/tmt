package operations

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	session_ "github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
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
	if create["identity"] != person || create["originator"] != nil || input["remoteDevice"] != "Test device" || input["message"] != "exact ! bytes\nsecond line" {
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
	want := HeldPreview{"held", id, door.grant.ClientID, door.grant.Name, recipient, "held for the owner"}
	if err != nil || preview != want {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if got := mustJSON(preview); string(got) != `{"event":"held","operationId":"`+id+`","clientId":"`+door.grant.ClientID+
		`","deviceName":"Test device","recipientId":"`+recipient+`","message":"held for the owner"}` {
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
	if err != nil || preview.ClientID != door.grant.ClientID || preview.RecipientID != recipient || preview.Message != "frozen" {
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

// The first send creates the person's identity in Core. The next list keeps
// its row and passes on Core's mark, never one from a name or presence.
func TestAgentsListMarksThePersonAfterAFirstSend(t *testing.T) {
	agent, namesake := remoteprotocol.NewID(), remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{kind: "browser"})
	core := newCoreFixture(t)
	agents := `{"id":"` + agent + `","name":"Agent","presence":"active"},{"id":"` + namesake + `","name":"owner","presence":"offline"`
	core.write("agents", `{"identities":[`+agents+`}]}`)
	operations := core.operations()
	session := door.open()
	sequence := 0
	expect := func(label string, want ...any) {
		t.Helper()
		sequence++
		reply := door.append(operations, door.wire(session, sequence, "agents.list", []byte("{}")))
		rows, _ := reply["identities"].([]any)
		for _, row := range rows {
			delete(row.(map[string]any), "observedAtMs")
		}
		if !equalJSON(t, rows, want) {
			t.Fatalf("%s = %v, want %v", label, reply, want)
		}
	}
	first := object_("id", agent, "name", "Agent", "presence", "active")
	second := object_("id", namesake, "name", "owner", "presence", "offline")
	expect("before the send", first, second)
	sequence++
	if sent := door.append(operations, door.sendWire(session, sequence, remoteprotocol.NewID(), agent, "first")); sent["state"] != "accepted" || core.asked("user.identity") != 1 {
		t.Fatalf("send = %v", sent)
	}
	row := `},{"id":"` + person + `","name":"owner-user","presence":"offline"`
	core.write("agents", `{"identities":[`+agents+row+`,"person":true}]}`)
	marked := object_("id", person, "name", "owner-user", "presence", "offline", "person", true)
	expect("after the send", first, second, marked)
	expect("read again", first, second, marked)
	// An older Core sends no mark, and only true is one: the row stays, unmarked.
	delete(marked, "person")
	for _, mark := range []string{"", `,"person":false`, `,"person":"true"`, `,"person":null`} {
		core.write("agents", `{"identities":[`+agents+row+mark+`}]}`)
		expect("mark "+mark, first, second, marked)
	}
}

// The mark changes no permission: a grant that does not reach the person
// lists no row for them.
func TestAgentsListMarkGrantsNothing(t *testing.T) {
	agent := remoteprotocol.NewID()
	door := newOwnerDoor(t, doorOptions{scopes: []string{"agents.read"}, agents: sortedIDs(agent)})
	core := newCoreFixture(t)
	core.write("agents", `{"identities":[{"id":"`+agent+`","name":"Agent","presence":"active"},{"id":"`+person+`","name":"owner","presence":"offline","person":true}]}`)
	rows := door.append(core.operations(), door.wire(door.open(), 1, "agents.list", []byte("{}")))["identities"].([]any)
	if len(rows) != 1 || path(rows[0], "id") != agent {
		t.Fatalf("rows = %v", rows)
	}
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
func TestAnotherStoreRevokeTimesOutWithoutCrossingABlockedCoreEffect(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	sent := encode(t, door.sendWire(session, 1, id, recipient, "ordered before revoke"))
	core.write("gate", "")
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
	revokeErr := independentRevoke(t.Context(), revoker, door.grant.ClientID)
	core.write("release", "")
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
	if err := independentRevoke(t.Context(), revoker, door.grant.ClientID); err != nil {
		t.Fatal(err)
	}
	after := encode(t, door.wire(session, 2, "dispatch.create", sendInput(remoteprotocol.NewID(), recipient, "after revoke")))
	if _, err := transport.Append(t.Context(), door.requestOrigin(), after); err == nil || core.sends() != 1 {
		t.Fatalf("after revoke: %v, sends %d", err, core.sends())
	}
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *testClock) Advance(by time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(by)
}

// Native session_eviction_preserves_grant_owned_holds_and_uncertainty.
func TestSessionEvictionPreservesGrantOwnedHoldsAndUncertainty(t *testing.T) {
	limit := 2
	door := newOwnerDoor(t, doorOptions{mode: "hold", limit: &limit})
	core := newCoreFixture(t)
	operations := core.operations()
	first, second := door.open(), door.open()
	firstID, secondID, uncertainID := remoteprotocol.NewID(), remoteprotocol.NewID(), remoteprotocol.NewID()
	for _, row := range []struct {
		session  string
		sequence int
		id       string
	}{{first, 1, firstID}, {first, 2, uncertainID}, {second, 1, secondID}} {
		door.append(operations, door.sendWire(row.session, row.sequence, row.id, remoteprotocol.NewID(), "Unconfirmed"))
	}
	// Independent preparation of a recovery-owned operation; ending a session cannot erase it.
	door.oracle("UPDATE operations SET phase='uncertain' WHERE id=?1", uncertainID)
	third := door.open()
	if evicted := door.append(operations, door.wire(first, 3, "capabilities", []byte("{}"))); path(evicted, "error", "code") != "REMOTE_SESSION_EVICTED" {
		t.Fatalf("evicted = %v", evicted)
	}
	uncertain := door.owned(uncertainID)
	if door.owned(firstID).Phase != "held" || door.owned(secondID).Phase != "held" || uncertain.Phase != "uncertain" || uncertain.Frozen == nil {
		t.Fatalf("after eviction: %+v", uncertain)
	}
	assertUndispatched(t, core)
	if reply := door.append(operations, door.wire(third, 1, "capabilities", []byte("{}"))); has(reply, "error") {
		t.Fatalf("third = %v", reply)
	}
	door.sessions.Shutdown(t.Context())
	if phase := door.owned(secondID).Phase; phase != "cancelled" {
		t.Fatalf("after shutdown: %s", phase)
	}
}

// Native another_live_tab_recovers_uncertainty_into_the_same_device_stream_without_resending.
func TestAnotherLiveTabRecoversUncertaintyIntoTheSameDeviceStreamWithoutResending(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	operations := core.operations()
	first := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	core.write("lost", "")
	if sent := door.append(operations, door.sendWire(first, 1, id, recipient, "same intent")); sent["state"] != "uncertain" {
		t.Fatalf("sent = %v", sent)
	}
	os.Remove(filepath.Join(core.root, "lost"))
	second := door.open()
	if observed := door.append(operations, door.wire(second, 1, "operation.show", mustJSON(object_("operationId", id)))); observed["state"] != "accepted" || core.sends() != 1 {
		t.Fatalf("observed = %v, sends %d", observed, core.sends())
	}
	var page remotestore.Page
	if err := door.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		var err error
		page, err = store.JournalPage(t.Context(), door.grant, nil, 50, uint64(time.Now().UnixMilli()))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var last map[string]any
	json.Unmarshal(page.Entries[len(page.Entries)-1].Envelope, &last)
	payload := fixtureEnvelope(last).Payload
	var settled map[string]any
	json.Unmarshal(payload, &settled)
	if last["sessionId"] != second || settled["state"] != "accepted" || settled["operationId"] != id {
		t.Fatalf("last entry %v, payload %s", last, payload)
	}
}

// Native held_bound_remains_per_device_across_session_eviction.
func TestHeldBoundRemainsPerDeviceAcrossSessionEviction(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{mode: "hold"})
	core := newCoreFixture(t)
	operations := core.operations()
	var ids []string
	for range remotestore.HeldBudget {
		session := door.open()
		id := remoteprotocol.NewID()
		if held := door.append(operations, door.sendWire(session, 1, id, remoteprotocol.NewID(), "held across tabs")); held["state"] != "held" {
			t.Fatalf("held = %v", held)
		}
		ids = append(ids, id)
	}
	session := door.open()
	if over := door.append(operations, door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "over bound")); path(over, "error", "code") != "REMOTE_RATE_LIMITED" {
		t.Fatalf("over bound = %v", over)
	}
	for _, id := range ids {
		if phase := door.owned(id).Phase; phase != "held" {
			t.Fatalf("%s: %s", id, phase)
		}
	}
	if core.sends() != 0 {
		t.Fatal("a hold was sent")
	}
	door.sessions.Shutdown(t.Context())
	for _, id := range ids {
		if phase := door.owned(id).Phase; phase != "cancelled" {
			t.Fatalf("%s after shutdown: %s", id, phase)
		}
	}
}

// Native authority_loss_cancels_held_work_even_after_its_session_ended.
func TestAuthorityLossCancelsHeldWorkEvenAfterItsSessionEnded(t *testing.T) {
	for _, change := range []string{"revoke", "expiry", "revision"} {
		clock := &testClock{now: time.Now()}
		door := newOwnerDoor(t, doorOptions{mode: "hold", clock: clock.Now})
		core := newCoreFixture(t)
		session := door.open()
		id := remoteprotocol.NewID()
		if held := door.append(core.operations(), door.sendWire(session, 1, id, remoteprotocol.NewID(), "held")); held["state"] != "held" {
			t.Fatalf("%s: %v", change, held)
		}
		clock.Advance(61 * time.Second)
		if err := door.sessions.Maintain(t.Context()); err != nil {
			t.Fatal(err)
		}
		phase := func() string {
			db := door.raw()
			defer db.Close()
			var phase string
			if err := db.QueryRow("SELECT phase FROM operations WHERE id=?1", id).Scan(&phase); err != nil {
				t.Fatal(err)
			}
			return phase
		}
		if phase() != "held" || door.count("SELECT count(*) FROM sessions WHERE ended_reason IS NOT NULL") != 1 {
			t.Fatalf("%s: idle end changed the hold", change)
		}
		door.oracle("DELETE FROM sessions WHERE ended_reason IS NOT NULL")
		switch change {
		case "revoke":
			if _, err := door.store.Revoke(t.Context(), door.grant.ClientID); err != nil {
				t.Fatal(err)
			}
		case "revision":
			if _, err := door.store.SetTalk(t.Context(), door.grant.ClientID, false); err != nil {
				t.Fatal(err)
			}
		case "expiry":
			door.oracle("UPDATE grants SET expires_at_ms=1")
		}
		clock.Advance(time.Second)
		if err := door.sessions.Maintain(t.Context()); err != nil {
			t.Fatal(err)
		}
		if phase() != "cancelled" || core.sends() != 0 {
			t.Fatalf("%s: phase %s, sends %d", change, phase(), core.sends())
		}
	}
}

// Native operation_show_preserves_existing_wire_projections.
func TestOperationShowPreservesExistingWireProjections(t *testing.T) {
	for _, phase := range []string{"accepted", "held", "uncertain", "cancelled", "refused", "absent"} {
		door := newOwnerDoor(t, doorOptions{})
		core := newCoreFixture(t)
		id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
		expected := `{"state":"` + phase + `","operationId":"` + id + `"}`
		switch phase {
		case "accepted":
			expected = `{"state":"accepted","operationId":"` + id + `","requestId":"` + fixtureRequest + `"}`
		case "absent":
			expected = `{"error":{"code":"REMOTE_STATE_UNAVAILABLE","message":"Remote request refused."}}`
		default:
			door.oracle(`INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,references_json,member_id)
				VALUES (?1,?2,'dispatch.create',zeroblob(32),?3,?4,?5,?6,?7,(SELECT member_id FROM member_machines WHERE client_id=?2))`,
				id, door.grant.ClientID, sendInput(id, recipient, "frozen"), phase, expected, time.Now().UnixMilli(), `["`+recipient+`"]`)
		}
		if phase == "accepted" {
			door.oracle(`INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,references_json,member_id)
				VALUES (?1,?2,'dispatch.create',zeroblob(32),?3,?4,?5,?6,?7,(SELECT member_id FROM member_machines WHERE client_id=?2))`,
				id, door.grant.ClientID, sendInput(id, recipient, "frozen"), phase, expected, time.Now().UnixMilli(), `["`+recipient+`"]`)
		}
		session := door.open()
		before := door.journalSnapshot()
		for sequence := 1; sequence <= 2; sequence++ {
			wire := door.wire(session, sequence, "operation.show", mustJSON(object_("operationId", id)))
			response, err := session_.NewMessageService(door.sessions, 65536, core.operations()).Append(t.Context(), door.requestOrigin(), encode(t, wire))
			if err != nil {
				t.Fatal(err)
			}
			door.verifyReply(door.reply(response), wire)
			envelope := fixtureEnvelope(door.reply(response))
			// The local door's payload bytes stay unchanged.
			if string(envelope.Payload) != expected {
				t.Fatalf("%s poll %d: %s", phase, sequence, envelope.Payload)
			}
			if phase == "absent" {
				break
			}
			if door.journalSnapshot() != before {
				t.Fatalf("%s poll %d changed the journal", phase, sequence)
			}
		}
		if core.sends() != 0 {
			t.Fatalf("%s: sent", phase)
		}
	}
}

// Native saturated_device_keeps_live_reads_without_changing_its_journal.
func TestSaturatedDeviceKeepsLiveReadsWithoutChangingItsJournal(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	agent := remoteprotocol.NewID()
	core.write("agents", `{"identities":[{"id":"`+agent+`","name":"Allowed","presence":"active"}]}`)
	core.write("final", `{"status":"retained","response":"exact final"}`)
	now := time.Now().UnixMilli()
	door.oracle("INSERT INTO streams(client_id,incarnation,key,tip,last_ms) VALUES (?1,?2,zeroblob(32),1000,?3)", door.grant.ClientID, remoteprotocol.NewID(), now)
	door.oracle(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1000) INSERT INTO operations(id,client_id,operation,digest,phase,receipt,updated_ms,references_json,member_id)
		SELECT printf('00000000-0000-4000-8000-%012x',x),?1,'dispatch.create',zeroblob(32),'held','{}',?2,'[]',(SELECT member_id FROM member_machines WHERE client_id=?1) FROM n`, door.grant.ClientID, now)
	door.oracle(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1000) INSERT INTO entries(client_id,position,envelope,at_ms)
		SELECT ?1,x,CAST('{}' AS BLOB),?2 FROM n`, door.grant.ClientID, now)
	original := "00000000-0000-4000-8000-000000000001"
	request := "req_" + remoteprotocol.NewID()
	session := door.open()
	operations := core.operations()
	before := door.journalTables()
	for index, row := range []struct {
		operation string
		input     any
	}{{"agents.list", object_()}, {"capabilities", object_()},
		{"identities.status", object_("version", 1, "operation", "identities.status", "input", object_("identityIds", []string{agent}))},
		{"check", object_("agentId", agent, "lines", 5)},
		{"requests.show", object_("version", 1, "operation", "requests.show", "input", object_("requestId", request))},
		{"result", object_("requestId", request)},
		{"dispatch.show", object_("version", 1, "operation", "dispatch.show", "input", object_("operationId", original))},
		{"operation.show", object_("operationId", original)}} {
		result := door.append(operations, door.wire(session, index+1, row.operation, mustJSON(row.input)))
		if has(result, "error") || row.operation == "agents.list" && path(result["identities"].([]any)[0], "id") != agent {
			t.Fatalf("%s: %v", row.operation, result)
		}
		if fmt.Sprint(door.journalTables()) != fmt.Sprint(before) {
			t.Fatalf("%s changed the journal", row.operation)
		}
	}
	query := door.wire(session, 9, "agents.list", []byte("{}"))
	door.append(operations, query)
	calls := len(core.calls())
	if replay := door.append(operations, query); path(replay, "error", "code") != "REMOTE_REPLAY" || len(core.calls()) != calls ||
		fmt.Sprint(door.journalTables()) != fmt.Sprint(before) {
		t.Fatalf("replay = %v", replay)
	}
	if fresh := door.append(operations, door.wire(session, 10, "agents.list", []byte("{}"))); path(fresh["identities"].([]any)[0], "id") != agent {
		t.Fatalf("fresh = %v", fresh)
	}
	// A read envelope ID colliding with an owned ID does not inspect that row.
	collision := door.wire(session, 11, "agents.list", []byte("{}"))
	collision["id"] = original
	door.resign(collision)
	if reply := door.append(operations, collision); path(reply["identities"].([]any)[0], "id") != agent || fmt.Sprint(door.journalTables()) != fmt.Sprint(before) {
		t.Fatalf("collision = %v", reply)
	}
	recovery := "00000000-0000-4000-8000-000000000002"
	door.oracle("UPDATE operations SET phase='uncertain',frozen=?2,references_json=?3 WHERE id=?1", recovery,
		sendInput(recovery, agent, "original recovery"), `["`+agent+`"]`)
	core.write("receipt", `{"operationId":"`+recovery+`","items":[{"recipientId":"`+agent+`","requestId":"`+fixtureRequest+`","acceptance":"queued"}]}`)
	beforeRecovery := door.journalTables()
	accepted := object_("state", "accepted", "operationId", recovery, "requestId", fixtureRequest)
	if reply := door.append(operations, door.wire(session, 12, "operation.show", mustJSON(object_("operationId", recovery)))); !equalJSON(t, reply, accepted) {
		t.Fatalf("recovery = %v", reply)
	}
	afterRecovery := door.journalTables()
	if len(afterRecovery[0]) != 1000 || afterRecovery[0][0] == beforeRecovery[0][0] || afterRecovery[0][999] == beforeRecovery[0][999] {
		t.Fatal("a full stream drops its oldest entry to hold the notification")
	}
	if owned := door.owned(recovery); owned.Phase != "accepted" || owned.Frozen != nil || len(afterRecovery[2]) != 1000 {
		t.Fatalf("owned %+v; read ID must not be adopted (%d)", owned, len(afterRecovery[2]))
	}
	if reply := door.append(operations, door.wire(session, 13, "operation.show", mustJSON(object_("operationId", recovery)))); !equalJSON(t, reply, accepted) ||
		fmt.Sprint(door.journalTables()) != fmt.Sprint(afterRecovery) {
		t.Fatalf("settled poll must not write: %v", reply)
	}
	// 1000 records, one finished: it is dropped, the live ones are not.
	os.Remove(filepath.Join(core.root, "receipt"))
	if sent := door.append(operations, door.sendWire(session, 14, remoteprotocol.NewID(), agent, "admitted by dropping finished work")); sent["state"] != "accepted" || core.sends() != 1 {
		t.Fatalf("a send is admitted once finished work can be dropped: %v", sent)
	}
	err := door.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		_, err := store.OwnedRecord(t.Context(), door.grant, recovery, uint64(now))
		return err
	})
	if err == nil {
		t.Fatal("the finished record was not dropped")
	}
	if live := door.count("SELECT COUNT(*) FROM operations WHERE phase='held'"); live != 999 || len(before[0]) != 1000 || len(before[2]) != 1000 {
		t.Fatalf("live records are never dropped: %d", live)
	}
}

// Native classified_read_cannot_be_adopted_into_the_journal.
func TestClassifiedReadCannotBeAdoptedIntoTheJournal(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	session := door.open()
	before := door.journalSnapshot()
	permit, refusal := door.sessions.Admit(t.Context(), session_.Append, door.requestOrigin(), encode(t, door.wire(session, 1, "agents.list", []byte("{}"))), 65536)
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	defer permit.Release()
	if _, err := permit.Adopt(t.Context(), nil, nil); errorCode(err) != "REMOTE_STATE_UNAVAILABLE" || door.journalSnapshot() != before {
		t.Fatalf("adopt = %v", err)
	}
}

const dayMs = 86_400_000

func (d *ownerDoor) fillStream(entries, now int64) {
	d.oracle("INSERT INTO streams(client_id,incarnation,key,tip,last_ms) VALUES (?1,?2,zeroblob(32),?3,?4)", d.grant.ClientID, remoteprotocol.NewID(), entries, now)
	d.oracle(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<?2) INSERT INTO entries(client_id,position,envelope,at_ms)
		SELECT ?1,x,CAST('{}' AS BLOB),?3 FROM n`, d.grant.ClientID, entries, now)
}

// fillOperations adds rows first..first+count-1; the older the row, the
// smaller its updated_ms.
func (d *ownerDoor) fillOperations(first, count int64, operation, phase string, baseMs int64) {
	d.oracle(`WITH RECURSIVE n(x) AS (VALUES(?2) UNION ALL SELECT x+1 FROM n WHERE x<?3) INSERT INTO operations(id,client_id,operation,digest,phase,receipt,updated_ms,references_json,member_id)
		SELECT printf('00000000-0000-4000-8000-%012x',x),?1,?4,zeroblob(32),?5,'{}',?6+x,'[]',(SELECT member_id FROM member_machines WHERE client_id=?1) FROM n`,
		d.grant.ClientID, first, first+count-1, operation, phase, baseMs)
}

// Native a_full_stream_drops_its_oldest_entries_and_never_refuses_a_send.
func TestAFullStreamDropsItsOldestEntriesAndNeverRefusesASend(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	now := time.Now().UnixMilli()
	door.fillStream(1000, now)
	session := door.open()
	if sent := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "stream over its limit")); sent["state"] != "accepted" || core.sends() != 1 {
		t.Fatalf("sent = %v", sent)
	}
	// The adoption and its settlement each dropped one entry, oldest first.
	if door.count("SELECT COUNT(*) FROM entries") != 1000 || door.count("SELECT MIN(position) FROM entries") != 3 ||
		door.count("SELECT MAX(position) FROM entries") != 1002 || door.count("SELECT floor FROM streams") != 2 {
		t.Fatal("entries were not dropped oldest first")
	}
	// A subscriber starting from the beginning still reads the retained entries.
	err := door.sessions.WithStoreOnly(func(store *remotestore.Store) error {
		page, err := store.JournalPage(t.Context(), door.grant, nil, 50, uint64(now))
		if err == nil && len(page.Entries) != 50 {
			t.Errorf("page has %d entries", len(page.Entries))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Native read_leftovers_and_expired_finished_records_make_room_and_live_work_does_not.
func TestReadLeftoversAndExpiredFinishedRecordsMakeRoomAndLiveWorkDoesNot(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	now := time.Now().UnixMilli()
	door.fillOperations(1, 400, "agents.list", "observed", now)
	door.fillOperations(401, 300, "dispatch.create", "accepted", now-31*dayMs)
	door.fillOperations(701, 300, "dispatch.create", "held", now)
	if door.count("SELECT COUNT(*) FROM operations") != 1000 {
		t.Fatal("fill")
	}
	session := door.open()
	if sent := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "device that was locked out")); sent["state"] != "accepted" || core.sends() != 1 {
		t.Fatalf("sent = %v", sent)
	}
	// Only the 300 live records and the new, finished one remain.
	if door.count("SELECT COUNT(*) FROM operations WHERE operation<>'dispatch.create'") != 0 ||
		door.count("SELECT COUNT(*) FROM operations WHERE phase='held'") != 300 || door.count("SELECT COUNT(*) FROM operations") != 301 {
		t.Fatal("room was not made from leftovers and expired records only")
	}
}

// Native over_the_limit_the_oldest_finished_record_goes_first_and_live_work_stays.
func TestOverTheLimitTheOldestFinishedRecordGoesFirstAndLiveWorkStays(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	base := time.Now().UnixMilli() - dayMs
	door.fillOperations(1, 10, "dispatch.create", "accepted", base)
	door.fillOperations(11, 990, "dispatch.create", "held", base)
	session := door.open()
	if sent := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "one over the limit")); sent["state"] != "accepted" {
		t.Fatalf("sent = %v", sent)
	}
	if door.count("SELECT COUNT(*) FROM operations") != 1000 || door.count("SELECT COUNT(*) FROM operations WHERE phase='held'") != 990 ||
		door.count("SELECT COUNT(*) FROM operations WHERE id='00000000-0000-4000-8000-000000000001'") != 0 ||
		door.count("SELECT COUNT(*) FROM operations WHERE id='00000000-0000-4000-8000-000000000002'") != 1 {
		t.Fatal("the oldest finished record did not go first")
	}
}

// Native only_live_work_refuses_a_send_and_changes_nothing.
func TestOnlyLiveWorkRefusesASendAndChangesNothing(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	now := time.Now().UnixMilli()
	door.fillStream(1000, now)
	door.fillOperations(1, 1000, "dispatch.create", "held", now)
	session := door.open()
	before := door.journalTables()
	if sent := door.append(core.operations(), door.sendWire(session, 1, remoteprotocol.NewID(), remoteprotocol.NewID(), "everything is live")); path(sent, "error", "code") != "REMOTE_STATE_UNAVAILABLE" || core.sends() != 0 {
		t.Fatalf("sent = %v", sent)
	}
	// The refusal is audited; entries, streams and records are rolled back.
	if after := door.journalTables(); fmt.Sprint(after[:3]) != fmt.Sprint(before[:3]) {
		t.Fatal("the refusal did not roll back")
	}
}

// Native a_send_under_a_dropped_id_asks_core_first_and_never_resends.
func TestASendUnderADroppedIDAsksCoreFirstAndNeverResends(t *testing.T) {
	door := newOwnerDoor(t, doorOptions{})
	core := newCoreFixture(t)
	operations := core.operations()
	session := door.open()
	id, recipient := remoteprotocol.NewID(), remoteprotocol.NewID()
	accepted := door.append(operations, door.sendWire(session, 1, id, recipient, "delivered once"))
	if accepted["state"] != "accepted" || core.sends() != 1 {
		t.Fatalf("accepted = %v", accepted)
	}
	// The finished record is dropped, as eviction does; the same intent comes again.
	door.oracle("DELETE FROM operations WHERE id=?1", id)
	if again := door.append(operations, door.sendWire(session, 2, id, recipient, "delivered once")); !equalJSON(t, again, accepted) ||
		core.sends() != 1 || core.asked("dispatch.show") < 1 {
		t.Fatalf("again = %v, sends %d; Core's receipt answers and nothing is sent", again, core.sends())
	}
}

func (d *ownerDoor) terminalSends(operations *Operations, session string, sequence int, operation string, input any) map[string]any {
	d.t.Helper()
	return d.append(operations, d.wire(session, sequence, operation, mustJSON(object_("version", 1, "operation", operation, "input", input))))
}

// Native only_the_owner_browser_lists_and_answers_terminal_sends_and_its_name_is_where.
func TestOnlyTheOwnerBrowserListsAndAnswersTerminalSendsAndItsNameIsWhere(t *testing.T) {
	send := "req_" + remoteprotocol.NewID()
	offered := func(capabilities map[string]any) (list, answer bool) {
		operations := capabilities["operations"].([]any)
		return slices.Contains(operations, any("terminalSends.list")), slices.Contains(operations, any("terminalSends.answer"))
	}
	// A cli or addon device is never the person, even with every scope.
	for _, kind := range []string{"cli", "addon"} {
		core := newCoreFixture(t)
		door, session, _, operations := sender(t, kind, core)
		before := len(core.calls())
		if list, answer := offered(door.append(operations, door.wire(session, 2, "capabilities", []byte("{}")))); list || answer {
			t.Fatalf("%s: offered", kind)
		}
		listed := door.terminalSends(operations, session, 3, "terminalSends.list", object_())
		answered := door.terminalSends(operations, session, 4, "terminalSends.answer", object_("sendId", send, "allow", true))
		if path(listed, "error", "code") != "REMOTE_SCOPE_DENIED" || path(answered, "error", "code") != "REMOTE_SCOPE_DENIED" || len(core.calls()) != before {
			t.Fatalf("%s: %v / %v", kind, listed, answered)
		}
	}
	// Without talk neither is admitted, even on the owner's browser.
	core := newCoreFixture(t)
	restricted := newOwnerDoor(t, doorOptions{scopes: []string{"results.read"}, kind: "browser"})
	sid := restricted.open()
	if denied := restricted.terminalSends(core.operations(), sid, 1, "terminalSends.list", object_()); path(denied, "error", "code") != "REMOTE_SCOPE_DENIED" || len(core.calls()) != 0 {
		t.Fatalf("no talk: %v", denied)
	}
	// The owner's browser lists, and answers with its own name as where.
	core = newCoreFixture(t)
	door, session, _, operations := sender(t, "browser", core)
	if list, answer := offered(door.append(operations, door.wire(session, 2, "capabilities", []byte("{}")))); !list || !answer {
		t.Fatal("not offered to the owner's browser")
	}
	if listed := door.terminalSends(operations, session, 3, "terminalSends.list", object_()); !equalJSON(t, listed, object_("sends", []any{})) {
		t.Fatalf("listed = %v", listed)
	}
	before := len(core.calls())
	if claimed := door.terminalSends(operations, session, 4, "terminalSends.answer", object_("sendId", send, "allow", true, "via", "someone else")); !has(claimed, "error") ||
		len(core.calls()) != before {
		t.Fatalf("a client's via = %v; a refused input asks Core nothing", claimed)
	}
	if answered := door.terminalSends(operations, session, 5, "terminalSends.answer", object_("sendId", send, "allow", false)); answered["state"] != "denied" {
		t.Fatalf("answered = %v", answered)
	}
	calls := core.calls()
	call := calls[slices.IndexFunc(calls, func(call map[string]any) bool { return call["operation"] == "terminalSends.answer" })]
	if !equalJSON(t, call["input"], object_("sendId", send, "allow", false, "via", door.grant.Name)) {
		t.Fatalf("Core is told this device's name, never the client's: %v", call)
	}
	if audited := door.count(`SELECT count(*) FROM audit WHERE operation='terminalSends.answer' AND client_id=?1 AND decision='dispatching' AND resources_json=?2`,
		door.grant.ClientID, `["`+send[4:]+`"]`); audited != 1 {
		t.Fatalf("audited = %d", audited)
	}
}

func independentRevoke(ctx context.Context, db *sql.DB, id string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := remotestore.RevokeIn(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func TestFrozenDeviceAttribution(t *testing.T) {
	const base = `{"version":1,"operation":"dispatch.create","originator":"anonymous","input":{"operationId":"11111111-1111-4111-8111-111111111111","recipientIds":["22222222-2222-4222-8222-222222222222"],"kind":"request","message":"[remote: Example]\nhello"`
	for _, field := range []string{`,"remoteDevice":"Desk"`, `,"remoteDevice":null`} {
		if _, err := clientDispatch([]byte(base + field + "}}")); err == nil {
			t.Errorf("accepted client metadata %s", field)
		}
	}
	frozen, err := frozenDispatch([]byte(base + `,"remoteDevice":"Desk"}}`))
	if err != nil || frozen.Input.RemoteDevice == nil || *frozen.Input.RemoteDevice != "Desk" || frozen.Input.Message != "[remote: Example]\nhello" {
		t.Fatalf("frozen input = %+v, %v", frozen.Input, err)
	}
	legacy, err := frozenDispatch([]byte(base + "}}"))
	if err != nil || legacy.Input.RemoteDevice != nil || legacy.Input.Message != frozen.Input.Message {
		t.Fatalf("legacy input = %+v, %v", legacy.Input, err)
	}
}
