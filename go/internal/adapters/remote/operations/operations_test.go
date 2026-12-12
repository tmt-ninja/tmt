package operations

import (
	"slices"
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
