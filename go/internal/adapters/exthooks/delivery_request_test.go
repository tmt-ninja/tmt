package exthooks

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The bytes an observer extension reads are native's, member order included:
// extension_hooks.rs deliver_pending :511 and collect :484-486.
func TestDeliveryRequestHasNativeMemberOrder(t *testing.T) {
	id, saved := core.IdentityID("11111111-1111-4111-8111-111111111111"), core.LifetimeSaved
	room, revision := core.RoomID("room-1"), uint64(7)
	got, err := deliveryRequest([]core.LifecycleObservation{
		{Kind: "identity.created", IdentityID: &id, Lifetime: &saved},
		{Kind: "identity.retired", IdentityID: &id, Retired: true},
		{Kind: "room.updated", RoomID: &room, Revision: &revision},
		{Kind: "room.retired", RoomID: &room, Retired: true},
	})
	const want = `{"version":1,"events":[` +
		`{"kind":"identity.created","identityId":"11111111-1111-4111-8111-111111111111","lifetime":"saved","retired":false},` +
		`{"kind":"identity.retired","identityId":"11111111-1111-4111-8111-111111111111","lifetime":null,"retired":true},` +
		`{"kind":"room.updated","roomId":"room-1","revision":7,"retired":false},` +
		`{"kind":"room.retired","roomId":"room-1","revision":null,"retired":true}]}`
	if err != nil || string(got) != want {
		t.Fatalf("delivery request = %s (%v)\nwant %s", got, err, want)
	}
}
